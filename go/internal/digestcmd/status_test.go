package digestcmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/settings"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/digesthistory"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

func TestDigestStatusWarnsOnlyAfterThreeMissedMinutes(t *testing.T) {
	doc := statusDocument{Global: statusGlobal{Enabled: true}, Tick: statusTick{Last: new(uint64(60000))}}
	for _, tc := range []struct {
		at   uint64
		warn bool
	}{{59000, false}, {240000, false}, {240001, true}, {8 * 60 * minuteMillis, true}} {
		doc.Observed = tc.at
		var output bytes.Buffer
		doc.warnStalledTick(&output)
		if bytes.Contains(output.Bytes(), []byte("tmt tick status --json")) != tc.warn {
			t.Fatalf("at %d: %s", tc.at, output.String())
		}
	}
	doc.Tick.Last = nil
	var output bytes.Buffer
	doc.warnStalledTick(&output)
	if output.Len() != 0 {
		t.Fatal("first use reported a stalled clock")
	}
	doc.Members = []statusMember{{Held: new(uint64(1)), Age: new(uint64(3*minuteMillis + 1))}}
	doc.warnStalledTick(&output)
	if !bytes.Contains(output.Bytes(), []byte("no tick record")) {
		t.Fatal("silent backlog without a heartbeat")
	}
}

func TestStatusSeparatesUnknownStatsAndKnownAutoCap(t *testing.T) {
	id := "10000000-0000-4000-8000-000000000001"
	name := "worker"
	path := filepath.Join(t.TempDir(), "digest.toml")
	configText := "default = '5m'\n[members." + id + "]\nmode = 'auto'\nmaxCount = 3\n"
	if err := os.WriteFile(path, []byte(configText), 0600); err != nil {
		t.Fatal(err)
	}
	config, failure := settings.LoadForTick(path)
	if failure != nil {
		t.Fatal(failure.Message)
	}
	identity := statusIdentity{ID: id, Name: &name}
	unknown := computeStatusRow(config, identity, nil, 1000)
	if unknown.Held != nil || unknown.TimeToSend != nil || len(unknown.Labels) != 2 || unknown.Labels[1].Text != "Unknown" {
		t.Fatalf("unknown stats became known: %+v", unknown)
	}
	var stats tickDocument
	if err := json.Unmarshal([]byte(`{"heldCount":3,"observedAtMs":1000,"oldestHeldAgeMs":null}`), &stats); err != nil {
		t.Fatal(err)
	}
	capped := computeStatusRow(config, identity, stats, 1000)
	if capped.Held == nil || *capped.Held != 3 || capped.Next != nil || capped.TimeToSend == nil ||
		*capped.TimeToSend != 0 || len(capped.Labels) != 3 || capped.Labels[2].Text != "Due now" {
		t.Fatalf("exact auto cap reported the wrong deadline: %+v", capped)
	}
}

func TestDeliveryStatus(t *testing.T) {
	const now uint64 = 100 * minuteMillis
	one, zero := new(uint64(1)), new(uint64(0))
	tick := new(now - tickLimit)
	stuck := &digesthistory.DeliveryFailure{SinceMs: 1, Outcome: "not_idle"}
	row := statusMember{Mode: "interval", Interval: new(uint64(30 * minuteMillis)), Held: one, Due: one, Age: new(now)}
	for _, tc := range []struct {
		name             string
		enabled, history bool
		mode             string
		held, due, last  *uint64
		failure          *digesthistory.DeliveryFailure
		state, reason    string
	}{
		{"global off", false, false, "interval", nil, nil, nil, nil, "none", "off"},
		{"member off", true, false, "off", nil, nil, nil, nil, "none", "off"},
		{"no stats", true, true, "interval", nil, one, tick, stuck, "unknown", "no_data"},
		{"no due count", true, true, "interval", zero, nil, nil, nil, "unknown", "no_data"},
		{"history failed", true, false, "interval", zero, one, nil, nil, "unknown", "no_data"},
		{"empty", true, true, "interval", zero, zero, nil, nil, "ok", ""},
		{"never ticked", true, true, "interval", one, zero, nil, stuck, "unknown", "no_tick"},
		{"tick stopped", true, true, "interval", one, one, new(*tick - 1), stuck, "unknown", "no_tick"},
		{"old held but ineligible", true, true, "interval", one, zero, tick, stuck, "ok", "not_deliverable"},
		{"first due", true, true, "interval", one, one, tick, nil, "ok", ""},
		{"never delivered", true, true, "interval", one, one, tick, stuck, "late", "not_idle"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := row
			r.Mode, r.Held, r.Due = tc.mode, tc.held, tc.due
			got := deliveryStatus(now, tc.enabled, r, tc.last, tc.failure, tc.history)
			if got.State != tc.state || got.Reason != tc.reason {
				t.Fatalf("%+v", got)
			}
		})
	}
	for _, limit := range []uint64{30 * minuteMillis, 5 * minuteMillis} {
		if limit == 5*minuteMillis {
			row.Mode, row.Interval, row.Caps = "auto", nil, &statusCaps{Wait: limit}
		}
		for delta, state := range []string{"ok", "late"} {
			f := digesthistory.DeliveryFailure{SinceMs: now - 2*limit - uint64(delta), Outcome: "error"}
			got := deliveryStatus(now, true, row, tick, &f, true)
			if got.State != state || got.Limit == nil || *got.Limit != limit || got.FailingSince == nil || *got.FailingSince != f.SinceMs {
				t.Fatalf("%s +%d: %+v", row.Mode, delta, got)
			}
		}
	}
}

func TestStatusDeliveryHistoryEvidence(t *testing.T) {
	t.Setenv("TMT_DIGEST_PRICING_URL", "off")
	ctx := t.Context()
	root := t.TempDir()
	const id = "10000000-0000-4000-8000-000000000001"
	if err := os.WriteFile(filepath.Join(root, "digest.toml"), []byte("enabled = true\ndefault = '5m'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	now := uint64(time.Now().UnixMilli())
	age := uint64(2 * 60 * minuteMillis)
	held, due := uint64(3), uint64(2)
	c := coreClient{program: "/fake-core", run: func(r invoke.Request, _ func() bool) (*invoke.Output, *invoke.Error) {
		var req struct{ Operation string }
		if r.Args[0] == "api" {
			if err := json.Unmarshal(r.Input, &req); err != nil {
				t.Fatal(err)
			}
		} else {
			req.Operation = r.Args[0]
		}
		var reply string
		switch req.Operation {
		case "config":
			reply = fmt.Sprintf(`{"paths":{"global":%q}}`, filepath.Join(root, "global"))
		case "identity":
			reply = `{"identities":[{"id":"` + id + `","name":"worker"}]}`
		case "storage.root":
			reply = fmt.Sprintf(`{"dataRoot":%q}`, root)
		case "digest.stats.show":
			reply = fmt.Sprintf(`{"stats":[{"identityId":%q,"heldCount":%d,"dueCount":%d,"observedAtMs":%d,"oldestHeldAgeMs":%d}]}`, id, held, due, now, age)
		default:
			t.Fatal(req.Operation)
		}
		return &invoke.Output{Stdout: []byte(reply)}, nil
	}}
	check := func(state, reason string) {
		t.Helper()
		body, failure := c.status(ctx, "24h", 0, io.Discard)
		var doc statusDocument
		if failure != nil || json.Unmarshal(body, &doc) != nil || len(doc.Members) != 1 {
			t.Fatalf("status failed: %+v", failure)
		}
		m := doc.Members[0]
		if m.Due == nil || *m.Due != due || m.Delivery.State != state || m.Delivery.Reason != reason {
			t.Errorf("want %s/%s, got %+v", state, reason, m.Delivery)
		}
		if state == "ok" && m.Delivery.FailingSince != nil {
			t.Errorf("unexpected failure at %d", *m.Delivery.FailingSince)
		}
	}
	check("unknown", "no_data")
	tick, err := digest.AcquireComponentTick(root)
	if err != nil || tick == nil {
		t.Fatalf("tick lock: %v", err)
	}
	tick.Record(now)
	tick.Close()
	check("unknown", "no_data") // A fresh tick can precede creation of history.
	h, err := digesthistory.Open(ctx, root, true)
	if err != nil {
		t.Fatal(err)
	}
	check("ok", "")
	decision := digesthistory.Decision{
		Identity: id, AtMs: now - 60*minuteMillis, Rule: "interval_deadline", IntervalMs: new(uint64(300000)),
		HeldCount: 3, OldestHeldAgeMs: new(uint64(1_000_000)), Outcome: new("unavailable"),
	}
	if err := h.RecordDecision(ctx, decision); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	check("late", "unavailable")
	// The original message left without a delivery. Only the replacement is held.
	held, due = 1, 1
	age = 1000
	check("ok", "")
	age = 60 * minuteMillis
	check("ok", "")
	age++
	check("late", "unavailable")
	age = now + 1
	check("unknown", "no_data")
	age = 2 * 60 * minuteMillis
	if err := os.WriteFile(filepath.Join(root, "digest", "history", "history.sqlite"), []byte("invalid SQLite"), 0600); err != nil {
		t.Fatal(err)
	}
	check("unknown", "no_data")
}
