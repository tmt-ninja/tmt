package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type startupUsageStore struct {
	ports.Store
	ports.RuntimeUsageStore
	target core.RuntimeUsageTarget
	reads  int
	writes int
	wrote  core.RuntimeUsageTarget
	source *string
	guard  time.Time
}

func (s *startupUsageStore) ReadRuntimeUsageTarget(_ context.Context, id core.IdentityID) (*core.RuntimeUsageTarget, error) {
	s.reads++
	if id != s.target.Binding.IdentityID {
		return nil, nil
	}
	return &s.target, nil
}

func (s *startupUsageStore) RememberRuntimeUsageSource(ctx context.Context, target core.RuntimeUsageTarget, source *string) (bool, error) {
	s.writes++
	s.wrote, s.source = target, source
	s.guard, _ = ctx.Deadline()
	return true, nil
}

func TestClaudeStartupRemembersConsentedExactSource(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	root := home.Root{Dir: t.TempDir()}
	settings := filepath.Join(config, "settings.json")
	owned := fmt.Sprintf("{\"hooks\":{\"Stop\":[{\"hooks\":[{\"type\":\"command\",\"command\":\"'/fixture/%s' __hook claude\",\"timeout\":3}]}]}}", flavor.Binary)
	if err := os.WriteFile(settings, []byte(owned), 0600); err != nil {
		t.Fatal(err)
	}
	owner := core.ProcessIncarnation{PID: 11, StartIdentity: "owner"}
	runtime := core.ProcessIncarnation{PID: 12, StartIdentity: "runtime"}
	session := "fixture-session"
	binding := core.Binding{ID: "binding", IdentityID: "identity", PaneID: "%1", PanePID: 10,
		Server:  core.ServerEvidence{Host: "tmux", ID: "server", Socket: "fixture", PID: 9, StartTime: "server"},
		Session: core.BindingSessionState{RuntimeState: "running", Runtime: &runtime, LaunchOwner: &owner}}
	capture := claude.StartupCapture{Identity: core.Identity{ID: binding.IdentityID}, Binding: binding, Owner: owner}
	admitted := binding
	admitted.Session.ProviderSessionID = &session
	target := core.RuntimeUsageTarget{Binding: admitted, Driver: core.DriverClaude, Mode: "default", Session: session, Fence: "captured"}
	payload := func(path string) []byte {
		return []byte(fmt.Sprintf("{\"hook_event_name\":\"SessionStart\",\"session_id\":%q,\"source\":\"startup\",\"transcript_path\":%q}", session, path))
	}
	path := filepath.Join(config, "projects", "fixture", "not-created.jsonl")
	ctx, cancel := context.WithDeadline(t.Context(), hookWorkDeadline(time.Now(), false))
	defer cancel()
	store := startupUsageStore{target: target}
	rememberClaudeStartupSource(ctx, root, &store, payload(path), capture)
	deadline, _ := ctx.Deadline()
	if store.reads != 1 || store.writes != 1 || store.source == nil ||
		*store.source != filepath.Join("fixture", "not-created.jsonl") || !reflect.DeepEqual(store.wrote, target) ||
		!store.guard.Equal(deadline.Add(-hookCommitReserve)) {
		t.Fatalf("expected exact target and lexical source before the commit reserve: %+v", store)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("locator lookup created a transcript")
	}
	store = startupUsageStore{target: target}
	rememberClaudeStartupSource(ctx, root, &store, payload(filepath.Join(config, "unrelated.jsonl")), capture)
	if store.writes != 1 || store.source != nil {
		t.Fatal("outside path did not use native no-locator semantics")
	}
	store = startupUsageStore{target: target}
	alias := strings.Replace(string(payload(path)), "transcript_path", "TRANSCRIPT_PATH", 1)
	rememberClaudeStartupSource(ctx, root, &store, []byte(alias), capture)
	if store.writes != 1 || store.source != nil {
		t.Fatal("non-native key supplied a locator")
	}

	cases := []struct {
		name   string
		change func(*claude.StartupCapture, *core.RuntimeUsageTarget)
		reads  int
	}{
		{"staged despite subsequently running", func(c *claude.StartupCapture, _ *core.RuntimeUsageTarget) { c.Binding.Session.RuntimeState = "unknown" }, 0},
		{"drifted exact runtime", func(_ *claude.StartupCapture, x *core.RuntimeUsageTarget) {
			x.Binding.Session.Runtime = &core.ProcessIncarnation{PID: 12, StartIdentity: "reused"}
		}, 1},
		{"drifted server incarnation", func(_ *claude.StartupCapture, x *core.RuntimeUsageTarget) { x.Binding.Server.StartTime = "replaced" }, 1},
		{"drifted remembered session", func(_ *claude.StartupCapture, x *core.RuntimeUsageTarget) { x.Session = "new-session" }, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			frozen, current := capture, target
			tc.change(&frozen, &current)
			store := startupUsageStore{target: current}
			rememberClaudeStartupSource(ctx, root, &store, payload(path), frozen)
			if store.writes != 0 || store.reads != tc.reads {
				t.Fatalf("unexpected storage access: reads=%d writes=%d", store.reads, store.writes)
			}
		})
	}

	short, release := context.WithTimeout(t.Context(), hookCommitReserve/2)
	defer release()
	short, budget := withHookBudget(short)
	store = startupUsageStore{target: target}
	rememberClaudeStartupSource(short, root, &store, payload(path), capture)
	if store.reads != 0 || store.writes != 0 || budget.refused {
		t.Fatal("locator consumed the hook output budget")
	}

	record := fmt.Sprintf("{\"version\":1,\"hooks\":[{\"driver\":\"claude\",\"settings\":%q,\"launcher\":\"/fixture/%s\",\"usage\":false}]}", settings, flavor.Binary)
	if err := os.WriteFile(filepath.Join(root.Dir, "setup-record.json"), []byte(record), 0600); err != nil {
		t.Fatal(err)
	}
	store = startupUsageStore{target: target}
	rememberClaudeStartupSource(ctx, root, &store, payload(path), capture)
	if store.reads != 1 || store.writes != 0 {
		t.Fatal("setup opt-out did not suppress source admission")
	}
}
