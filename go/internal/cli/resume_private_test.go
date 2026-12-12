//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestResumeForegroundUsesSavedCodexSession(t *testing.T) {
	t.Run("direct", func(t *testing.T) { testResumeForeground(t, false, false, "") })
	t.Run("saved exec wrapper", func(t *testing.T) { testResumeForeground(t, true, false, "") })
}

// A resumed Codex whose saved wrapper stays a shell and never becomes a
// process named codex. Native decides what the launcher records for that
// owned child (run.rs:868-900 takes child_evidence from the owned child's
// own observation; :326 'A resumed wrapper is associated through the
// admitted session, never its name'): both arms report the row and stderr
// once the launch is admitted or its ownership warning is printed.
func TestResumedCodexWrapperThatStaysAShellMatchesNative(t *testing.T) {
	results := map[string]string{}
	t.Run("go", func(t *testing.T) { results["go"] = testResumeForeground(t, true, true, "") })
	t.Logf("go: %s", results["go"])
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		t.Run("native", func(t *testing.T) { results["native"] = testResumeForeground(t, true, true, native) })
		t.Logf("native: %s", results["native"])
		if results["native"] != results["go"] {
			t.Errorf("resumed owned shell\nGo:     %s\nnative: %s", results["go"], results["native"])
		}
	}
}

// testResumeForeground resumes the saved Codex session. With ownedShell the
// saved wrapper stays a shell; the row and stderr it leaves are returned,
// from the Go build or from native when that executable is named.
func testResumeForeground(t *testing.T, replay, refuseNonProvider bool, native string) string {
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	t.Setenv(home.EnvHome, root.Dir)
	binary := filepath.Join(world, flavor.Binary)
	fakeBin := filepath.Join(world, "bin")
	if err := os.Mkdir(fakeBin, 0700); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(fakeBin, "codex")
	for _, provider := range []string{"claude", "gemini"} {
		if err := os.WriteFile(filepath.Join(fakeBin, provider), []byte("#!/bin/sh\nexit 97\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	buildPrivateFixture(t, ctx, fake, "../../test/fixtures/fakeprovider")
	if native != "" {
		binary = native
	} else {
		buildPrivateFixture(t, ctx, binary, "../../cmd/tmt")
	}
	tmuxExecutable, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmuxExecutable, filepath.Join(fakeBin, "tmux")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", world)
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const identity core.IdentityID = "da3c6d1e-f088-4e0e-a839-7b126d4eb840"
	const session = "ed3e0815-19b0-468f-897d-c4217150d2df"
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{ID: identity, Name: "Worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}, 1000)
	}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO identity_session_preferences (identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,channel)
 VALUES(?,'codex','codex','embedded',?,0)`, identity, session); err != nil {
		t.Fatal(err)
	}
	wrapperRecord := filepath.Join(world, "wrapper-argv")
	if replay {
		wrapper := filepath.Join(world, "saved-wrapper")
		// The saved launcher can only execute the exact Go fixture built
		// above. It never resolves a provider through the host PATH.
		script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + core.CommandWord(wrapperRecord) + " || exit\n"
		if refuseNonProvider {
			// Stay a directly owned shell without becoming a Codex child.
			script += "IFS= read -r ignored\n"
		} else {
			script += "exec " + core.CommandWord(fake) + " \"$@\"\n"
		}
		if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		preset, err := json.Marshal(map[string]any{
			"executable": wrapper, "model": "fixture-model", "effort": nil, "env": map[string]string{},
			"binding": "d092a9fe-c775-455d-9217-135450d5061a", "owner_pid": 42,
			"owner_start": "ps-v1:Sat Jan 1 00:00:00 2000", "harness": "codex", "session": session,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO identity_metadata(identity_id,key,value) VALUES(?,'resume.launch',?)`,
			identity, string(preset)); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	statusPath := filepath.Join(world, "status")
	diagnostics := filepath.Join(world, "diagnostic")
	// Each arm names the root in its own variable only: tmt-go refuses a
	// root that TMT_HOME also names as the native installation.
	rootEnv := home.EnvHome
	if native != "" {
		rootEnv = "TMT_HOME"
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "resume-provider", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `PATH="$5:/usr/bin:/bin"
HOME="$6"
CODEX_HOME="$6/fake-codex-home"
CLAUDE_CONFIG_DIR="$6/fake-claude-home"
GEMINI_CLI_HOME="$6/fake-gemini-home"
export PATH HOME CODEX_HOME CLAUDE_CONFIG_DIR GEMINI_CLI_HOME
for provider in claude codex gemini; do
  expected="$5/$provider"
  if [ "$(command -v "$provider")" != "$expected" ] || [ ! -f "$expected" ] || [ ! -x "$expected" ] || [ -L "$expected" ]; then
    printf 'fixture executable check failed for %s\n' "$provider" > "$4"
    printf '98\n' > "$3"
    exit 98
  fi
done
/bin/stty -echo || exit
"$1" resume -- "$2" 2>"$4"
printf '%s\n' "$?" > "$3"
IFS= read -r ignored`, "fixture", binary, string(identity), statusPath, diagnostics, fakeBin, world},
			Env: clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), "HOME="+world, rootEnv+"="+root.Dir,
				"PATH="+fakeBin+":/usr/bin:/bin", "TMT_EXECUTABLE="+binary))}})
	if err != nil {
		t.Fatal(err)
	}
	if refuseNonProvider {
		// Either outcome ends the launcher's admission: the row is Running,
		// or the ownership warning was printed.
		var message []byte
		var row string
		waitForPrivateFake(t, ctx, func() (bool, error) {
			var err error
			if message, err = os.ReadFile(diagnostics); err != nil && !os.IsNotExist(err) {
				return false, err
			}
			err = store.Read(ctx, func(tx ports.StoreTx) error {
				snapshot, err := tx.Bindings().ReadResume(identity)
				if err != nil || snapshot == nil || snapshot.PriorBinding == nil {
					return err
				}
				state := snapshot.PriorBinding.Session
				last, kept := "none", "none"
				if state.LastTransition != nil {
					last = *state.LastTransition
				}
				if state.ProviderSessionID != nil {
					kept = map[bool]string{true: "resumed", false: "other"}[*state.ProviderSessionID == session]
				}
				row = state.RuntimeState + "/" + last + "/runtime=" + strconv.FormatBool(state.Runtime != nil) +
					"/session=" + kept + "/owner=" + strconv.FormatBool(state.LaunchOwner != nil)
				return nil
			})
			return strings.HasPrefix(row, "running/") || strings.Contains(string(message), "could not be recorded"), err
		})
		private := strings.NewReplacer(binary, "<tmt>", server.Socket, "<socket>", filepath.Base(binary)+":", "<tmt>:")
		outcome := "row=" + row + " stderr=" + strings.ReplaceAll(private.Replace(strings.TrimSpace(string(message))), "\n", "\\n")
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
		waitPrivateLaunchSettled(t, statusPath, root)
		return outcome
	}
	var active core.Binding
	waitForPrivateFake(t, ctx, func() (bool, error) {
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			snapshot, err := tx.Bindings().ReadResume(identity)
			if err == nil && snapshot != nil && snapshot.PriorBinding != nil && snapshot.Selected != nil && snapshot.Selected.ProviderSession == session {
				active = *snapshot.PriorBinding
			}
			return err
		})
		if active.Session.RuntimeState != "running" {
			if exit, readErr := os.ReadFile(statusPath); readErr == nil {
				message, _ := os.ReadFile(diagnostics)
				t.Fatalf("resume exited before runtime admission: %q %q", exit, message)
			}
		}
		return active.Session.RuntimeState == "running" && active.Session.Runtime != nil && active.PaneID == pane.PaneID, err
	})
	if replay {
		// Readiness, not a longer wait for an answer: the launcher admits
		// the runtime from the owned child's PID as soon as the process
		// exists (run_foreground.go :203-232, child.Start then
		// ObserveOwnedChild; :588 AdmitLaunch), which nothing orders after
		// the wrapper's first line, the one that writes this record. The
		// row above can therefore be seen before the record is there (run
		// 48052524700, macOS). A record that never appears fails below as
		// it did, with the same message; its bytes are compared as before.
		// The shell creates the record and then writes it, in as many
		// writes as its printf makes, so readiness is the record being
		// the expected text; the bound is waitForPrivateFake's. Any other
		// record is still read and reported below when the bound ends.
		want := "resume\n-m\nfixture-model\n" + session + "\n--no-daemon\n"
		if native != "" {
			want = "resume\n--add-dir\n" + filepath.Join(world, "state") + "\n-m\nfixture-model\n" + session + "\n--no-daemon\n"
		}
		for ready := time.Now().Add(5 * time.Second); time.Now().Before(ready) && ctx.Err() == nil; {
			if written, err := os.ReadFile(wrapperRecord); err == nil && string(written) == want {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		args, err := os.ReadFile(wrapperRecord)
		if err != nil || string(args) != want {
			t.Fatalf("saved wrapper argv = %q, %v; want %q", args, err, want)
		}
	}
	waitForPrivateFake(t, ctx, func() (bool, error) {
		screen, err := host.Capture(ctx, pane, ports.CaptureOpts{})
		return (codex.Driver{}).Classify(screen) == ports.DriverIdle, err
	})
	cmd := exec.CommandContext(ctx, binary, "talk", "Worker", "verify exact resume", "--timeout", "5", "--json")
	cmd.Env = append(tmuxtest.Env(), "PATH="+clitest.ToolPath, "HOME="+world,
		"XDG_CONFIG_HOME="+filepath.Join(world, "config"), home.EnvHome+"="+root.Dir)
	out, err := clitest.CombinedOutput(cmd)
	var reply struct{ Status, Response string }
	if err != nil || json.Unmarshal(out, &reply) != nil || reply.Status != "completed" || reply.Response != "ack: verify exact resume" {
		screen, _ := host.Capture(ctx, pane, ports.CaptureOpts{})
		t.Fatalf("talk after resumed run: %v %q, private pane %q", err, out, screen.Text)
	}
	waitForPrivateFake(t, ctx, func() (bool, error) {
		exit, err := os.ReadFile(statusPath)
		if os.IsNotExist(err) {
			return false, nil
		}
		return string(exit) == "0\n", err
	})
	var ended *core.ResumeSnapshot
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		ended, err = tx.Bindings().ReadResume(identity)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if ended == nil || ended.PriorBinding == nil || ended.Selected == nil || ended.Selected.ProviderSession != session ||
		ended.PriorBinding.ID != active.ID || ended.PriorBinding.Session.RuntimeState != "ended" {
		t.Fatalf("resume did not preserve session and settle recorded foreground: %+v", ended)
	}
	return ""
}

// Native run_bound calls bind_existing_identity after the resume preflights.
// A refused destination therefore leaves the prior touch or detach committed.
func TestExactResumeReconcilesPriorBindingMatchesNative(t *testing.T) {
	checkPriorBindingCases(t, "retry")
}

func TestNamedRunReconcilesPriorBindingMatchesNative(t *testing.T) {
	checkPriorBindingCases(t, "run")
}

func TestNamedRunReconcilesTemporaryNameMatchesNative(t *testing.T) {
	checkPriorBindingCases(t, "run temporary")
}

func TestOrdinaryAddReconcilesPriorBindingMatchesNative(t *testing.T) {
	checkPriorBindingCases(t, "add")
}

func TestOrdinaryAddReconcilesTemporaryNameMatchesNative(t *testing.T) {
	checkPriorBindingCases(t, "add temporary")
}

func TestNameFallbackReconcilesPriorBindingMatchesNative(t *testing.T) {
	checkPriorBindingCases(t, "name")
}

func TestNameFallbackReconcilesTemporaryNameMatchesNative(t *testing.T) {
	checkPriorBindingCases(t, "name temporary")
}

func TestMarkedReconcilesPriorBindingMatchesNative(t *testing.T) {
	checkPriorBindingCases(t, "marked")
}

func TestMarkedReconcilesTemporaryNameMatchesNative(t *testing.T) {
	checkPriorBindingCases(t, "marked temporary")
}

type temporaryNameWriteStore struct {
	ports.Store
	write func(func(ports.StoreTx) error) error
}

func (s temporaryNameWriteStore) Write(_ context.Context, action func(ports.StoreTx) error) error {
	return s.write(action)
}

func TestSavedReplacementRefusesConcurrentReuseOfVacantName(t *testing.T) {
	name, err := core.ValidateName("Worker")
	if err != nil {
		t.Fatal(err)
	}
	prior := core.Identity{ID: "old", Name: "Worker", CanonicalName: "worker", Lifetime: core.LifetimeTemporary}
	intervening := prior
	intervening.ID = "intervening"
	binding := core.Binding{ID: "old-binding", IdentityID: prior.ID,
		Server: core.ServerEvidence{Host: "pty", PID: 123, StartTime: "ps-v1:Sun Jan 2 00:00:00 2000"}}
	writes := 0
	store := temporaryNameWriteStore{write: func(action func(ports.StoreTx) error) error {
		writes++
		switch writes {
		case 1:
			return action(listingTestTx{
				identities: listingTestIdentities{
					identityRepoFake: identityRepoFake{byID: map[core.IdentityID]*core.Identity{prior.ID: &prior}},
					retire: func(identity core.Identity, current *core.Binding, remove bool, _ uint64) (bool, error) {
						if identity != prior || current == nil || *current != binding || remove {
							t.Fatalf("retire targeted identity=%+v binding=%+v remove=%t", identity, current, remove)
						}
						return true, nil
					},
				},
				bindings: callerBindingRepo{row: binding},
			})
		case 2:
			return action(listingTestTx{
				identities: identityRepoFake{byID: map[core.IdentityID]*core.Identity{intervening.ID: &intervening}},
				bindings:   callerBindingRepo{},
			})
		default:
			t.Fatalf("unexpected write %d", writes)
			return nil
		}
	}}
	binder := bindingCLI{store: store, now: func() uint64 { return 3000 },
		process: func(context.Context, int) (runtime.Observation, error) {
			return runtime.Observation{State: runtime.Gone}, nil
		},
	}
	_, err = binder.reconcileTemporaryNameBinding(t.Context(),
		bindingSelection{name: name, save: true, reconcileTemporaryName: true}, bindingEntry{identity: &prior, binding: &binding})
	if failure := bindingRejected(err); failure == nil || failure.Code != "RECONCILIATION_FAILED" || writes != 2 {
		t.Fatalf("intervening name owner: error=%v after %d writes, want exact vacancy refusal", err, writes)
	}
}

func checkPriorBindingCases(t *testing.T, action string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	fake := filepath.Join(bin, "codex")
	if err := os.WriteFile(fake, []byte(`#!/bin/sh
if [ "$1" = --version ]; then printf 'codex-cli 0.160.0\n'; exit 0; fi
if [ "$1" != resume ]; then
  for argument do
    if [ "$argument" = fixture-fresh ]; then
      printf 'fresh %s\n' "$argument" >> "$TMT_GO_RESUME_ARGV"
      exit
    fi
  done
  exit 98
fi
verb=$1
shift
previous=
last=
for argument do previous=$last; last=$argument; done
printf '%s %s %s\n' "$verb" "$previous" "$last" >> "$TMT_GO_RESUME_ARGV"
`), 0700); err != nil {
		t.Fatal(err)
	}

	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	for _, runtime := range []struct{ name, executable string }{{"Go", launcher}, {"Rust", native}} {
		t.Run(runtime.name, func(t *testing.T) {
			if runtime.name == "Rust" && (!flavor.NativeCompatible || native == "") {
				t.Skip("nativecompat and configured native oracle required")
			}
			scenarios := []string{"active", "lost", "marker mismatch", "unknown", "accepted"}
			if action == "run" && runtime.name == "Go" {
				scenarios = append(scenarios, "name drift", "binding drift")
			}
			if action == "add" {
				scenarios = append(scenarios, "accepted legacy")
			}
			if action == "add temporary" || action == "name temporary" || action == "marked temporary" {
				scenarios = []string{"active", "marker mismatch", "lost replacement", "unknown", "promote", "lost saved replacement", "lost saved refused"}
			}
			if action == "run temporary" {
				scenarios = []string{"active", "marker mismatch", "lost replacement", "unknown", "lost saved refused"}
			}
			if action == "name" {
				scenarios = append(scenarios, "auto collision", "auto unverified")
			}
			if action == "marked" {
				scenarios = append(scenarios, "target drift", "mark moved")
			}
			for _, scenario := range scenarios {
				t.Run(scenario, func(t *testing.T) {
					checkPriorBindingCase(t, ctx, runtime.executable, bin, action, scenario)
				})
			}
		})
	}
}

func checkPriorBindingCase(t *testing.T, ctx context.Context, executable, bin, action, scenario string) {
	t.Helper()
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.EnsureServerID(ctx, server.Socket); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	write := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	read := func(query string, args ...any) string {
		t.Helper()
		var value string
		if err := db.QueryRowContext(ctx, query, args...).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}

	const session = "ed3e0815-19b0-468f-897d-c4217150d2df"
	worker := core.Identity{ID: "11111111-1111-4111-8111-111111111111", Name: "Worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}
	temporary := strings.HasSuffix(action, " temporary")
	if temporary {
		worker.Lifetime = core.LifetimeTemporary
	}
	automatic := scenario == "auto collision" || scenario == "auto unverified"
	other := core.Identity{ID: "22222222-2222-4222-8222-222222222222", Name: "Other", CanonicalName: "other",
		Lifetime: core.LifetimeSaved, AutoNamed: automatic}
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	err = store.Write(ctx, func(tx ports.StoreTx) error {
		if err := tx.Identities().Insert(worker, 1000); err != nil {
			return err
		}
		return tx.Identities().Insert(other, 1000)
	})
	closed := store.Close()
	if err != nil || closed != nil {
		t.Fatalf("seed identities: %v, close: %v", err, closed)
	}
	write(`INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,stale_at_ms)
		VALUES(?,'codex','codex','embedded',?,2000)`, worker.ID, session)
	if temporary {
		write("INSERT INTO role_profiles(identity_id,content,updated_at) VALUES(?,'private role','2100')", worker.ID)
	}

	statusPath, argvPath := filepath.Join(world, "status"), filepath.Join(world, "argv")
	path := bin + ":" + clitest.ToolPath
	env := append(tmuxtest.GuardEnv(), "HOME="+world, flavor.EnvHome+"="+root.Dir,
		"CODEX_HOME="+filepath.Join(world, "codex-home"), "TMT_GO_RESUME_ARGV="+argvPath, "TMT_EXECUTABLE="+executable)
	var marked ports.PaneRef
	var otherMark string
	var initialTargetPID uint64
	mutate := scenario == "target drift" || scenario == "mark moved"
	if mutate {
		otherMark = strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
		marked = ports.PaneRef{Server: server.Socket, PaneID: strings.TrimSpace(server.Run(
			"new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:", "/bin/cat"))}
		probe, err := host.ProbeBinding(ctx, marked)
		if err != nil || len(probe.Panes) != 1 {
			t.Fatalf("frozen private target: %+v, %v", probe, err)
		}
		initialTargetPID = probe.Panes[0].PID
		shim, shimEnv := markedPublicationFixture(t, world, marked, otherMark, scenario)
		path = shim + ":" + path
		env = append(env, shimEnv...)
	}
	env = clitest.RequireEnvironment(t, append(env, "PATH="+path))
	guardedPath, _ := invoke.EnvValue(env, "PATH")
	destination, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "run-destination", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$4"; export PATH
[ "$(command -v codex)" = "$5" ] || exit 97
IFS= read -r gate || exit
case "$6" in
  run) "$1" run -- Worker codex fixture-fresh > "$3" 2>&1 ;;
  'run temporary')
    [ "${TMUX%%,*}" = "$7" ] && [ -n "$TMUX_PANE" ] || exit 97
    if [ "$8" = 'lost saved refused' ]; then
      "$1" run --save -- Worker codex fixture-fresh > "$3" 2> "$3.stderr"
    else
      "$1" run -- Worker codex fixture-fresh > "$3" 2> "$3.stderr"
    fi
    ;;
  add)
    [ "${TMUX%%,*}" = "$7" ] && [ -n "$TMUX_PANE" ] || exit 97
    "$1" add -- "$TMUX_PANE" Worker > "$3" 2>&1
    ;;
  'add temporary')
    [ "${TMUX%%,*}" = "$7" ] && [ -n "$TMUX_PANE" ] || exit 97
    case "$8" in
      promote|'lost saved replacement'|'lost saved refused')
          "$1" add --json --save -- "$TMUX_PANE" Worker > "$3" 2> "$3.stderr" ;;
      *)
          "$1" add --json -- "$TMUX_PANE" Worker > "$3" 2> "$3.stderr" ;;
    esac
    ;;
  name)
    [ "${TMUX%%,*}" = "$7" ] && [ -n "$TMUX_PANE" ] || exit 97
    "$1" name -- Worker > "$3" 2>&1
    ;;
  'name temporary'|'marked temporary')
    [ "${TMUX%%,*}" = "$7" ] && [ -n "$TMUX_PANE" ] || exit 97
    command=${6% temporary}
    case "$8" in
      promote|'lost saved replacement'|'lost saved refused')
          "$1" "$command" --json --save -- Worker > "$3" 2> "$3.stderr" ;;
      *)
          "$1" "$command" --json -- Worker > "$3" 2> "$3.stderr" ;;
    esac
    ;;
  marked)
    [ "${TMUX%%,*}" = "$7" ] && [ -n "$TMUX_PANE" ] || exit 97
    "$1" marked -- Worker > "$3" 2>&1
    ;;
  retry) "$1" resume --retry -- Worker > "$3" 2>&1 ;;
esac
printf '%s\n' "$?" > "$2.tmp" && /bin/mv "$2.tmp" "$2"
IFS= read -r keep
`, "fixture", executable, statusPath, statusPath + ".output", guardedPath, filepath.Join(bin, "codex"), action, server.Socket, scenario},
			Env: env}})
	if err != nil {
		t.Fatal(err)
	}
	previous := ports.PaneRef{Server: server.Socket, PaneID: strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:", "/bin/cat"))}
	seedBinding := func(ref ports.PaneRef, id core.BindingID, identity core.Identity, publish, unknown bool) {
		t.Helper()
		probe, err := host.ProbeBinding(ctx, ref)
		if err != nil || len(probe.Panes) != 1 || probe.Panes[0].Incarnation == nil {
			t.Fatalf("private binding probe: %+v: %v", probe, err)
		}
		pane := probe.Panes[0]
		binding := core.Binding{ID: id, IdentityID: identity.ID, Server: probe.Server, PaneID: pane.ID, PanePID: pane.PID, PaneIncarnation: pane.Incarnation}
		if publish {
			if ok, err := host.PublishBinding(ctx, binding, identity); err != nil || !ok {
				t.Fatalf("publish private marker = %t, %v", ok, err)
			}
		}
		if unknown {
			binding.Server.ID = "33333333-3333-4333-8333-333333333333"
		}
		write(`INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,
			pane_pid,pane_incarnation,bound_at,last_verified_at) VALUES (?,?,'tmux',?,?,?,?,?,?,?,'2100','2100')`,
			binding.ID, identity.ID, binding.PaneID, binding.Server.ID, binding.Server.Socket, binding.Server.PID,
			binding.Server.StartTime, binding.PanePID, *binding.PaneIncarnation)
	}
	const old = core.BindingID("44444444-4444-4444-8444-444444444444")
	drift := scenario == "name drift" || scenario == "binding drift"
	seedBinding(previous, old, worker, scenario == "active" || scenario == "auto collision" || drift, scenario == "unknown")
	if drift {
		store, err := storage.Open(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		name, err := core.ValidateName("Worker")
		if err != nil {
			t.Fatal(err)
		}
		selection := bindingSelection{name: name, reconcileSavedName: true}
		var prior bindingEntry
		if err := store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			prior, err = readBindingSelection(tx, selection)
			return err
		}); err != nil || prior.identity == nil || prior.binding == nil {
			t.Fatalf("prior saved binding: %+v, %v", prior, err)
		}
		if scenario == "name drift" {
			write("UPDATE identities SET name='Renamed',canonical_name='renamed' WHERE id=?", worker.ID)
		} else {
			write("UPDATE bindings SET pane_incarnation='replacement-pane' WHERE id=?", old)
		}
		binder := newBindingCLI(store, nil)
		if _, err := binder.reconcileSavedNameBinding(ctx, root, selection, prior); err == nil {
			t.Fatal("changed name or binding accepted a stale host proof")
		}
		if read("SELECT last_verified_at FROM bindings WHERE id=?", old) != "2100" ||
			read("SELECT count(*) FROM binding_reservations") != "0" {
			t.Fatal("refused proof changed the prior binding or reserved the destination")
		}
		return
	}
	accepted := scenario == "accepted" || scenario == "accepted legacy" || scenario == "mark moved" ||
		scenario == "lost replacement" || scenario == "lost saved replacement"
	priorGone := accepted || scenario == "lost" || scenario == "lost saved refused" || scenario == "target drift"
	if priorGone {
		server.Run("kill-pane", "-t", previous.PaneID)
	}
	if !accepted && !mutate {
		seedBinding(destination, "55555555-5555-4555-8555-555555555555", other, scenario != "auto unverified", false)
	} else if scenario == "accepted legacy" {
		const legacy = `{"version":1,"globalIdentity":{"name":"Legacy","canonicalName":"legacy"},"breadcrumb":"keep"}`
		server.Run("set-option", "-p", "-t", destination.PaneID, tmux.AgentOption, legacy)
	}
	target := destination
	if mutate {
		target = marked
	}
	if action == "marked" || action == "marked temporary" {
		server.Run("select-pane", "-t", target.PaneID, "-m")
	}
	server.Run("send-keys", "-t", destination.PaneID, "Enter")
	var status string
	waitForPrivateFake(t, ctx, func() (bool, error) {
		data, err := os.ReadFile(statusPath)
		if os.IsNotExist(err) {
			return false, nil
		}
		status = strings.TrimSpace(string(data))
		return err == nil, err
	})
	argv, argvErr := os.ReadFile(argvPath)
	if temporary {
		defer func() {
			if t.Failed() {
				stderr, err := os.ReadFile(statusPath + ".output.stderr")
				t.Logf("%s stderr=%q (%v)", action, stderr, err)
			}
		}()
		result, err := os.ReadFile(statusPath + ".output")
		didRun := action == "run temporary" && scenario == "lost replacement"
		argvOK := os.IsNotExist(argvErr)
		if didRun {
			argvOK = argvErr == nil && string(argv) == "fresh fixture-fresh\n"
		}
		if err != nil || !argvOK {
			t.Fatalf("%s result=%q (%v), provider argv=%q (%v)", action, result, err, argv, argvErr)
		}
		probe, err := host.ProbeBinding(ctx, destination)
		if err != nil || len(probe.Panes) != 1 || probe.Panes[0].Marker == nil {
			t.Fatalf("%s destination: %+v, %v, output=%s", action, probe, err, result)
		}
		if !priorGone {
			prior, err := host.ProbeBinding(ctx, previous)
			if err != nil || len(prior.Panes) != 1 {
				t.Fatalf("%s prior pane: %+v, %v", action, prior, err)
			}
			marker := prior.Panes[0].Marker
			if scenario == "active" && (marker == nil || marker.BindingID != old || marker.IdentityID != worker.ID) ||
				scenario != "active" && marker != nil {
				t.Fatalf("%s changed the prior marker: %+v", action, marker)
			}
		}
		human := action == "run temporary"
		if human {
			result, err = os.ReadFile(statusPath + ".output.stderr")
			if err != nil {
				t.Fatal(err)
			}
		}
		checkTemporaryNameRows(t, read, worker.ID, other.ID, old, session, scenario, status, result, *probe.Panes[0].Marker, human)
		return
	}
	if mutate {
		if _, err := os.Stat(filepath.Join(world, "changed")); err != nil {
			output, _ := os.ReadFile(statusPath + ".output")
			t.Fatalf("publication fixture did not reach its fence: %v, output=%q", err, output)
		}
		if read("SELECT count(*) FROM bindings WHERE pane_id=?", destination.PaneID) != "0" {
			t.Fatal("changed target selected the command caller")
		}
	}
	if scenario == "mark moved" {
		got := strings.TrimSpace(server.Run("list-panes", "-a", "-f", "#{pane_marked}", "-F", "#{pane_id}"))
		if got != otherMark {
			t.Fatalf("publication fixture moved mark to %q, want %q", got, otherMark)
		}
	}
	if accepted {
		want := "resume " + session + " --no-daemon\n"
		if action == "run" {
			want = "fresh fixture-fresh\n"
		}
		once := argvErr == nil && string(argv) == want
		if action == "add" || action == "name" || action == "marked" {
			once = os.IsNotExist(argvErr)
		}
		probe, err := host.ProbeBinding(ctx, target)
		binding := read("SELECT COALESCE((SELECT id FROM bindings WHERE identity_id=?),'')", worker.ID)
		if status != "0" || !once || err != nil || len(probe.Panes) != 1 || probe.Panes[0].Marker == nil ||
			probe.Panes[0].Marker.BindingID != core.BindingID(binding) || probe.Panes[0].Marker.IdentityID != worker.ID ||
			binding == string(old) || read("SELECT pane_id FROM bindings WHERE id=?", binding) != target.PaneID {
			output, _ := os.ReadFile(statusPath + ".output")
			t.Fatalf("%s rebind: status=%q, argv=%q (%v), probe=%+v (%v), output=%q", action, status, argv, argvErr, probe, err, output)
		}
	} else if scenario == "target drift" {
		probe, err := host.ProbeBinding(ctx, target)
		if status == "0" || !os.IsNotExist(argvErr) || err != nil || len(probe.Panes) != 1 ||
			probe.Panes[0].PID == initialTargetPID || probe.Panes[0].Marker != nil ||
			read("SELECT count(*) FROM bindings WHERE identity_id=?", worker.ID) != "0" {
			output, _ := os.ReadFile(statusPath + ".output")
			t.Fatalf("changed frozen target: status=%q, probe=%+v (%v), output=%q", status, probe, err, output)
		}
	} else {
		if status == "0" || !os.IsNotExist(argvErr) {
			t.Fatalf("refused destination launched provider: status=%q, argv=%q (%v)", status, argv, argvErr)
		}
		want := map[string]string{
			"active": "touched", "lost": "detached", "marker mismatch": "detached", "unknown": "unchanged",
			"auto collision": "unchanged", "auto unverified": "unchanged",
		}[scenario]
		got := read(`SELECT COALESCE((SELECT CASE WHEN last_verified_at='2100' THEN 'unchanged' ELSE 'touched' END
			FROM bindings WHERE id=?),'detached')`, old)
		if got != want || read("SELECT count(*) FROM bindings WHERE identity_id=?", other.ID) != "1" {
			output, _ := os.ReadFile(statusPath + ".output")
			t.Fatalf("old binding = %q, want %q, status=%q, output=%q", got, want, status, output)
		}
	}
	if automatic && read(`SELECT i.name || ':' || b.last_verified_at FROM bindings b
		JOIN identities i ON b.identity_id=i.id WHERE i.id=?`, other.ID) != "Other:2100" {
		t.Fatal("automatic-name refusal changed the source row")
	}
	if read("SELECT provider_session_id FROM identity_session_preferences WHERE identity_id=?", worker.ID) != session ||
		read("SELECT count(*) FROM binding_reservations") != "0" {
		t.Fatal("binding changed the remembered session or leaked a reservation")
	}
}

func checkTemporaryNameRows(t *testing.T, read func(string, ...any) string, oldID, occupant core.IdentityID,
	oldBinding core.BindingID, session, scenario, status string, raw []byte, marker core.BindingMarker, human bool,
) {
	t.Helper()
	if read("SELECT count(*) FROM binding_reservations") != "0" ||
		read("SELECT content FROM role_profiles WHERE identity_id=?", oldID) != "private role" {
		t.Fatal("temporary name leaked a reservation or removed the original role")
	}
	oldLifetime := read("SELECT lifetime FROM identities WHERE id=?", oldID)
	active := core.IdentityID(read("SELECT id FROM identities WHERE canonical_name='worker' AND retired_at_ms IS NULL"))
	preference := read("SELECT COALESCE((SELECT provider_session_id FROM identity_session_preferences WHERE identity_id=?),'')", oldID)
	binding := read(`SELECT COALESCE((SELECT CASE WHEN last_verified_at='2100' THEN 'unchanged' ELSE 'touched' END
		FROM bindings WHERE id=?),'detached')`, oldBinding)
	if scenario == "lost replacement" || scenario == "lost saved replacement" || scenario == "lost saved refused" {
		lifetime := "saved"
		if scenario == "lost replacement" {
			lifetime = "temporary"
		}
		if active == oldID || !core.ValidUUID(string(active)) || oldLifetime != "temporary" ||
			read("SELECT count(*) FROM identities WHERE id=? AND retired_at_ms IS NOT NULL", oldID) != "1" ||
			read("SELECT lifetime FROM identities WHERE id=?", active) != lifetime ||
			binding != "detached" || preference != "" {
			t.Fatalf("replacement rows: status=%s output=%s active=%s mark=%+v old=%s old binding=%s old session=%q",
				status, raw, active, marker, oldLifetime, binding, preference)
		}
		if scenario == "lost saved refused" {
			checkTemporaryNameOutcome(t, status, raw, human, "5", "PANE_ALREADY_BOUND", "")
			if marker.IdentityID != occupant ||
				read("SELECT id FROM bindings WHERE identity_id=?", occupant) != string(marker.BindingID) ||
				read("SELECT count(*) FROM bindings WHERE identity_id=?", active) != "0" {
				t.Fatalf("saved replacement after refusal: status=%s output=%s active=%s mark=%+v", status, raw, active, marker)
			}
		} else {
			checkTemporaryNameOutcome(t, status, raw, human, "0", "", active)
			if marker.IdentityID != active || read("SELECT id FROM bindings WHERE identity_id=?", active) != string(marker.BindingID) {
				t.Fatalf("replacement bind: status=%s output=%s active=%s mark=%+v", status, raw, active, marker)
			}
		}
		return
	}
	wantStatus, wantCode, wantBinding, wantLifetime := "5", "PANE_ALREADY_BOUND", "detached", "temporary"
	switch scenario {
	case "active":
		wantBinding = "touched"
	case "unknown":
		wantStatus, wantCode, wantBinding = "1", "RECONCILIATION_FAILED", "unchanged"
	case "promote":
		wantLifetime = "saved"
	}
	checkTemporaryNameOutcome(t, status, raw, human, wantStatus, wantCode, "")
	if active != oldID || oldLifetime != wantLifetime ||
		binding != wantBinding || preference != session || marker.IdentityID != occupant ||
		read("SELECT id FROM bindings WHERE identity_id=?", occupant) != string(marker.BindingID) {
		t.Fatalf("temporary %s: status=%s output=%s active=%s lifetime=%s old binding=%s session=%q mark=%+v",
			scenario, status, raw, active, oldLifetime, binding, preference, marker)
	}
}

func checkTemporaryNameOutcome(t *testing.T, status string, raw []byte, human bool, wantStatus, wantCode string, wantID core.IdentityID) {
	t.Helper()
	if status != wantStatus {
		t.Fatalf("temporary name: status=%s output=%q, want status %s", status, raw, wantStatus)
	}
	if human {
		lines := map[string]string{
			"PANE_ALREADY_BOUND":    "error: Pane is already bound to another name\n",
			"RECONCILIATION_FAILED": "error: Could not verify the identity binding. No successful binding change is claimed\n",
		}
		if wantCode != "" && string(raw) != lines[wantCode] {
			t.Fatalf("temporary run stderr=%q, want %q", raw, lines[wantCode])
		}
		return
	}
	var report struct {
		ID    core.IdentityID `json:"id"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &report); err != nil || report.Error.Code != wantCode || wantID != "" && report.ID != wantID {
		t.Fatalf("temporary name output=%q (%v), want code=%q id=%q", raw, err, wantCode, wantID)
	}
}

// Intercept the shared tmux conditional publication, after reservation has
// already committed. The same fixture mutates the exact frozen private pane
// on both Go and Rust. It refuses every other socket, including any default.
func markedPublicationFixture(t *testing.T, world string, target ports.PaneRef, other, scenario string) (string, []string) {
	t.Helper()
	real, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(world, "tmux-fixture")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(`#!/bin/sh
set -eu
utf8=
if [ "${1-}" = -u ]; then utf8=1; shift; fi
[ "${1-}" = -S ] && [ "${2-}" = "$TMT_TEST_MARK_SOCKET" ] || exit 97
if [ "${3-}" = if-shell ] && [ "${6-}" = "$TMT_TEST_MARK_PANE" ]; then
  case "${9-}" in
    *BIND_REFUSED)
      if [ ! -e "$TMT_TEST_MARK_CHANGED" ]; then
        case "$TMT_TEST_MARK_SCENARIO" in
          'target drift') "$TMT_TEST_REAL_TMUX" -S "$2" respawn-pane -k -t "$6" /bin/cat ;;
          'mark moved') "$TMT_TEST_REAL_TMUX" -S "$2" select-pane -m -t "$TMT_TEST_MARK_OTHER" ;;
          *) exit 97 ;;
        esac
        : > "$TMT_TEST_MARK_CHANGED"
      fi
      ;;
  esac
fi
if [ -n "$utf8" ]; then exec "$TMT_TEST_REAL_TMUX" -u "$@"; fi
exec "$TMT_TEST_REAL_TMUX" "$@"
`), 0700); err != nil {
		t.Fatal(err)
	}
	return dir, []string{
		"TMT_TEST_REAL_TMUX=" + real, "TMT_TEST_MARK_SOCKET=" + target.Server, "TMT_TEST_MARK_PANE=" + target.PaneID,
		"TMT_TEST_MARK_CHANGED=" + filepath.Join(world, "changed"), "TMT_TEST_MARK_SCENARIO=" + scenario,
		"TMT_TEST_MARK_OTHER=" + other,
	}
}
