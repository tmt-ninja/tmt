//go:build darwin || linux

package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const usageFixtureSession = "44444444-4444-4444-8444-444444444444"

func usageFixtureLine(input, output, cached uint64) string {
	return fmt.Sprintf(`{"timestamp":"2026-10-23T00:00:00.123Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"total_tokens":8},"model_context_window":8000,"total_token_usage":{"input_tokens":%d,"output_tokens":%d,"cached_input_tokens":%d,"total_tokens":%d}},"rate_limits":{"primary":{"used_percent":5,"window_minutes":300,"resets_at":1791948558},"credits":{"balance":"12.340","has_credits":true,"unlimited":false}}}}`+"\n", input, output, cached, input+output)
}

func TestCodexUsageCountersKeepExactCursorAndResetOnEvidenceLoss(t *testing.T) {
	first := "{\"type\":\"turn_context\",\"payload\":{\"model\":\"gpt-5.5\",\"turn_id\":\"fixture\"}}\n" + usageFixtureLine(120, 25, 30)
	source := usage.Source{Tail: []byte(first), Cursor: core.UsageSourceCursor{Device: 2, Inode: 3, Offset: uint64(len(first))}}
	base := nextUsageCounter(&source, nil, false, 10)
	if base == nil || base.Value.Sequence != 1 || base.Value.InputTokens != 120 || base.Value.OutputTokens != 25 ||
		base.Value.CachedInputTokens != 30 || !base.Value.Complete || base.Value.Gap || base.Value.ModelID == nil ||
		*base.Value.ModelID != "gpt-5.5" || base.Value.Credits == nil || base.Value.Credits.Balance != "12.340" ||
		base.Value.RateLimits == nil || base.Value.RateLimits.Windows[0].ResetsAtMs != 1791948558000 {
		t.Fatalf("baseline = %+v", base)
	}
	if got := nextUsageCounter(&source, base, false, 20); got != base {
		t.Fatalf("unchanged sample advanced: %+v", got)
	}
	second := first + usageFixtureLine(140, 30, 35)
	source.Tail, source.Cursor.Offset = []byte(second+"{"), uint64(len(second)+1)
	grown := nextUsageCounter(&source, base, false, 30)
	if grown == nil || grown.Value.Epoch != base.Value.Epoch || grown.Value.Sequence != 2 ||
		grown.Value.Complete || grown.Value.Gap || grown.Value.IncompleteReason == nil ||
		*grown.Value.IncompleteReason != "partial-line" || len(grown.Value.DeltaByModel) != 1 ||
		grown.Value.DeltaByModel[0].InputTokens != 20 {
		t.Fatalf("partial sample = %+v", grown)
	}
	document := usage.CounterDocument(grown)
	if decoded := usage.Previous(document); !reflect.DeepEqual(decoded, grown) {
		t.Fatalf("stored counter = %s, decoded %+v", document, decoded)
	}
	source.Tail, source.Cursor.Offset = []byte(second+`{"type":"other"}`+"\n"), uint64(len(second+`{"type":"other"}`+"\n"))
	caught := nextUsageCounter(&source, grown, false, 40)
	if caught == nil || !caught.Value.Complete || caught.Value.Sequence != 3 || caught.Value.Epoch != grown.Value.Epoch {
		t.Fatalf("caught-up sample = %+v", caught)
	}
	replaced := usageFixtureLine(3, 4, 2)
	source.Tail, source.Cursor = []byte(replaced), core.UsageSourceCursor{Device: 2, Inode: 4, Offset: uint64(len(replaced))}
	reset := nextUsageCounter(&source, caught, false, 50)
	if reset == nil || reset.Value.Sequence != 1 || !reset.Value.Gap || reset.Value.Complete || reset.Value.Epoch == caught.Value.Epoch {
		t.Fatalf("replacement = %+v", reset)
	}
	bad := first + strings.Replace(usageFixtureLine(140, 30, 35), `"total_tokens":170`, `"total_tokens":1`, 1)
	source.Tail, source.Cursor.Offset = []byte(bad), uint64(len(bad))
	if got := nextUsageCounter(&source, base, false, 60); got != nil {
		t.Fatalf("corrupt newest counter reused older metadata: %+v", got)
	}
}

func TestCodexUsageCollectionRequiresConsentAndReadableExactSource(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	provider := t.TempDir()
	t.Setenv("CODEX_HOME", provider)
	path := filepath.Join(provider, "sessions", "2026", "10", "23")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(path, "rollout-fixture-"+usageFixtureSession+".jsonl")
	writeUsageFixture(t, file, usageFixtureLine(120, 25, 30))
	paneStart := "ps-v1:Sat Jan 1 00:00:00 2000"
	owner := core.ProcessIncarnation{PID: 3002, StartIdentity: paneStart}
	program := core.ProcessIncarnation{PID: 3003, StartIdentity: paneStart}
	id := core.Identity{ID: "11111111-1111-4111-8111-111111111111", Name: "Worker", CanonicalName: "worker"}
	session := usageFixtureSession
	binding := core.Binding{ID: "22222222-2222-4222-8222-222222222222", IdentityID: id.ID, PaneID: "%3", PanePID: owner.PID, PaneIncarnation: &paneStart,
		Server:  core.ServerEvidence{Host: "tmux", ID: "33333333-3333-4333-8333-333333333333", Socket: "/fixture.sock", PID: 1, StartTime: "fixture"},
		Session: core.BindingSessionState{RuntimeState: "running", ProviderSessionID: &session, LaunchOwner: &owner, Runtime: &program}}
	target := core.RuntimeUsageTarget{Binding: binding, Driver: core.DriverCodex, Mode: core.ResumeRuntimeEmbedded, Session: session, Fence: "saved-fence"}
	calls, after := 0, false
	runner := usageTestProcess(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		calls++
		text := "Sat Jan 1 00:00:00 2000 S\n"
		if after && calls == 4 {
			text = "Sat Jan 1 00:00:01 2000 S\n"
		}
		return ports.Bounded{Stdout: []byte(text)}, nil
	})
	probe := func(_ context.Context, expected core.Binding) (core.EndpointProbe, error) {
		if !reflect.DeepEqual(expected, binding) {
			t.Fatal("unexpected binding probe")
		}
		marker := binding.Marker(id)
		return core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server, Panes: []core.PaneObservation{
			{ID: binding.PaneID, PID: binding.PanePID, Incarnation: &paneStart, Marker: &marker},
		}}, nil
	}
	collect := func() *core.RuntimeUsageObservation {
		t.Helper()
		got, err := CollectUsage(t.Context(), root, runner, id, target, probe, 42)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := collect(); got != nil || calls != 0 {
		t.Fatalf("no owned Stop: %+v, probes %d", got, calls)
	}
	hooks := filepath.Join(provider, "hooks.json")
	config, err := json.Marshal(map[string]any{"hooks": map[string]any{"Stop": []any{observerHook("'/fixture/tmt' __hook codex")}}})
	if err != nil {
		t.Fatal(err)
	}
	writeUsageFixture(t, hooks, string(config))
	record := filepath.Join(root.Dir, "setup-record.json")
	if got := collect(); got == nil || got.Reading == nil || calls != 4 {
		t.Fatalf("legacy missing setup record: %+v, probes %d", got, calls)
	}
	calls = 0
	writeUsageFixture(t, record, `{"version":1,"hooks":[{"driver":"codex"}]}`)
	if got := collect(); got != nil || calls != 0 {
		t.Fatalf("malformed setup record: %+v, probes %d", got, calls)
	}
	writeUsageFixture(t, record, fmt.Sprintf(`{"version":1,"hooks":[{"driver":"codex","settings":%q,"launcher":"/fixture/tmt","usage":false}]}`, hooks))
	if got := collect(); got != nil || calls != 0 {
		t.Fatalf("exact opt out: %+v, probes %d", got, calls)
	}
	writeUsageFixture(t, record, `{"version":1,"hooks":[]}`)
	got := collect()
	if got == nil || !reflect.DeepEqual(got.Expected, target) || got.Reading == nil || got.Locator == nil ||
		*got.Locator != "2026/10/23/rollout-fixture-"+usageFixtureSession+".jsonl" ||
		got.NextState == nil || got.NextState.Version != 4 || calls != 4 {
		t.Fatalf("exact sample = %+v, probes %d", got, calls)
	}
	calls, after = 0, true
	if got := collect(); got != nil || calls != 4 {
		t.Fatalf("changed runtime committed: %+v, probes %d", got, calls)
	}
	after = false
	writeUsageFixture(t, file, `{"type":"other"}`+"\n")
	if got := collect(); got == nil || got.Reading != nil || got.NextState != nil {
		t.Fatalf("admitted no counter = %+v", got)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if got := collect(); got != nil {
		t.Fatalf("no readable source committed: %+v", got)
	}
}

func TestCodexUsageLocatorRejectsLinksEscapesAndAmbiguity(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	name := "rollout-fixture-" + usageFixtureSession + ".jsonl"
	outsideFile := filepath.Join(outside, name)
	writeUsageFixture(t, outsideFile, usageFixtureLine(1, 2, 0))
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	for _, locator := range []string{"../" + name, "./" + name, "linked/" + name, outsideFile} {
		if got, err := readUsageSource(t.Context(), root, &locator, usageFixtureSession, nil); got != nil || err != nil {
			t.Fatalf("locator %s: %+v, %v", locator, got, err)
		}
	}
	writeUsageFixture(t, filepath.Join(root, name), usageFixtureLine(1, 2, 0))
	if got, err := readUsageSource(t.Context(), root, nil, usageFixtureSession, nil); got == nil || err != nil {
		t.Fatalf("unique rollout: %+v, %v", got, err)
	}
	dir := filepath.Join(root, "other")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	writeUsageFixture(t, filepath.Join(dir, name), usageFixtureLine(1, 2, 0))
	if got, err := readUsageSource(t.Context(), root, nil, usageFixtureSession, nil); got != nil || err != nil {
		t.Fatalf("ambiguous rollout: %+v, %v", got, err)
	}
}

type usageTestProcess func(context.Context, ports.ProcessSpec) (ports.Bounded, error)

func (f usageTestProcess) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	return f(ctx, spec)
}

func writeUsageFixture(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}
