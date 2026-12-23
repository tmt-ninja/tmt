package cli

import (
	"context"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// Native permits fractional units only when they resolve to whole milliseconds.
func routeGrantDuration(text string) uint64 {
	number, unit := text, uint64(1000)
	for _, suffix := range []struct {
		label string
		ms    uint64
	}{
		{"ms", 1}, {"s", 1000}, {"m", 60_000}, {"h", 3_600_000}, {"d", core.OrchMaxGrantMs},
	} {
		if raw, ok := strings.CutSuffix(text, suffix.label); ok {
			number, unit = raw, suffix.ms
			break
		}
	}
	whole, fraction, point := strings.Cut(number, ".")
	if !decimalText(whole) || point && (!decimalText(fraction) || len(fraction) > 9) {
		return 0
	}
	count, err := strconv.ParseUint(whole, 10, 64)
	if err != nil || count > core.OrchMaxGrantMs/unit {
		return 0
	}
	ms := count * unit
	if point {
		digits, _ := strconv.ParseUint(fraction, 10, 64)
		scale := uint64(1)
		for range fraction {
			scale *= 10
		}
		if digits*unit%scale != 0 {
			return 0
		}
		ms += digits * unit / scale
	}
	if ms > core.OrchMaxGrantMs {
		return 0
	}
	return ms
}

type routeAllowReport struct {
	preview orchestration.RouteAllowPreview
	result  *orchestration.RouteAllowResult
}

func (r routeAllowReport) JSON() any {
	if r.result != nil {
		return *r.result
	}
	return r.preview
}
func (r routeAllowReport) HumanStream() output.Stream { return output.Stdout }
func (r routeAllowReport) ExitStatus() int            { return 0 }
func (r routeAllowReport) Human(w io.Writer) error {
	if r.result == nil {
		return nil
	}
	return clistyle.WriteDetail(w, outputTerminal(w), "Orchestration saved", []clistyle.DetailField{
		{Label: "configuration revision", Value: strconv.FormatUint(r.result.ConfigurationRevision, 10)},
	})
}

func (app application) runOrchRouteAllow(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	var duration uint64
	if inv.has("until") {
		duration = routeGrantDuration(inv.options["until"])
		if duration == 0 {
			return publish(stdout, stderr, talkUsage("--until needs a positive ms/s/m/h duration of at most 24 hours."), inv.json)
		}
	}
	report := withOrchStore(ctx, root, func(store orchStore, now uint64) output.Report {
		ids, actor, failure := app.orchWritePair(ctx, root, store, inv)
		if failure != nil {
			return failure
		}
		until := now + duration
		if duration == 0 {
			var problem *core.RequestFailure
			until, problem = orchestration.DefaultRouteAllowUntil(ctx, store, ids[0], now)
			if problem != nil {
				return bindingFailure(problem.Code, problem.Message, problem.Status)
			}
		}
		mutation := orchestration.RouteAllow{Kind: "route.allow", FromID: ids[0], ToID: ids[1], UntilMs: until, ActorID: actor}
		preview, problem := orchestration.PreviewRouteAllow(ctx, store, mutation, now)
		if problem != nil {
			return bindingFailure(problem.Code, problem.Message, problem.Status)
		}
		approved := inv.has("yes")
		if !inv.json {
			// Native write_human: the preview detail, each change, then the
			// overview after the change.
			human := previewReport{view: orchestration.PreviewView{Changes: preview.Changes, After: preview.After}}
			if err := human.Human(stdout); err != nil {
				return bindingFailure("OUTPUT_ERROR", "Could not print orchestration preview.", 1)
			}
			if !approved {
				var err error
				approved, err = askOrchWriteConsent(app.stdin, stderr, "Save this orchestration change", "Not saved.")
				if err != nil {
					return bindingFailure("OUTPUT_ERROR", "Could not read orchestration consent.", 1)
				}
			}
		}
		result := routeAllowReport{preview: preview}
		if approved {
			applied, problem := orchestration.ApplyRouteAllow(ctx, store, mutation, preview.Approval(), func() uint64 { return uint64(time.Now().UnixMilli()) })
			if problem != nil {
				return bindingFailure(problem.Code, problem.Message, problem.Status)
			}
			result.result = &applied
		}
		return result
	})
	return publish(stdout, stderr, report, inv.json)
}
