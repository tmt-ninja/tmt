//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestDirectTalkPinsDefaultPaneLookup(t *testing.T) {
	for _, tc := range []struct {
		name    string
		claim   string
		present bool
	}{
		{"unset", "", false},
		{"empty", "", true},
		{"malformed", "invalid", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			namespace, err := tmuxtest.Namespace()
			if err != nil {
				t.Fatal(err)
			}
			socket := filepath.Join(namespace, "fake-talk.sock")
			app := application{caller: callerSelector{lookup: func(key string) (string, bool) {
				if key == "TMUX" {
					return tc.claim, tc.present
				}
				return "", false
			}}}
			calls := 0
			app.tmux = func() (tmux.Client, error) {
				return tmux.Client{Path: "/fake/tmux", Process: checkPaneLookupRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
					calls++
					switch calls {
					case 1:
						if len(spec.Args) != 6 || !slices.Equal(spec.Args[:5], []string{"-u", "display-message", "-p", "-t", "%7"}) ||
							!strings.Contains(spec.Args[5], "#{pid}") {
							t.Fatalf("default pane lookup = %q", spec.Args)
						}
						return ports.Bounded{Stdout: []byte(socket + "\t%7\t101\n")}, nil
					case 2:
						if len(spec.Args) < 7 || !slices.Equal(spec.Args[:5], []string{"-u", "-S", socket, "list-panes", "-a"}) ||
							spec.Args[5] != "-f" || !strings.Contains(spec.Args[6], "%7") {
							t.Fatalf("scoped discovery = %q", spec.Args)
						}
						// The pane disappeared between reads.
						return ports.Bounded{}, nil
					default:
						t.Fatalf("unexpected tmux call %q", spec.Args)
						return ports.Bounded{}, nil
					}
				})}, nil
			}
			_, failure := app.resolveDirectTalkPane(t.Context(), home.Root{}, "%7", true)
			wantCalls := 2
			if tc.claim != "" {
				wantCalls = 0
			}
			if calls != wantCalls || failure == nil || failure.Code != "PANE_NOT_FOUND" {
				t.Fatalf("calls = %d, failure = %+v, want %d calls and PANE_NOT_FOUND", calls, failure, wantCalls)
			}
		})
	}
}

func TestTalkSenderHintsForClaudeBackgroundWithoutPane(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		present     bool
	}{
		{"unset", "", false},
		{"empty", "", true},
		{"set", "/fixture/claude-job", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			app := application{
				requestDiagnostics: &stderr,
				caller: callerSelector{lookup: func(name string) (string, bool) {
					return tc.value, name == "CLAUDE_JOB_DIR" && tc.present
				}},
			}
			if sender, originator, failure := app.talkSender(t.Context(), nil, false); sender != nil ||
				originator.Kind != core.OriginatorUnknown || failure != nil {
				t.Fatalf("sender = %+v, originator = %+v, failure = %+v", sender, originator, failure)
			}
			want := ""
			if tc.present {
				want = "hint: This command may run inside a Claude background session that cannot be tied to a pane. Stop it (`claude agents --json` lists its id and sessionId; then `claude stop <id>`) and resume it in that pane: `tmt run <name> claude --resume <sessionId>`\n"
			}
			if stderr.String() != want {
				t.Fatalf("stderr = %q, want %q", stderr.String(), want)
			}
		})
	}
}

// Both arms must store and deliver an explicit pane request from outside
// tmux. The real default lookup is confined to an owned private namespace.
func TestDirectTalkToPrivateDefaultPaneMatchesNative(t *testing.T) {
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if !flavor.NativeCompatible || native == "" {
		t.Skip("nativecompat oracle not configured")
	}
	goCLI := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if goCLI.err != nil {
		t.Fatal(goCLI.err)
	}
	for _, arm := range []struct{ name, path string }{{"Go", goCLI.path}, {"Rust", native}} {
		t.Run(arm.name, func(t *testing.T) {
			world := t.TempDir()
			root := storagetest.Seed(t, filepath.Join(world, "state"))
			db, err := sql.Open("sqlite", "file:"+root.Database+"?mode=ro&_pragma=busy_timeout(5000)")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			server := tmuxtest.StartDefault(t)
			for _, claim := range []string{"unset", "empty"} {
				t.Run(claim, func(t *testing.T) {
					received := filepath.Join(world, "received-"+claim)
					pane := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:",
						"/bin/sh", "-c", `set -eu; /bin/stty -echo; : > "$1"; while IFS= read -r line; do printf '%s\n' "$line" >> "$1"; done`,
						"fixture", received))
					ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
					defer cancel()
					waitForPrivateFake(t, ctx, func() (bool, error) {
						_, err := os.Stat(received)
						if errors.Is(err, os.ErrNotExist) {
							return false, nil
						}
						return err == nil, err
					})
					env := []string{"HOME=" + world, "XDG_CONFIG_HOME=" + filepath.Join(world, "config"),
						"TMT_HOME=" + root.Dir, "TMT_GO_HOME=" + filepath.Join(world, "unused-go"),
						"PATH=" + clitest.ToolPath, "TMUX_TMPDIR=" + filepath.Dir(filepath.Dir(server.Socket))}
					if claim == "empty" {
						env = append(env, "TMUX=")
					}
					prompt := "private default pane delivery " + claim
					receipt, err := clitest.RunSpec(ctx, ports.ProcessSpec{
						Path: arm.path, Args: []string{"talk", pane, prompt, "--detach", "--no-preamble", "--json"},
						Dir: world, Env: env, Timeout: 12 * time.Second, MaxOut: 16 << 10, MaxStderr: 4096,
					})
					var sent talkReport
					if err != nil || receipt.Truncated || receipt.ExitCode != 0 ||
						json.Unmarshal(receipt.Stdout, &sent) != nil || sent.Status != "sent" ||
						sent.RequestID == "" || sent.Pane != pane {
						t.Fatalf("talk exit=%d stdout=%q stderr=%q (%v)", receipt.ExitCode, receipt.Stdout, receipt.Stderr, err)
					}
					var route, storedPane, message string
					err = db.QueryRowContext(ctx, "SELECT route_kind, pane_id, message_text FROM request_attempts WHERE request_id = ?", sent.RequestID).
						Scan(&route, &storedPane, &message)
					if err != nil || route != "pane" || storedPane != pane || message != prompt {
						t.Fatalf("durable request %s: route=%q pane=%q prompt=%q (%v)", sent.RequestID, route, storedPane, message, err)
					}
					waitForPrivateFake(t, ctx, func() (bool, error) {
						input, err := os.ReadFile(received)
						return bytes.Contains(input, []byte(prompt)), err
					})
				})
			}
		})
	}
}

func TestDirectPaneTalkUsesDurableReceipt(t *testing.T) {
	world, bin := t.TempDir(), t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	t.Setenv(home.EnvHome, root.Dir)
	binary, codex := filepath.Join(bin, flavor.Binary), filepath.Join(bin, "codex")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for _, build := range [][2]string{{binary, "../../cmd/tmt-go"}, {codex, "../../test/fixtures/fakeprovider"}} {
		buildPrivateFixture(t, ctx, build[0], build[1])
	}
	t.Setenv("HOME", world)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	// Keep the idle login pane from choosing a user shell that writes history
	// while the test removes its disposable home.
	t.Setenv("SHELL", "/bin/sh")
	server := tmuxtest.Start(t)
	if shell := strings.TrimSpace(server.Run("show-options", "-gv", "default-shell")); shell != "/bin/sh" {
		t.Fatalf("private server selected shell %q", shell)
	}
	for _, provider := range []string{"claude", "gemini"} {
		if err := os.WriteFile(filepath.Join(bin, provider), []byte("#!/bin/sh\nexit 97\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	guard := `set -eu
PATH="$1:/usr/bin:/bin"
HOME="$2"
CODEX_HOME="$2/fake-codex-home"
CLAUDE_CONFIG_DIR="$2/fake-claude-home"
GEMINI_CLI_HOME="$2/fake-gemini-home"
export PATH HOME CODEX_HOME CLAUDE_CONFIG_DIR GEMINI_CLI_HOME
for provider in claude codex gemini; do
  expected="$1/$provider"
  if [ "$(command -v "$provider")" != "$expected" ] || [ ! -f "$expected" ] || [ ! -x "$expected" ] || [ -L "$expected" ]; then
    exit 98
  fi
done
/bin/stty -echo
exec "$1/codex"`
	args := []string{"/usr/bin/env", "HOME=" + world, home.EnvHome + "=" + root.Dir,
		"TMT_EXECUTABLE=" + binary, "/bin/sh", "-c", guard, "fixture", bin, world}
	for i, arg := range args {
		args[i] = core.CommandWord(arg)
	}

	type document struct {
		Status        string
		RequestID     core.RequestID
		Pane          string
		Identity      *output.TargetIdentity
		Response      string
		BodyBytes     uint64
		SubmittedAtMs uint64
	}
	paneEnv := clitest.PaneEnvironment(t, append(tmuxtest.Env(), "PATH="+bin+":/usr/bin:/bin"))
	for _, detach := range []bool{false, true} {
		t.Run("detach_"+strconv.FormatBool(detach), func(t *testing.T) {
			paneOptions := append([]string{"new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:"}, paneEnv...)
			pane := strings.TrimSpace(server.Run(append(paneOptions, strings.Join(args, " "))...))
			waitForPrivateFake(t, ctx, func() (bool, error) {
				return strings.Contains(server.Run("capture-pane", "-p", "-t", pane), "Ask Codex to do anything"), nil
			})
			contextText := strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{socket_path},#{pid},#{session_id}"))
			comma := strings.LastIndexByte(contextText, ',')
			if comma < 0 || comma+2 >= len(contextText) || contextText[comma+1] != '$' {
				t.Fatalf("unexpected private tmux context")
			}
			contextText = contextText[:comma+1] + contextText[comma+2:]
			call := func(args ...string) (int, []byte) {
				t.Helper()
				cmd := exec.CommandContext(ctx, binary, args...)
				cmd.Env = append(tmuxtest.Env(), "PATH="+clitest.ToolPath, "TMUX="+contextText)
				data, err := clitest.CombinedOutput(cmd)
				if err == nil {
					return 0, data
				}
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Fatalf("call %q: %v", args, err)
				}
				return exit.ExitCode(), data
			}
			const prompt = "  verify 日本語🙂 ; literal\t  \nsecond line  "
			const body = "ack: " + prompt
			selector := pane
			options := []string{"--timeout", "8"}
			if detach {
				options = []string{"--detach"}
				selector = strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{session_name}:#{window_index}.#{pane_index}"))
			}
			status, raw := call(append([]string{"talk", selector, prompt, "--no-preamble", "--json"}, options...)...)
			var talk document
			if status != 0 || json.Unmarshal(raw, &talk) != nil || talk.RequestID == "" ||
				talk.Pane != pane || talk.Identity != nil {
				t.Fatalf("unbound pane talk: exit=%d output=%s", status, raw)
			}
			if detach && talk.Status != "sent" || !detach && (talk.Status != "completed" || talk.Response != body ||
				talk.BodyBytes != uint64(len(body)) || talk.SubmittedAtMs == 0) {
				t.Fatalf("unexpected talk status or exact body: %+v", talk)
			}
			var result document
			waitForPrivateFake(t, ctx, func() (bool, error) {
				status, raw := call("result", string(talk.RequestID), "--json")
				if status == 3 {
					return false, nil
				}
				if status != 0 {
					return false, fmt.Errorf("result exit=%d output=%s", status, raw)
				}
				return true, json.Unmarshal(raw, &result)
			})
			if result.Status != "completed" || result.RequestID != talk.RequestID || result.Response != body ||
				result.BodyBytes != uint64(len(body)) || result.SubmittedAtMs == 0 ||
				!detach && result.SubmittedAtMs != talk.SubmittedAtMs {
				t.Fatalf("fresh result was not the same durable reply: %+v", result)
			}
		})
	}
}

func TestDirectPaneTalkRefusesReplacementBeforePaste(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := tmuxtest.Start(t)
	pane := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:", "cat"))
	pid := strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pid}"))
	claim := server.Socket + "," + pid + ",0"
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	app := systemApplication()
	app.caller.lookup = func(key string) (string, bool) {
		switch key {
		case "TMUX":
			return claim, true
		case "TMUX_PANE":
			return pane, true
		default:
			return "", false
		}
	}
	deliver := app.live.deliver
	calls := 0
	app.live.deliver = func(ctx context.Context, root home.Root, target delivery.PasteTarget, input ports.DeliveryInput) (talkPaste, error) {
		calls++
		if target.Binding != nil || target.Unbound == nil || target.Pane.PaneID != pane {
			t.Fatalf("expected frozen unbound target, got %+v", target)
		}
		old := target.Unbound.Process.PID
		server.Run("respawn-pane", "-k", "-t", pane, "cat")
		fresh := strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pane_pid}"))
		if fresh == "" || fresh == strconv.FormatUint(old, 10) {
			t.Fatal("fixture did not replace the pane process")
		}
		return deliver(ctx, root, target, input)
	}
	const prompt = "must never reach replacement fixture"
	inv, failure := parse([]string{"talk", pane, prompt, "--detach", "--json"})
	if failure != nil {
		t.Fatal(failure)
	}
	report, ok := app.runRequest(t.Context(), resolvedRoot(root), inv, nil).(*output.Failure)
	// Native talk_command.rs Pane route (:556-595): DeliveryError Display in
	// the prepare stage, and no delivery state (correlated, :181-188).
	if !ok || calls != 1 || report.Code != "DELIVERY_PREPARATION_FAILED" ||
		report.Message != "Message preparation failed before pane input." || report.Stage != "prepare" ||
		report.Request == nil || report.Request.RequestID == "" || report.Request.DeliveryState != "" {
		t.Fatalf("changed endpoint was not refused cleanly: calls=%d, report=%+v", calls, report)
	}
	if strings.Contains(server.Run("capture-pane", "-p", "-t", pane), prompt) {
		t.Fatal("replacement process received pane input")
	}
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		req, err := tx.Requests().FindByID(core.RequestID(report.Request.RequestID))
		if err == nil && (req == nil || req.Status != core.AttemptDefinitelyFailed || req.ResponseSubmittedAtMs != nil ||
			req.Route.Kind != core.RequestRoutePane || req.Route.Pane == nil || req.Route.Pane.PaneID != pane) {
			t.Errorf("replacement settlement: %+v", req)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
