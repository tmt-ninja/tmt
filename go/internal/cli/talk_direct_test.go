//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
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

type unboundPTYServerRecorderFunc func(context.Context, storage.HostServerIncarnation, uint64) (string, error)

func (record unboundPTYServerRecorderFunc) HostServerID(ctx context.Context, server storage.HostServerIncarnation, now uint64) (string, error) {
	return record(ctx, server, now)
}

// Native host/pty.rs :518-526 distinguishes failure to record from an
// invalid UUID returned successfully. StorageError Display exposes the
// failed operation, not the internal SQLite cause (storage/errors.rs).
func TestDirectTalkBuiltInServerRecordFailureMatchesNative(t *testing.T) {
	server := core.ServerEvidence{Host: "pty", Socket: "/fixture.sock", PID: 7, StartTime: "ps-v1:fixture"}
	for _, tc := range []struct {
		name, mutation, message string
	}{
		{"read", "DROP TABLE host_servers", "Could not record the host server: Read host server failed"},
		{"insert", "CREATE TRIGGER refuse_test_insert BEFORE INSERT ON host_servers BEGIN SELECT RAISE(ABORT, 'private fixture cause'); END",
			"Could not record the host server: Record host server failed"},
		{"invalid UUID", "", "Host driver pty: the server UUID is invalid."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			var recorder externalServerRecorder = unboundPTYServerRecorderFunc(func(_ context.Context, incarnation storage.HostServerIncarnation, now uint64) (string, error) {
				want := storage.HostServerIncarnation{Host: "pty", SocketPath: server.Socket, ServerPID: server.PID, ServerStartTime: server.StartTime}
				if incarnation != want || now == 0 {
					t.Fatalf("registration got %+v at %d, want %+v", incarnation, now, want)
				}
				return "not-a-uuid", nil
			})
			if tc.mutation != "" {
				root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
				store, err := storage.Open(ctx, root)
				if err != nil {
					t.Fatal(err)
				}
				defer store.Close()
				db, err := sql.Open("sqlite", root.Database)
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				if _, err := db.ExecContext(ctx, tc.mutation); err != nil {
					t.Fatal(err)
				}
				recorder = store
			}
			id, failure := recordUnboundPTYServer(ctx, recorder, server)
			if id != "" || failure == nil || failure.Status != 1 || failure.Code != "RECONCILIATION_FAILED" ||
				failure.Message != tc.message || failure.Suggestion != "" {
				t.Fatalf("server ID = %q, failure = %+v, want RECONCILIATION_FAILED: %s", id, failure, tc.message)
			}
		})
	}
}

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

// The real command paths are exercised through a fake tmux and process reader.
func TestDirectTalkReportsNativeTmuxFailures(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "tmt-talk-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "s")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.Chmod(socket, 0); err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0); err != nil {
		t.Fatal(err)
	}
	_, deniedRead := os.Stat(filepath.Join(locked, "tmux"))
	if process.ExecPermissionErrno(deniedRead) != "EACCES" {
		t.Fatalf("fixture did not produce EACCES: %v", deniedRead)
	}
	const (
		pane          = "%7"
		missingTarget = "Pane target '%7' was not found."
		missingPane   = "Pane '%7' was not found."
		generic       = "Could not verify the recipient's tmux endpoint."
		permission    = "TMT cannot access the tmux socket. An agent sandbox may be blocking it: rerun this same command with the provider's escalation, or allow the socket. No pane input occurred."
	)
	list := func(serverID string, replace ...string) ports.Bounded {
		row := strings.Join([]string{socket, "101", serverID, "100", pane, "102", "", "$0", "crew", "@0", "0", "0", "pane", "sh", "/tmp"}, "\t") + "\n"
		return ports.Bounded{Stdout: []byte(strings.NewReplacer(replace...).Replace(row))}
	}
	denied := ports.Bounded{ExitCode: 1, Stderr: []byte("error connecting to " + socket + " (Permission denied)")}
	for _, tc := range []struct {
		name, at      string
		reply         ports.Bounded
		err           error
		code, message string
		status        int
	}{
		{"lookup exit", "display-message", ports.Bounded{ExitCode: 1}, nil, "PANE_NOT_FOUND", missingTarget, 3},
		{"lookup invalid pane", "display-message", ports.Bounded{}, nil, "PANE_NOT_FOUND", missingTarget, 3},
		{"lookup socket denied", "display-message", denied, nil, "TMUX_PERMISSION_DENIED", permission, 1},
		{"lookup timeout", "display-message", ports.Bounded{}, context.DeadlineExceeded, "RECONCILIATION_FAILED", "Could not execute tmux operation (ETIMEDOUT).", 1},
		{"lookup output limit", "display-message", ports.Bounded{Truncated: true}, nil, "RECONCILIATION_FAILED", "Could not execute tmux operation (ENOBUFS).", 1},
		{"lookup missing executable", "display-message", ports.Bounded{}, errors.Join(process.ErrChildNotStarted, os.ErrNotExist), "RECONCILIATION_FAILED", "Could not execute tmux operation (ENOENT).", 1},
		{"lookup spawn denied", "display-message", ports.Bounded{}, errors.Join(process.ErrChildNotStarted, deniedRead), "RECONCILIATION_FAILED", "Could not execute tmux operation (EACCES).", 1},
		{"lookup signal", "display-message", ports.Bounded{ExitCode: -1, Signal: 15}, nil, "RECONCILIATION_FAILED", "Could not execute tmux operation (SIGTERM).", 1},
		{"lookup cleanup", "display-message", ports.Bounded{}, errors.Join(context.DeadlineExceeded, process.ErrChildCleanupUnconfirmed), "RECONCILIATION_FAILED", "Could not execute tmux operation (ETIMEDOUT) (cleanup failed).", 1},
		{"resolved pane gone", "list-panes", ports.Bounded{}, nil, "PANE_NOT_FOUND", missingPane, 3},
		{"scoped listing exit", "list-panes", ports.Bounded{ExitCode: 2}, nil, "RECONCILIATION_FAILED", "Could not execute tmux operation (tmux exit 2).", 1},
		{"scoped listing denied", "list-panes", denied, nil, "TMUX_PERMISSION_DENIED", permission, 1},
		{"scoped listing cleanup", "list-panes", ports.Bounded{}, process.ErrChildCleanupUnconfirmed, "RECONCILIATION_FAILED", "Could not execute tmux operation (cleanup failed).", 1},
		{"scoped discovery malformed", "list-panes", ports.Bounded{Stdout: []byte("invalid\n")}, nil, "RECONCILIATION_FAILED", generic, 1},
		{"invalid server PID", "list-panes", list("", "\t101\t", "\tbad\t"), nil, "RECONCILIATION_FAILED", "tmux endpoint snapshot contains inconsistent server evidence.", 1},
		{"invalid pane PID", "list-panes", list("", "\t102\t", "\tbad\t"), nil, "RECONCILIATION_FAILED", "tmux endpoint snapshot contains incomplete pane evidence.", 1},
		{"invalid window index", "list-panes", list("", "\t@0\t0\t", "\t@0\tbad\t"), nil, "RECONCILIATION_FAILED", "tmux endpoint snapshot contains incomplete pane evidence.", 1},
		{"conflicting pane process", "list-panes", ports.Bounded{Stdout: append(list("").Stdout, list("", "\t102\t", "\t104\t").Stdout...)}, nil, "RECONCILIATION_FAILED", "tmux endpoint snapshot contains conflicting pane evidence.", 1},
		{"Go process proof unavailable", "ps", ports.Bounded{}, context.DeadlineExceeded, "RECONCILIATION_FAILED", generic, 1},
		{"server identity invalid", "list-panes", list("invalid"), nil, "RECONCILIATION_FAILED", "tmux server identity is unavailable.", 1},
		{"server ID read invalid", "show-options", ports.Bounded{Stdout: []byte("invalid\n")}, nil, "RECONCILIATION_FAILED", "tmux server identity is unavailable.", 1},
		{"server ID read denied", "show-options", denied, nil, "TMUX_PERMISSION_DENIED", permission, 1},
		{"server ID write denied", "set-option", denied, nil, "TMUX_PERMISSION_DENIED", permission, 1},
		{"server ID write signal", "set-option", ports.Bounded{ExitCode: -1, Signal: 9}, nil, "RECONCILIATION_FAILED", "Could not execute tmux operation (SIGKILL).", 1},
		{"reprobe timeout", "reprobe", ports.Bounded{}, context.DeadlineExceeded, "RECONCILIATION_FAILED", "Could not execute tmux operation (ETIMEDOUT).", 1},
		{"reprobe pane gone", "reprobe", ports.Bounded{}, nil, "PANE_NOT_FOUND", missingPane, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ops []string
			listings := 0
			app := application{caller: callerSelector{lookup: func(key string) (string, bool) {
				return socket + ",101,0", key == "TMUX"
			}}, tmux: func() (tmux.Client, error) {
				return tmux.Client{Path: filepath.Join(dir, "fake-tmux"), Process: checkPaneLookupRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
					op := "ps"
					if spec.Path != "/bin/ps" {
						if len(spec.Args) < 4 || !slices.Equal(spec.Args[:3], []string{"-u", "-S", socket}) {
							t.Fatalf("unexpected tmux command: %q", spec.Args)
						}
						op = spec.Args[3]
					}
					if op == "list-panes" {
						listings++
						if listings == 2 {
							op = "reprobe"
						}
					}
					ops = append(ops, op)
					if op == tc.at {
						return tc.reply, tc.err
					}
					switch op {
					case "display-message":
						return ports.Bounded{Stdout: []byte(socket + "\t" + pane + "\n")}, nil
					case "list-panes":
						return list(""), nil
					case "ps":
						return ports.Bounded{Stdout: []byte("101 Sat Jan  1 00:00:00 2000 S\n102 Sat Jan  1 00:00:00 2000 S\n")}, nil
					case "show-options":
						if slices.Contains(ops, "set-option") {
							return ports.Bounded{Stdout: []byte("123e4567-e89b-42d3-a456-426614174000\n")}, nil
						}
						return ports.Bounded{}, nil
					case "set-option":
						return ports.Bounded{}, nil
					default:
						t.Fatalf("unexpected operation %s", op)
						return ports.Bounded{}, nil
					}
				})}, nil
			}}
			_, got := app.resolveDirectTalkPane(t.Context(), home.Root{}, pane, true)
			if got == nil || got.Code != tc.code || got.Message != tc.message || got.Status != tc.status || got.Suggestion != "" {
				t.Fatalf("failure = %+v after %v, want %d %s %q", got, ops, tc.status, tc.code, tc.message)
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
