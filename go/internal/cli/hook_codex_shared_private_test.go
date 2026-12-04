//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestPrivateSharedCodexHookKeepsAdmittedForeground(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	server := tmuxtest.Start(t)
	world, bin := t.TempDir(), t.TempDir()
	launcher, fake := filepath.Join(bin, flavor.Binary), filepath.Join(bin, "codex")
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	buildPrivateFixture(t, ctx, fake, "../../test/fixtures/fakeprovider")
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmux, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	providerHome := filepath.Join(world, "codex-home")
	if err := os.Mkdir(providerHome, 0700); err != nil {
		t.Fatal(err)
	}
	installPrivateCodexStop(t, providerHome, launcher)
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	if err := os.WriteFile(root.Config, []byte(`{"experimental":{"channel":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "shared-hook", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-ic", `
PATH="$1"; export PATH
[ "$(command -v codex)" = "$3" ] || exit 91
/bin/stty -echo || exit
"$2" run --save --channel Worker "$3"
printf '%s\n' "$?" > "$4/run-exit.tmp"
/bin/mv "$4/run-exit.tmp" "$4/run-exit"
IFS= read -r keep
`, "fixture", bin, launcher, fake, world},
			Env: clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), flavor.EnvHome+"="+root.Dir, "HOME="+world, "CODEX_HOME="+providerHome,
				"TMT_GO_CODEX_FIXTURE="+world, "TMT_GO_CODEX_SHARED_HOOK_FIXTURE=1", "TMT_EXECUTABLE="+launcher))}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
	})
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	readBinding := func() (*core.Binding, error) {
		var binding *core.Binding
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			identity, err := tx.Identities().FindByCanonicalName("worker")
			if err == nil && identity != nil {
				binding, err = tx.Bindings().FindByIdentity(identity.ID)
			}
			return err
		})
		return binding, err
	}
	readOutput := func(name string) string {
		t.Helper()
		var data []byte
		waitForPrivateFake(t, ctx, func() (bool, error) {
			if message, err := os.ReadFile(filepath.Join(world, "shared-hook-error")); err == nil {
				t.Fatalf("fake app-server callback: %s", message)
			}
			var err error
			data, err = os.ReadFile(filepath.Join(world, name))
			if os.IsNotExist(err) {
				return false, nil
			}
			return err == nil, err
		})
		return string(data)
	}
	var admitted *core.Binding
	waitForPrivateFake(t, ctx, func() (bool, error) {
		binding, err := readBinding()
		if err == nil && binding != nil && binding.Session.RuntimeState == "running" &&
			binding.Session.ProviderSessionID != nil && binding.Session.Runtime != nil && binding.Session.LaunchOwner != nil {
			admitted = binding
		}
		return admitted != nil, err
	})
	run := func(stage string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(world, "shared-hook-"+stage), []byte("invoke"), 0600); err != nil {
			t.Fatal(err)
		}
		output := readOutput("shared-result-" + stage)
		waitPrivateHookCaptures(t, ctx, root)
		return output
	}
	const unavailable = flavor.Binary + ": lifecycle context unavailable; continuing without context.\n"
	for _, stage := range []struct{ name, state, transition, output string }{
		{"clear", "running", "cleared", ""},
		{"fork", "running", "cleared", unavailable},
		{"end", "unknown", "ended", ""},
		{"restart", "unknown", "ended", unavailable},
	} {
		want := stage.output
		if want == "" && stage.state == "running" {
			// A committed start prints native SessionStart context (GO2-22).
			want = wantWorkerStartContext(t, admitted.IdentityID, false)
		}
		if result := run(stage.name); result != want {
			t.Fatalf("%s output = %q, want %q", stage.name, result, want)
		}
		observed, err := readBinding()
		if err != nil || observed == nil || observed.ID != admitted.ID {
			t.Fatalf("%s binding = %+v, %v", stage.name, observed, err)
		}
		state := observed.Session
		if state.RuntimeState != stage.state || state.LastTransition == nil || *state.LastTransition != stage.transition ||
			state.ProviderSessionID == nil || *state.ProviderSessionID != *admitted.Session.ProviderSessionID ||
			state.Runtime == nil || *state.Runtime != *admitted.Session.Runtime || state.LaunchOwner == nil ||
			*state.LaunchOwner != *admitted.Session.LaunchOwner {
			t.Fatalf("%s binding session = %+v", stage.name, state)
		}
		if stage.name == "clear" {
			db, err := sql.Open("sqlite", root.Database)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			assertPrivateCodexActivity(t, ctx, store, db, admitted.IdentityID, run)
			assertPrivateCodexDigest(t, ctx, store, db, admitted.IdentityID, run)
		}
	}
	server.Run("send-keys", "-t", pane.PaneID, "C-c")
	if result := readOutput("run-exit"); result != "130\n" {
		t.Fatalf("foreground exit = %q", result)
	}
	settled, err := readBinding()
	if err != nil || settled == nil || settled.Session.RuntimeState != "ended" ||
		settled.Session.Runtime == nil || *settled.Session.Runtime != *admitted.Session.Runtime ||
		settled.Session.ProviderSessionID == nil || *settled.Session.ProviderSessionID != *admitted.Session.ProviderSessionID {
		t.Fatalf("reaped shared foreground = %+v, %v", settled, err)
	}
}
