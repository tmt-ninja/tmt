package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type exchangeFlowOptions struct {
	windowMs, bucketMs uint64
}

func parseExchangeFlowOptions(inv invocation) (exchangeFlowOptions, string) {
	opts := exchangeFlowOptions{windowMs: core.ExchangeFlowDefaultWindowMs, bucketMs: core.ExchangeFlowBucketMs}
	if inv.has("since") {
		opts.windowMs = exchangeFlowDuration(inv.options["since"])
		if opts.windowMs == 0 {
			return opts, "--since must be a positive integer duration no greater than 30d (ms/s/m/h/d)."
		}
	}
	if inv.has("bucket") {
		opts.bucketMs = exchangeFlowDuration(inv.options["bucket"])
		if opts.bucketMs == 0 || opts.bucketMs%core.ExchangeFlowBucketMs != 0 {
			return opts, "--bucket must be a multiple of 30m, at most 30d (ms/s/m/h/d)."
		}
	}
	return opts, ""
}

func exchangeFlowDuration(value string) uint64 {
	number, scale := value, uint64(1000)
	for _, unit := range []struct {
		suffix string
		scale  uint64
	}{{"ms", 1}, {"s", 1000}, {"m", 60_000}, {"h", 3_600_000}, {"d", 86_400_000}} {
		if rest, ok := strings.CutSuffix(value, unit.suffix); ok {
			number, scale = rest, unit.scale
			break
		}
	}
	count, err := strconv.ParseUint(number, 10, 64)
	if err != nil || count > core.ExchangeFlowMaxWindowMs/scale {
		return 0
	}
	return count * scale
}

func readExchangeFlow(ctx context.Context, reader ports.ExchangeFlowReader, store ports.Store, inv invocation) output.Report {
	if reader == nil {
		return exchangeFlowFailure(nil)
	}
	opts := inv.flow
	report, err := reader.ReadExchangeFlow(ctx, opts.windowMs)
	if err != nil {
		return exchangeFlowFailure(err)
	}
	report.Rows, err = core.RebucketExchangeFlow(report.Rows, report.SinceMs, opts.windowMs, opts.bucketMs)
	if err != nil {
		return exchangeFlowFailure(err)
	}
	result := exchangeFlowReport{flow: report, options: opts}
	if inv.json {
		return result
	}
	if store == nil {
		return bindingFailure("X_ERROR", "Could not read exchange flow names.", 1)
	}
	result.names = make(map[core.IdentityID]string)
	err = store.Read(ctx, func(tx ports.StoreTx) error {
		identities, err := tx.Identities().List()
		if err != nil {
			return err
		}
		for _, identity := range identities {
			result.names[identity.ID] = string(identity.Name)
		}
		return nil
	})
	if err != nil {
		return bindingFailure("X_ERROR", "Could not read exchange flow names.", 1)
	}
	return result
}

func exchangeFlowFailure(err error) *output.Failure {
	if errors.Is(err, core.ErrExchangeFlowOverflow) {
		return bindingFailure("X_ERROR", "Exchange flow totals exceed the safe integer range.", 1)
	}
	return bindingFailure("X_ERROR", "Could not read exchange flow.", 1)
}

type exchangeFlowReport struct {
	flow    core.ExchangeFlowReport
	options exchangeFlowOptions
	names   map[core.IdentityID]string
}

func (r exchangeFlowReport) JSON() any {
	type row struct {
		SenderIdentityID    *core.IdentityID      `json:"senderIdentityId"`
		RecipientIdentityID *core.IdentityID      `json:"recipientIdentityId"`
		Kind                core.ExchangeFlowKind `json:"kind"`
		BucketStartMs       uint64                `json:"bucketStartMs"`
		Count               uint64                `json:"count"`
		Bytes               uint64                `json:"bytes"`
	}
	rows := make([]row, 0, len(r.flow.Rows))
	for _, item := range r.flow.Rows {
		rows = append(rows, row(item))
	}
	return struct {
		ObservedAtMs uint64 `json:"observedAtMs"`
		SinceMs      uint64 `json:"sinceMs"`
		BucketMs     uint64 `json:"bucketMs"`
		Rows         []row  `json:"rows"`
	}{r.flow.ObservedAtMs, r.flow.SinceMs, r.options.bucketMs, rows}
}

func (exchangeFlowReport) HumanStream() output.Stream { return output.Stdout }
func (exchangeFlowReport) ExitStatus() int            { return 0 }

func (r exchangeFlowReport) Human(w io.Writer) error {
	type participants struct {
		sender, recipient core.IdentityID
		kind              core.ExchangeFlowKind
	}
	type amount struct{ count, bytes uint64 }
	totals := make(map[participants]amount)
	keys := make([]participants, 0)
	participantID := func(id *core.IdentityID) core.IdentityID {
		if id == nil {
			return ""
		}
		return *id
	}
	for _, item := range r.flow.Rows {
		key := participants{participantID(item.SenderIdentityID), participantID(item.RecipientIdentityID), item.Kind}
		total, exists := totals[key]
		if !exists {
			keys = append(keys, key)
		}
		if item.Count > math.MaxUint64-total.count || item.Bytes > math.MaxUint64-total.bytes {
			return core.ErrExchangeFlowOverflow
		}
		totals[key] = amount{total.count + item.Count, total.bytes + item.Bytes}
	}
	// Human totals follow the declared native kind order. JSON keeps the
	// storage and rebucket order for stable machine consumption.
	kindOrder := []core.ExchangeFlowKind{core.ExchangeFlowTalk, core.ExchangeFlowReply, core.ExchangeFlowResult, core.ExchangeFlowAck}
	slices.SortFunc(keys, func(a, b participants) int {
		return cmp.Or(cmp.Compare(a.sender, b.sender), cmp.Compare(a.recipient, b.recipient),
			cmp.Compare(slices.Index(kindOrder, a.kind), slices.Index(kindOrder, b.kind)))
	})
	start := time.UnixMilli(int64(r.flow.SinceMs)).UTC().Format("2006-01-02 15:04 UTC")
	if _, err := fmt.Fprintf(w, "Exchange flow since %s (%s)\n", start, exchangeFlowWindowLabel(r.options.windowMs)); err != nil {
		return err
	}
	columns := clistyle.ColumnName
	table := clistyle.NewTable(columns, columns, columns, columns, columns)
	table.SetIndent(0)
	addRow := func(a, b, c, d, e string) {
		table.AddRow(clistyle.Cell{Text: a}, clistyle.Cell{Text: b}, clistyle.Cell{Text: c}, clistyle.Cell{Text: d}, clistyle.Cell{Text: e})
	}
	addRow("SENDER", "RECIPIENT", "KIND", "COUNT", "BYTES")
	for _, key := range keys {
		total := totals[key]
		addRow(r.participant(key.sender), r.participant(key.recipient), string(key.kind),
			strconv.FormatUint(total.count, 10), strconv.FormatUint(total.bytes, 10))
	}
	return table.Write(w, clistyle.Terminal{})
}

func (r exchangeFlowReport) participant(id core.IdentityID) string {
	if id == "" {
		return "unknown"
	}
	if name, ok := r.names[id]; ok {
		return name
	}
	return clistyle.ShortID(string(id))
}

func exchangeFlowWindowLabel(ms uint64) string {
	for _, unit := range []struct {
		scale  uint64
		suffix string
	}{{86_400_000, "d"}, {3_600_000, "h"}, {60_000, "m"}, {1000, "s"}} {
		if ms%unit.scale == 0 && (unit.suffix != "d" || ms >= 2*unit.scale) {
			return strconv.FormatUint(ms/unit.scale, 10) + unit.suffix
		}
	}
	return strconv.FormatUint(ms, 10) + "ms"
}
