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
	"time"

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
	base := readUsageCounter(&source, nil, counterOptions{}, 10)
	if base == nil || base.Value.Sequence != 1 || base.Value.InputTokens != 120 || base.Value.OutputTokens != 25 ||
		base.Value.CachedInputTokens != 30 || !base.Value.Complete || base.Value.Gap || base.Value.ModelID == nil ||
		*base.Value.ModelID != "gpt-5.5" || base.Value.Credits == nil || base.Value.Credits.Balance != "12.340" ||
		base.Value.RateLimits == nil || base.Value.RateLimits.Windows[0].ResetsAtMs != 1791948558000 {
		t.Fatalf("baseline = %+v", base)
	}
	if got := readUsageCounter(&source, base, counterOptions{}, 20); got != base {
		t.Fatalf("unchanged sample advanced: %+v", got)
	}
	second := first + usageFixtureLine(140, 30, 35)
	source.Tail, source.Cursor.Offset = []byte(second+"{"), uint64(len(second)+1)
	grown := readUsageCounter(&source, base, counterOptions{}, 30)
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
	caught := readUsageCounter(&source, grown, counterOptions{}, 40)
	if caught == nil || !caught.Value.Complete || caught.Value.Sequence != 3 || caught.Value.Epoch != grown.Value.Epoch {
		t.Fatalf("caught-up sample = %+v", caught)
	}
	replaced := usageFixtureLine(3, 4, 2)
	source.Tail, source.Cursor = []byte(replaced), core.UsageSourceCursor{Device: 2, Inode: 4, Offset: uint64(len(replaced))}
	reset := readUsageCounter(&source, caught, counterOptions{}, 50)
	if reset == nil || reset.Value.Sequence != 1 || !reset.Value.Gap || reset.Value.Complete || reset.Value.Epoch == caught.Value.Epoch {
		t.Fatalf("replacement = %+v", reset)
	}
	bad := first + strings.Replace(usageFixtureLine(140, 30, 35), `"total_tokens":170`, `"total_tokens":1`, 1)
	source.Tail, source.Cursor.Offset = []byte(bad), uint64(len(bad))
	if got := readUsageCounter(&source, base, counterOptions{}, 60); got != nil {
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
		if got, err := readUsageSource(t.Context(), root, &locator, usageFixtureSession, usageScan{}, nil); got != nil || err != nil {
			t.Fatalf("locator %s: %+v, %v", locator, got, err)
		}
	}
	writeUsageFixture(t, filepath.Join(root, name), usageFixtureLine(1, 2, 0))
	if got, err := readUsageSource(t.Context(), root, nil, usageFixtureSession, usageScan{}, nil); got == nil || err != nil {
		t.Fatalf("unique rollout: %+v, %v", got, err)
	}
	dir := filepath.Join(root, "other")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	writeUsageFixture(t, filepath.Join(dir, name), usageFixtureLine(1, 2, 0))
	if got, err := readUsageSource(t.Context(), root, nil, usageFixtureSession, usageScan{}, nil); got != nil || err != nil {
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

// A delta larger than the 1 MiB tail keeps its model attribution because the
// head scan streams from the stored cursor; a delta past the scan bound stays
// unattributed with a named incomplete reason.
func TestCodexUsageAttributesDeltaLargerThanTail(t *testing.T) {
	turn := "{\"type\":\"turn_context\",\"payload\":{\"model\":\"gpt-6.3-astra\",\"turn_id\":\"t1\"}}\n"
	first := turn + usageFixtureLine(100, 10, 50)
	filler := "{\"type\":\"response_item\",\"payload\":{\"text\":\"" + strings.Repeat("x", 4000) + "\"}}\n"
	body := strings.Repeat(filler, 3*1024*1024/len(filler)+1)
	second := first + body + usageFixtureLine(900, 40, 500)
	root := t.TempDir()
	locator := "2026/10/23/rollout-x-" + usageFixtureSession + ".jsonl"
	_ = os.MkdirAll(filepath.Dir(filepath.Join(root, locator)), 0o700)
	writeUsageFixture(t, filepath.Join(root, locator), first)
	baseSource, err := readUsageSource(t.Context(), root, &locator, usageFixtureSession, usageScan{}, nil)
	if err != nil || baseSource == nil {
		t.Fatalf("base source = %+v, %v", baseSource, err)
	}
	base := readUsageCounter(baseSource, nil, counterOptions{}, 10)
	if base == nil || base.Value.ModelID == nil {
		t.Fatalf("base = %+v", base)
	}
	writeUsageFixture(t, filepath.Join(root, locator), second)
	source, err := readUsageSource(t.Context(), root, &locator, usageFixtureSession, usageScan{from: base.Cursor}, nil)
	if err != nil || source == nil || source.Head == nil || !source.Head.Done || uint64(len(source.Tail)) >= source.Cursor.Offset-base.Cursor.Offset {
		t.Fatalf("source = %+v, %v", source, err)
	}
	next := readUsageCounter(source, base, counterOptions{}, 20)
	if next == nil || !next.Value.Complete || len(next.Value.DeltaByModel) != 1 ||
		next.Value.DeltaByModel[0].ModelID != "gpt-6.3-astra" || next.Value.DeltaByModel[0].InputTokens != 800 {
		t.Fatalf("delta larger than the tail = %+v", next)
	}
	previous := next
	// Without the scan the same delta is unattributed and says so.
	source, err = readUsageSource(t.Context(), root, &locator, usageFixtureSession, usageScan{}, nil)
	if err != nil || source == nil {
		t.Fatal(err)
	}
	next = readUsageCounter(source, base, counterOptions{}, 30)
	if next == nil || next.Value.Complete || len(next.Value.DeltaByModel) != 0 ||
		next.Value.IncompleteReason == nil || *next.Value.IncompleteReason != "attribution-budget" {
		t.Fatalf("unscanned delta = %+v", next)
	}

	// The turn context is still outside the tail, but both subsequent
	// samples advance by only one record and need no head scan.
	for i := uint64(1); i <= 2; i++ {
		second += usageFixtureLine(900+10*i, 40+i, 500)
		writeUsageFixture(t, filepath.Join(root, locator), second)
		tail, err := readUsageSource(t.Context(), root, &locator, usageFixtureSession, usageScan{from: previous.Cursor}, nil)
		if err != nil || tail == nil || tail.Head != nil || tail.Cursor.Offset-uint64(len(tail.Tail)) > previous.Cursor.Offset {
			t.Fatalf("expected ordinary tail sample %d: %v", i, err)
		}
		invalid := "invalid model"
		for _, id := range []*string{nil, &invalid} {
			unknown := *previous
			unknown.Value.ModelID = id
			got := readUsageCounter(tail, &unknown, counterOptions{}, 30+i)
			if got == nil || got.Value.ModelID != nil || len(got.Value.DeltaByModel) != 0 {
				t.Fatalf("unproven model on sample %d: %+v", i, got)
			}
		}
		previous = readUsageCounter(tail, previous, counterOptions{}, 30+i)
		if previous == nil || !previous.Value.Complete || previous.Value.ModelID == nil || *previous.Value.ModelID != "gpt-6.3-astra" ||
			len(previous.Value.DeltaByModel) != 1 || previous.Value.DeltaByModel[0].ModelID != "gpt-6.3-astra" ||
			previous.Value.DeltaByModel[0].InputTokens != 10 || previous.Value.DeltaByModel[0].OutputTokens != 1 {
			t.Fatalf("ordinary tail sample %d: %+v", i, previous)
		}
	}
}

func stampedLine(at string, input, output, cached uint64) string {
	return fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"total_tokens":8},"model_context_window":8000,"total_token_usage":{"input_tokens":%d,"output_tokens":%d,"cached_input_tokens":%d,"total_tokens":%d}}}}`+"\n",
		at, input, output, cached, input+output)
}

func stampedTurn(at, model string) string {
	return fmt.Sprintf(`{"timestamp":%q,"type":"turn_context","payload":{"model":%q,"turn_id":"t"}}`+"\n", at, model)
}

func creditFixture(t *testing.T, text string, startMs *uint64) *core.UsageCounterState {
	t.Helper()
	root := t.TempDir()
	locator := "2026/12/18/rollout-x-" + usageFixtureSession + ".jsonl"
	if err := os.MkdirAll(filepath.Dir(filepath.Join(root, locator)), 0o700); err != nil {
		t.Fatal(err)
	}
	writeUsageFixture(t, filepath.Join(root, locator), text)
	source, err := readUsageSource(t.Context(), root, &locator, usageFixtureSession, usageScan{from: &core.UsageSourceCursor{}, startMs: startMs}, nil)
	if err != nil || source == nil {
		t.Fatalf("source = %+v, %v", source, err)
	}
	return readUsageCounter(source, nil, counterOptions{credit: &creditRequest{startMs: startMs}}, 1_000)
}

func ms(t *testing.T, stamp string) *uint64 {
	t.Helper()
	at, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		t.Fatal(err)
	}
	return new(uint64(at.UnixMilli()))
}

func TestCodexFirstSampleCreditsOnlyWhatTheRuntimeUsed(t *testing.T) {
	start := ms(t, "2026-12-18T10:00:00Z")
	t.Run("a new session credits from zero", func(t *testing.T) {
		got := creditFixture(t, stampedTurn("2026-12-18T10:00:05Z", "gpt-6.3-astra")+stampedLine("2026-12-18T10:01:00Z", 900, 40, 500), start)
		if got == nil || got.Value.StartCredit == nil || *got.Value.StartCredit != (core.UsageTokens{InputTokens: 900, OutputTokens: 40, CachedInputTokens: 500}) ||
			!got.Value.Complete || len(got.Value.DeltaByModel) != 1 || got.Value.DeltaByModel[0].ModelID != "gpt-6.3-astra" || got.Value.DeltaByModel[0].InputTokens != 900 {
			t.Fatalf("new session = %+v", got)
		}
	})
	t.Run("a resumed session credits only post-start usage", func(t *testing.T) {
		text := stampedLine("2026-12-17T09:00:00Z", 1000, 50, 600) + stampedLine("2026-12-18T10:00:00Z", 1100, 60, 650) +
			stampedTurn("2026-12-18T10:00:30Z", "gpt-6.3-astra") + stampedLine("2026-12-18T10:02:00Z", 1500, 90, 800)
		got := creditFixture(t, text, start)
		if got == nil || got.Value.StartCredit == nil || *got.Value.StartCredit != (core.UsageTokens{InputTokens: 400, OutputTokens: 30, CachedInputTokens: 150}) ||
			got.Value.InputTokens != 1500 || len(got.Value.DeltaByModel) != 1 || got.Value.DeltaByModel[0].InputTokens != 400 {
			t.Fatalf("resumed session = %+v", got)
		}
	})
	t.Run("an unknown start credits nothing and says so", func(t *testing.T) {
		got := creditFixture(t, stampedTurn("2026-12-18T10:00:05Z", "gpt-6.3-astra")+stampedLine("2026-12-18T10:01:00Z", 900, 40, 500), nil)
		if got == nil || got.Value.StartCredit != nil || got.Value.Complete || got.Value.IncompleteReason == nil || *got.Value.IncompleteReason != "runtime-start" {
			t.Fatalf("unknown start = %+v", got)
		}
	})
	t.Run("a second sample never credits again", func(t *testing.T) {
		first := creditFixture(t, stampedTurn("2026-12-18T10:00:05Z", "gpt-6.3-astra")+stampedLine("2026-12-18T10:01:00Z", 900, 40, 500), start)
		source := usage.Source{Tail: []byte(stampedLine("2026-12-18T10:03:00Z", 1000, 45, 550)), Cursor: core.UsageSourceCursor{Device: 1, Inode: 1, Offset: 10}}
		first.Cursor = &core.UsageSourceCursor{Device: 1, Inode: 1, Offset: 5}
		if next := readUsageCounter(&source, first, counterOptions{credit: &creditRequest{startMs: start}}, 2_000); next == nil || next.Value.StartCredit != nil {
			t.Fatalf("second sample = %+v", next)
		}
	})
}

func TestRuntimeStartIsTheRecordedUTCSecond(t *testing.T) {
	got := runtimeStartMs(&core.ProcessIncarnation{PID: 1, StartIdentity: "ps-v1:Tue Dec 15 05:36:28 2026"})
	if got == nil || *got != 1797312988000 {
		t.Fatalf("start = %v", got)
	}
	for _, bad := range []string{"", "ps-v1:garbage", "native:123"} {
		if runtimeStartMs(&core.ProcessIncarnation{StartIdentity: bad}) != nil {
			t.Fatalf("%q parsed", bad)
		}
	}
	if runtimeStartMs(nil) != nil {
		t.Fatal("nil runtime parsed")
	}
}

func TestCodexCompactBoundary(t *testing.T) {
	root, provider := home.Root{Dir: t.TempDir()}, t.TempDir()
	t.Setenv("CODEX_HOME", provider)
	dir := filepath.Join(provider, "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rollout-fixture-"+usageFixtureSession+".jsonl")
	prefix := strings.Repeat("x", usage.TailLimit) + "\n"
	const marker = `{"type":"compacted","payload":{}}` + "\n"
	writeUsageFixture(t, path, prefix+marker+`{"type":"event_msg","payload":{"type":"context_compacted"}}`+"\n")
	if CompactBoundary(t.Context(), root, usageFixtureSession, path) != 0 {
		t.Fatal("read without consent")
	}
	config, err := json.Marshal(map[string]any{"hooks": map[string]any{"Stop": []any{observerHook("'/fixture/tmt' __hook codex")}}})
	if err != nil {
		t.Fatal(err)
	}
	writeUsageFixture(t, filepath.Join(provider, "hooks.json"), string(config))
	if got := CompactBoundary(t.Context(), root, usageFixtureSession, path); got != uint64(len(prefix)+len(marker)) {
		t.Fatalf("absolute boundary end %d", got)
	}
	if CompactBoundary(t.Context(), root, "other", path) != 0 {
		t.Fatal("accepted a different session")
	}
}
