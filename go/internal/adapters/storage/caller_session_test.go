package storage

import (
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native storage/context.rs caller_session_binding, caller_session_host_bindings
// and observes_provider_session: read-only, suppression-only selections.
func TestCallerSessionReadsSelectOnlyAgreeingStoredRows(t *testing.T) {
	store := runtimeUsageFixture(t)
	root := home.Root{Dir: filepath.Dir(store.path), Database: store.path}
	ctx := t.Context()
	observed, err := ObservesProviderSession(ctx, root, core.DriverClaude, "fixture-session")
	if err != nil || !observed {
		t.Fatalf("agreeing running session = %v, %v", observed, err)
	}
	for _, other := range []struct {
		harness core.DriverName
		session string
	}{{core.DriverCodex, "fixture-session"}, {core.DriverClaude, "other-session"}} {
		if observed, err := ObservesProviderSession(ctx, root, other.harness, other.session); err != nil || observed {
			t.Fatalf("%s %s observed = %v, %v", other.harness, other.session, observed, err)
		}
	}
	editResumeFixture(t, store, "UPDATE bindings SET observed_provider_session_id='drifted'")
	if observed, err := ObservesProviderSession(ctx, root, core.DriverClaude, "fixture-session"); err != nil || observed {
		t.Fatalf("drifted observation observed = %v, %v", observed, err)
	}

	socket := "/tmp/go-fixture.sock"
	wrong := "/tmp/other.sock"
	binding, err := CallerSessionBinding(ctx, root, []CallerLocator{{Host: "tmux", Pane: "%1", Socket: &socket}})
	if err != nil || binding == nil || binding.ID != bindingID1 {
		t.Fatalf("caller binding = %+v, %v", binding, err)
	}
	for _, locators := range [][]CallerLocator{
		nil,
		{{Host: "tmux", Pane: "%1", Socket: &wrong}},
		{{Host: "tmux", Pane: "%2", Socket: &socket}},
		{{Host: "herdr", Pane: "%1"}},
	} {
		if binding, err := CallerSessionBinding(ctx, root, locators); err != nil || binding != nil {
			t.Fatalf("locators %+v selected %+v, %v", locators, binding, err)
		}
	}
	if binding, err := CallerSessionBinding(ctx, root, []CallerLocator{{Host: "tmux", Pane: "%1"}}); err != nil || binding == nil {
		t.Fatalf("socketless tmux locator = %+v, %v", binding, err)
	}
	ids, err := CallerSessionHostBindings(ctx, root, "tmux")
	if err != nil || len(ids) != 1 || ids[0] != bindingID1 {
		t.Fatalf("tmux host bindings = %v, %v", ids, err)
	}
	if ids, err := CallerSessionHostBindings(ctx, root, "herdr"); err != nil || len(ids) != 0 {
		t.Fatalf("herdr host bindings = %v, %v", ids, err)
	}
	editResumeFixture(t, store, "UPDATE identities SET retired_at_ms=1 WHERE id=?", bindingOwnerID)
	if binding, err := CallerSessionBinding(ctx, root, []CallerLocator{{Host: "tmux", Pane: "%1"}}); err != nil || binding != nil {
		t.Fatalf("retired identity selected %+v, %v", binding, err)
	}

	missing := home.Root{Dir: t.TempDir()}
	missing.Database = filepath.Join(missing.Dir, filepath.Base(store.path))
	if _, err := ObservesProviderSession(ctx, missing, core.DriverClaude, "fixture-session"); err == nil {
		t.Fatal("a missing store proved no session but returned no error")
	}
}
