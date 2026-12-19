//go:build darwin || linux

package claude

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestClaudeUsageAppendsGroupsOnceWithoutReplayingHistory(t *testing.T) {
	root := t.TempDir()
	locator := "project/fixture.jsonl"
	if err := os.Mkdir(filepath.Join(root, "project"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, locator)
	line := func(id string, output uint64) string {
		return fmt.Sprintf(`{"type":"assistant","requestId":"request","message":{"id":%q,"model":"claude-sonnet","usage":{"input_tokens":10,"output_tokens":%d,"cache_read_input_tokens":2,"cache_creation_input_tokens":3}}}`+"\n", id, output)
	}
	source := func(data string) *usage.Source {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := usage.ReadScopedSource(t.Context(), root, locator)
		if err != nil || got == nil {
			t.Fatalf("source %v, %v", got, err)
		}
		return got
	}
	old := line("old", 3)
	base := usage.Appended(t.Context(), source(old), nil, 1, claudeUsageMessage, true)
	if base == nil || base.Value.InputTokens != 0 || !base.Value.Complete || base.Cursor.Last != usage.HashID("old") {
		t.Fatalf("historical baseline = %+v", base)
	}
	data := old + line("old", 3) + line("new", 4)
	next := usage.Appended(t.Context(), source(data), base, 2, claudeUsageMessage, true)
	if next == nil || next.Value.InputTokens != 15 || next.Value.OutputTokens != 4 || next.Value.CachedInputTokens != 2 ||
		next.Value.CacheWriteTokens == nil || *next.Value.CacheWriteTokens != 3 || next.Value.Sequence != 2 ||
		len(next.Value.DeltaByModel) != 1 || next.Value.DeltaByModel[0].ModelID != "claude-sonnet" {
		t.Fatalf("increment = %+v", next)
	}
	if observed := usage.LatestContext(source(data), 2, claudeUsageContext); observed == nil || observed.Tokens != 15 {
		t.Fatalf("context usage = %+v", observed)
	}
	nextSource := source(data)
	if got := usage.Appended(t.Context(), nextSource, next, 3, claudeUsageMessage, true); got != next {
		t.Fatalf("unchanged cursor advanced: %+v", got)
	}
	conflict := usage.Appended(t.Context(), source(data+line("new", 9)), next, 4, claudeUsageMessage, true)
	if conflict == nil || !conflict.Value.Gap || conflict.Value.Complete || conflict.Value.Epoch == next.Value.Epoch || conflict.Value.InputTokens != 0 {
		t.Fatalf("conflicting repeat = %+v", conflict)
	}
}

func TestClaudeUsageCollectorRequiresOwnedSettingsAndScopedLocator(t *testing.T) {
	root, config := home.Root{Dir: t.TempDir()}, t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	project := filepath.Join(config, "projects", "project")
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	locator := "project/fixture.jsonl"
	if err := os.WriteFile(filepath.Join(project, "fixture.jsonl"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	start := "ps-v1:Sat Jan 1 00:00:00 2000"
	owner := core.ProcessIncarnation{PID: 3002, StartIdentity: start}
	program := core.ProcessIncarnation{PID: 3003, StartIdentity: start}
	session := "11111111-1111-4111-8111-111111111111"
	id := core.Identity{ID: "33333333-3333-4333-8333-333333333333", Name: "Worker", CanonicalName: "worker"}
	binding := core.Binding{ID: "22222222-2222-4222-8222-222222222222", IdentityID: id.ID, PaneID: "%3", PanePID: owner.PID, PaneIncarnation: &start,
		Server:  core.ServerEvidence{Host: "tmux", Socket: "/fixture.sock", ID: "server-id", PID: 4, StartTime: "fixture"},
		Session: core.BindingSessionState{RuntimeState: "running", ProviderSessionID: &session, LaunchOwner: &owner, Runtime: &program}}
	target := core.RuntimeUsageTarget{Binding: binding, Driver: core.DriverClaude, Mode: "default", Session: session, Locator: &locator, Fence: "exact"}
	var calls int
	runner := claudeUsageTestRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		calls++
		return ports.Bounded{Stdout: []byte("Sat Jan 1 00:00:00 2000 S\n")}, nil
	})
	probe := func(context.Context, core.Binding) (core.EndpointProbe, error) {
		marker := binding.Marker(id)
		return core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server, Panes: []core.PaneObservation{{ID: binding.PaneID, PID: binding.PanePID, Incarnation: &start, Marker: &marker}}}, nil
	}
	collect := func() *core.RuntimeUsageObservation {
		t.Helper()
		got, err := CollectUsage(t.Context(), root, runner, id, target, probe, 5)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := collect(); got != nil || calls != 0 {
		t.Fatalf("unconsented sample = %+v, calls %d", got, calls)
	}
	settings := filepath.Join(config, "settings.json")
	observer := fmt.Sprintf(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"'/fixture/%s' __hook claude","timeout":3}]}]}}`, flavor.Binary)
	if err := os.WriteFile(settings, []byte(observer), 0600); err != nil {
		t.Fatal(err)
	}
	if got := collect(); got == nil || got.Reading == nil || got.Reading.InputTokens != 0 || got.NextState.Version != 4 || calls != 4 {
		t.Fatalf("admitted zero cursor = %+v, calls %d", got, calls)
	}
	calls = 0
	target.Locator = nil
	if got := collect(); got != nil || calls != 0 {
		t.Fatalf("missing Claude locator scanned: %+v, calls %d", got, calls)
	}
}

type claudeUsageTestRunner func(context.Context, ports.ProcessSpec) (ports.Bounded, error)

func (f claudeUsageTestRunner) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	return f(ctx, spec)
}

func TestClaudeCompactBoundary(t *testing.T) {
	root, config := home.Root{Dir: t.TempDir()}, t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	const session = "11111111-1111-4111-8111-111111111111"
	dir := filepath.Join(config, "projects", "fixture")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, session+".jsonl")
	const marker = `{"type":"system","subtype":"compact_boundary"}` + "\n"
	const side = `{"type":"system","subtype":"compact_boundary","isSidechain":true}` + "\n"
	if err := os.WriteFile(path, []byte(marker+side+marker[:len(marker)-1]), 0600); err != nil {
		t.Fatal(err)
	}
	if CompactBoundary(t.Context(), root, session, path) != 0 {
		t.Fatal("read without consent")
	}
	observer := fmt.Sprintf(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"'/fixture/%s' __hook claude","timeout":3}]}]}}`, flavor.Binary)
	if err := os.WriteFile(filepath.Join(config, "settings.json"), []byte(observer), 0600); err != nil {
		t.Fatal(err)
	}
	if got := CompactBoundary(t.Context(), root, session, path); got != uint64(len(marker)) {
		t.Fatalf("main boundary end %d", got)
	}
	if CompactBoundary(t.Context(), root, "other", path) != 0 {
		t.Fatal("accepted a different session")
	}
}
