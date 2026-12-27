//go:build darwin || linux

package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// Rex and Herdr cannot put a program in the place of a shell, so a launcher that
// the store has outgrown costs its member the pane. The restart says it first.
func TestRestartSaysThatAPlaceMayBeLost(t *testing.T) {
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	self := ownNoticeProcess(t.Context())
	if self == nil {
		t.Fatal("own process")
	}
	view := restartView{identity: core.Identity{Name: "worker"}, binding: &core.Binding{PaneID: "w1:p1", PanePID: self.PID,
		Server: core.ServerEvidence{Host: "herdr"}, Session: core.BindingSessionState{Runtime: self, LaunchOwner: self}}}
	changed := func(when string) {
		t.Helper()
		db := (&restartWorld{t: t, root: root}).database()
		if _, err := db.ExecContext(t.Context(), "UPDATE _migrations SET applied_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now', ?)", when); err != nil {
			t.Fatal(err)
		}
	}
	app := application{store: store}
	changed("+1 hour")
	if said := app.placeAtRisk(t.Context(), view, core.MemberOperation{}); !strings.Contains(said, "may come back in a new herdr pane; w1:p1 then stays") {
		t.Errorf("an older launcher: %q", said)
	}
	view.binding.Server.Host = "pty"
	if said := app.placeAtRisk(t.Context(), view, core.MemberOperation{}); !strings.Contains(said, "Show it there again with: "+flavor.Binary+" attach -- worker") || strings.Contains(said, "new pty pane") {
		t.Errorf("a terminal that shows it may leave it: %q", said)
	}
	if said := app.placeAtRisk(t.Context(), view, core.MemberOperation{Host: core.HeadlessHost, FromHost: "pty"}); said != "" {
		t.Errorf("a move leaves its place on purpose: %q", said)
	}
	view.headless = true
	if said := app.placeAtRisk(t.Context(), view, core.MemberOperation{}); said != "" {
		t.Errorf("no terminal shows a headless member: %q", said)
	}
	view.headless = false
	view.binding.Server.Host = "herdr"
	changed("-30 days")
	if said := app.placeAtRisk(t.Context(), view, core.MemberOperation{}); said != "" {
		t.Errorf("a launcher that reads the store takes the restart over: %q", said)
	}
}
