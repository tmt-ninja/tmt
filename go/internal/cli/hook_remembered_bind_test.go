package cli

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestRememberedProviderSessionStartRebindsMatchesNative pins native
// provider_hook_command.rs bind_remembered for Claude, Codex and Pi
// (CLI-29b2): a provider started by hand in an unmarked tmux pane with no
// binding sends SessionStart for the session a saved identity remembers.
// The hook binds that identity to the pane instead of printing the unbound
// hint, and the callback continues as Bound. The outcome compares the hint,
// the stored binding and the pane marker's name on both runtimes.
func TestRememberedProviderSessionStartRebindsMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	world := t.TempDir()
	goBinary := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, goBinary, "../../cmd/tmt-go")
	const session = "22222222-2222-4222-8222-222222222222"
	providers := map[string]string{
		"claude": `{"hook_event_name":"SessionStart","source":"startup","session_id":"` + session + `"}`,
		"codex":  `{"hook_event_name":"SessionStart","source":"startup","session_id":"` + session + `"}`,
		"pi":     `{"event":"session_start","session_id":"` + session + `","reason":"startup"}`,
	}
	bin := filepath.Join(world, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	for provider := range providers {
		buildPrivateFixture(t, ctx, filepath.Join(bin, provider), "../../test/fixtures/fakehookcaller")
	}
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmuxPath, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", goBinary, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	worker := core.Identity{ID: "44444444-4444-4444-8444-444444444444", Name: "Worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}
	results := map[string]map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = map[string]string{}
		for provider, payload := range providers {
			private := filepath.Join(world, rt.name+"-remembered-"+provider)
			dir := filepath.Join(private, "caller")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			root := storagetest.Seed(t, filepath.Join(private, "state"))
			server := tmuxtest.Start(t)
			env := append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(private, "home"),
				"XDG_CONFIG_HOME="+filepath.Join(private, "config"), rt.rootKey+"="+root.Dir, "PATH="+bin+":"+clitest.ToolPath)
			options := append([]string{"new-window", "-d", "-t", "=t:"}, clitest.PaneEnvironment(t, env)...)
			nameOwner(t, ctx, server, options, rt.executable, filepath.Join(private, "owner-named"))
			// The saved identity remembers this provider session, unbound.
			store, err := storage.Open(ctx, root)
			if err != nil {
				t.Fatal(err)
			}
			err = store.Write(ctx, func(tx ports.StoreTx) error { return tx.Identities().Insert(worker, hookNowMs()) })
			_ = store.Close()
			if err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", root.Database)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(ctx, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
				VALUES (?,?,?,'default',?)`, worker.ID, provider, provider, session); err != nil {
				t.Fatal(err)
			}
			exports := "export " + core.CommandWord("TMT_HOOK_CALLER_DIR="+dir) + "; export " + core.CommandWord("TMT_EXECUTABLE="+rt.executable) + "; export TMT_HOOK_DEBUG=1; "
			created := append(append([]string{}, options...), "-P", "-F", "#{pane_id}")
			pane := strings.TrimSpace(server.Run(append(created, "/bin/sh -c "+core.CommandWord(exports+core.CommandWord(filepath.Join(bin, provider))+"; IFS= read -r ignored"))...))
			wait := func(name string) {
				t.Helper()
				for {
					if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
						return
					}
					select {
					case <-ctx.Done():
						t.Fatalf("%s %s caller %s: %v", rt.name, provider, name, ctx.Err())
					case <-time.After(25 * time.Millisecond):
					}
				}
			}
			wait("ready")
			publishFixtureFile(t, filepath.Join(dir, "event-1"), []byte(payload))
			wait("event-1.done")
			stdout, _ := os.ReadFile(filepath.Join(dir, "event-1.out"))
			stderr, _ := os.ReadFile(filepath.Join(dir, "event-1.err"))
			var row string
			var name, state, observed string
			switch err := db.QueryRowContext(ctx, `SELECT i.name, b.runtime_state, coalesce(b.observed_provider_session_id,'')
				FROM bindings b JOIN identities i ON i.id=b.identity_id WHERE b.identity_id=? AND b.pane_id=?`, worker.ID, pane).
				Scan(&name, &state, &observed); {
			case err == sql.ErrNoRows:
				row = "none"
			case err != nil:
				t.Fatal(err)
			default:
				row = name + "/" + state + "/" + strings.ReplaceAll(observed, session, "<session>")
			}
			_ = db.Close()
			marker := "none"
			if raw := server.Run("display-message", "-p", "-t", pane, "#{"+tmux.AgentOption+"}"); strings.Contains(raw, `"name":"Worker"`) {
				marker = "Worker"
			}
			if err := os.WriteFile(filepath.Join(dir, "stop"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			results[rt.name][provider] = fmt.Sprintf("hint=%t binding=%s marker=%s", strings.Contains(string(stdout), "this pane has no identity"), row, marker)
			t.Logf("%s %s: %s stdout=%q stderr=%q", rt.name, provider, results[rt.name][provider], stdout, stderr)
		}
	}
	for provider := range providers {
		if got := results["go"][provider]; !strings.HasPrefix(got, "hint=false binding=Worker/") || !strings.HasSuffix(got, "marker=Worker") {
			t.Fatalf("Go remembered %s start = %s; want a Worker binding without the hint", provider, got)
		}
	}
	if native, ok := results["native"]; ok {
		for provider := range providers {
			if native[provider] != results["go"][provider] {
				t.Fatalf("%s remembered start\nGo:     %s\nnative: %s", provider, results["go"][provider], native[provider])
			}
		}
	}
}
