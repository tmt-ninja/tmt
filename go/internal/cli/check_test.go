package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestCheckCapturesExplicitPrivatePaneWithPositionalLinePrecedence(t *testing.T) {
	server := tmuxtest.Start(t)
	t.Setenv(flavor.EnvHome, storagetest.Seed(t, filepath.Join(t.TempDir(), "state")).Dir)
	pane := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:",
		"/bin/sh", "-c", `printf 'private-capture-marker\n'; read -r ignored`))
	pid := strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pid}"))
	app := systemApplication()
	app.caller.lookup = func(key string) (string, bool) {
		switch key {
		case "TMUX":
			return server.Socket + "," + pid + ",0", true
		case "TMUX_PANE":
			return pane, true
		}
		return "", false
	}
	// Use the captured marker from this private shell as the exact expected
	// payload, after the host reports the complete output.
	var screenText string
	waitForPrivateFake(t, t.Context(), func() (bool, error) {
		screen, err := app.live.capture(t.Context(), ports.PaneRef{Server: server.Socket, PaneID: pane}, ports.CaptureOpts{})
		screenText = screen.Text
		return strings.HasPrefix(screen.Text, "private-capture-marker\n"), err
	})
	assertResponse(t, app, []string{"check", pane, "0", "--lines", "8", "--json"}, 0, map[string]any{
		"target": pane, "pane": pane, "lines": float64(0), "output": screenText,
	})
	assertResponse(t, app, []string{"read", pane, "--capture-only", "--lines=0", "--json"}, 0, map[string]any{
		"target": pane, "pane": pane, "lines": float64(0), "output": screenText,
	})
}

type checkPaneLookupRunner func(context.Context, ports.ProcessSpec) (ports.Bounded, error)

func (run checkPaneLookupRunner) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	return run(ctx, spec)
}

// directCheckSnapshotReply answers native check's endpoint snapshot of the
// resolved pane (show-options for the server identity, one scoped
// list-panes, then the pane process's start) for the fake tmux runners.
func directCheckSnapshotReply(spec ports.ProcessSpec, socket, pane string) (ports.Bounded, bool) {
	const serverID = "3fa85f64-5717-4562-b3fc-2c963f66afa6"
	switch {
	case spec.Path == "/bin/ps":
		return ports.Bounded{Stdout: []byte("Sat Jan  1 00:00:00 2000 S\n")}, true
	case slices.Contains(spec.Args, "show-options"):
		return ports.Bounded{Stdout: []byte(serverID + "\n")}, true
	case slices.Contains(spec.Args, "list-panes"):
		row := strings.Join([]string{socket, serverID, "101", "1700000000", pane, "102", ""}, "\t")
		return ports.Bounded{Stdout: []byte(row + "\n")}, true
	}
	return ports.Bounded{}, false
}

// Both check modes initialize only the selected private tmux server, then
// capture the same pane with the same ID on subsequent calls.
func TestDirectCheckInitializesTmuxServerIdentityMatchesNative(t *testing.T) {
	goCLI := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if goCLI.err != nil {
		t.Fatal(goCLI.err)
	}
	for _, impl := range []struct{ name, path string }{
		{"Go", goCLI.path}, {"Rust", os.Getenv("TMT_GO_PARITY_NATIVE")},
	} {
		t.Run(impl.name, func(t *testing.T) {
			if impl.name == "Rust" && (impl.path == "" || !flavor.NativeCompatible) {
				t.Skip("nativecompat oracle not configured")
			}
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			root := storagetest.Seed(t, filepath.Join(world, "state"))
			nativeRoot, goRoot := filepath.Join(world, "unused-native"), root.Dir
			if flavor.NativeCompatible {
				nativeRoot, goRoot = root.Dir, filepath.Join(world, "unused-go")
			}
			server := tmuxtest.Start(t)
			pane := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:",
				"/bin/sh", "-c", `printf 'private server identity fixture\n'; read -r ignored`))
			pid := strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pid}"))
			var screen string
			waitForPrivateFake(t, t.Context(), func() (bool, error) {
				screen = server.Run("capture-pane", "-p", "-t", pane, "-S", "-1")
				return strings.Contains(screen, "private server identity fixture"), nil
			})
			option := func(name string) string {
				return strings.TrimSuffix(server.Run("show-options", "-s", "-q", "-v", name), "\n")
			}
			if id := option(tmux.ServerIDOption); id != "" {
				t.Fatalf("private server already has an ID: %q", id)
			}
			const unrelated = "@fixture-check-identity-peer"
			server.Run("set-option", "-s", unrelated, "stay")
			marker := server.Run("show-options", "-p", "-q", "-v", "-t", pane, tmux.AgentOption)
			want, err := json.Marshal(checkReport{Target: pane, Pane: pane, Lines: 1, Output: screen})
			if err != nil {
				t.Fatal(err)
			}
			var firstID string
			for _, captureOnly := range []bool{true, false} {
				args := []string{"check", pane, "--lines=1", "--json"}
				if captureOnly {
					args = append(args, "--capture-only")
				}
				result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
					Path: impl.path, Args: args, Dir: world, Timeout: 8 * time.Second, MaxOut: 16 << 10, MaxStderr: 4096,
					Env: []string{"HOME=" + world, "XDG_CONFIG_HOME=" + filepath.Join(world, "config"),
						"TMT_HOME=" + nativeRoot, "TMT_GO_HOME=" + goRoot, "PATH=" + clitest.ToolPath,
						"TMUX=" + server.Socket + "," + pid + ",0", "TMUX_PANE=" + pane},
				})
				if err != nil || result.Truncated || result.ExitCode != 0 || len(result.Stderr) != 0 ||
					!bytes.Equal(result.Stdout, append(want, '\n')) {
					t.Fatalf("%v exit=%d stdout=%q stderr=%q (%v), want %s", args, result.ExitCode, result.Stdout, result.Stderr, err, want)
				}
				gotID := option(tmux.ServerIDOption)
				if !core.IsCanonicalIdentityID(gotID) || gotID[14] != '4' || firstID != "" && firstID != gotID {
					t.Fatalf("invalid or replaced server ID: prior=%q current=%q", firstID, gotID)
				}
				firstID = gotID
			}
			if option(unrelated) != "stay" ||
				server.Run("show-options", "-p", "-q", "-v", "-t", pane, tmux.AgentOption) != marker {
				t.Fatal("check changed unrelated server or pane metadata")
			}
		})
	}
}

func TestDirectCheckOutsideTmuxPreservesCLocaleCaptureMatchesNative(t *testing.T) {
	goCLI := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if goCLI.err != nil {
		t.Fatal(goCLI.err)
	}
	for _, impl := range []struct{ name, path string }{
		{"Go", goCLI.path}, {"Rust", os.Getenv("TMT_GO_PARITY_NATIVE")},
	} {
		t.Run(impl.name, func(t *testing.T) {
			if impl.name == "Rust" && (impl.path == "" || !flavor.NativeCompatible) {
				t.Skip("nativecompat oracle not configured")
			}
			const marker = "UTF-8: 日本語 café 🦀"
			server := tmuxtest.Start(t)
			pane := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:",
				"/bin/sh", "-c", `printf '%s\n' "$1"; read -r ignored`, "fixture", marker))
			var screen string
			waitForPrivateFake(t, t.Context(), func() (bool, error) {
				screen = server.Run("-u", "capture-pane", "-p", "-t", pane)
				return strings.HasPrefix(screen, marker+"\n"), nil
			})

			world := t.TempDir()
			root := storagetest.Seed(t, filepath.Join(world, "state"))
			nativeRoot, goRoot := filepath.Join(world, "unused-native"), root.Dir
			if flavor.NativeCompatible {
				nativeRoot, goRoot = root.Dir, filepath.Join(world, "unused-go")
			}
			tmuxPath, err := exec.LookPath("tmux")
			if err != nil || !filepath.IsAbs(tmuxPath) {
				t.Fatalf("private fixture tmux executable = %q: %v", tmuxPath, err)
			}
			bin := filepath.Join(world, "bin")
			if err := os.Mkdir(bin, 0o700); err != nil {
				t.Fatal(err)
			}
			// Every wrapper call reaches only the asserted private server,
			// including the first lookup without a CLI socket selector.
			const wrapper = `#!/bin/sh
utf8=
if [ "${1-}" = -u ]; then utf8=-u; shift; fi
if [ "${1-}" = -S ]; then
    [ "${2-}" = "$FIXTURE_SOCKET" ] || exit 91
    shift 2
fi
case "${1-}" in ''|-*) exit 92 ;; esac
exec "$FIXTURE_TMUX" ${utf8:+-u} -S "$FIXTURE_SOCKET" "$@"
`
			if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(wrapper), 0o700); err != nil {
				t.Fatal(err)
			}
			runCheck := func(target string, wantStatus int, want []byte) {
				t.Helper()
				result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
					Path: impl.path, Args: []string{"check", target, "0", "--json"}, Dir: world,
					Timeout: 8 * time.Second, MaxOut: 16 << 10, MaxStderr: 4096,
					Env: []string{"HOME=" + world, "XDG_CONFIG_HOME=" + filepath.Join(world, "config"),
						"TMT_HOME=" + nativeRoot, "TMT_GO_HOME=" + goRoot, "PATH=" + bin + ":" + clitest.ToolPath,
						"FIXTURE_TMUX=" + tmuxPath, "FIXTURE_SOCKET=" + server.Socket, "LANG=C", "LC_ALL=C"},
				})
				if err != nil || result.Truncated || result.ExitCode != wantStatus || len(result.Stderr) != 0 ||
					!bytes.Equal(result.Stdout, want) {
					t.Fatalf("check %q: exit=%d stdout=%q stderr=%q (%v), want exit=%d stdout=%q",
						target, result.ExitCode, result.Stdout, result.Stderr, err, wantStatus, want)
				}
			}
			want, err := json.Marshal(checkReport{Target: pane, Pane: pane, Lines: 0, Output: screen})
			if err != nil {
				t.Fatal(err)
			}
			runCheck(pane, 0, append(want, '\n'))
			runCheck("%999999", 3, []byte(`{"error":{"code":"PANE_NOT_FOUND","message":"Pane target '%999999' was not found."}}`+"\n"))
		})
	}
}

func TestDirectCheckExactPaneUsesSocketWithoutCallerPane(t *testing.T) {
	root := t.TempDir()
	socket := filepath.Join(root, "private.sock")
	valid := socket + ",42,0"
	const target = "%4"
	for _, tc := range []struct {
		name, target, tmux, callerPane string
		wantCapture, foreignSocket     bool
	}{
		{name: "exact pane with no caller pane", target: target, tmux: valid, wantCapture: true},
		{name: "exact pane with malformed caller pane", target: target, tmux: valid, callerPane: "stale", wantCapture: true},
		{name: "exact pane with different caller pane", target: target, tmux: valid, callerPane: "%9", wantCapture: true},
		{name: "exact pane refuses a foreign socket reply", target: target, tmux: valid, foreignSocket: true},
		{name: "exact pane with no caller context", target: target, wantCapture: true},
		{name: "exact pane with only a caller pane", target: target, callerPane: "%9", wantCapture: true},
		{name: "indexed pane without a socket locator", target: "0.1", callerPane: "%9"},
		{name: "exact pane with malformed socket locator", target: target, tmux: socket + ",bad,0", callerPane: "%9"},
		{name: "indexed pane with complete locator", target: "0.1", tmux: valid, callerPane: "%9", wantCapture: true},
		{name: "indexed pane with no caller pane", target: "0.1", tmux: valid},
		{name: "indexed pane with malformed caller pane", target: "0.1", tmux: valid, callerPane: "stale"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookups, captures, paneLocatorReads := 0, 0, 0
			client := tmux.Client{Path: filepath.Join(root, "fake-tmux"),
				Process: checkPaneLookupRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
					if reply, ok := directCheckSnapshotReply(spec, socket, target); ok {
						if spec.Path != "/bin/ps" && !slices.Equal(spec.Args[:3], []string{"-u", "-S", socket}) {
							t.Fatalf("snapshot was not pinned to the selected socket: %q", spec.Args)
						}
						return reply, nil
					}
					lookups++
					want := []string{"-u"}
					if tc.tmux != "" {
						want = append(want, "-S", socket)
					}
					want = append(want, "display-message", "-p", "-t", tc.target)
					if len(spec.Args) != len(want)+1 || !slices.Equal(spec.Args[:len(want)], want) {
						t.Fatalf("lookup did not use the selected socket and target: %q", spec.Args)
					}
					observedSocket := socket
					if tc.foreignSocket {
						observedSocket = filepath.Join(root, "foreign.sock")
					}
					return ports.Bounded{Stdout: []byte(observedSocket + "\t" + target + "\n")}, nil
				}),
			}
			app := application{
				store: callerTestStore{},
				tmux: func() (tmux.Client, error) {
					if !tc.wantCapture && !tc.foreignSocket {
						t.Fatal("invalid locator reached tmux client acquisition")
					}
					return client, nil
				},
				caller: callerSelector{lookup: func(key string) (string, bool) {
					switch key {
					case "TMUX":
						return tc.tmux, tc.tmux != ""
					case "TMUX_PANE":
						paneLocatorReads++
						return tc.callerPane, tc.callerPane != ""
					default:
						return "", false
					}
				}},
				live: liveTalkHost{capture: func(_ context.Context, pane ports.PaneRef, options ports.CaptureOpts) (ports.Screen, error) {
					captures++
					if pane != (ports.PaneRef{Server: socket, PaneID: target}) || options.Lines != 2 {
						t.Fatalf("capture = %+v %+v", pane, options)
					}
					return ports.Screen{Pane: pane, Text: "private capture"}, nil
				}},
			}
			report := app.checkDirect(t.Context(), home.Root{}, tc.target, 2, nil)
			if tc.target == target && paneLocatorReads != 0 {
				t.Fatalf("exact pane read TMUX_PANE %d times", paneLocatorReads)
			}
			var stdout, stderr bytes.Buffer
			status := publish(&stdout, &stderr, report, true)
			if !tc.wantCapture {
				want := `{"error":{"code":"PANE_NOT_FOUND","message":"Could not verify the caller pane."}}` + "\n"
				wantLookups := 0
				if tc.foreignSocket {
					want = `{"error":{"code":"PANE_NOT_FOUND","message":"Pane target '%4' was not found."}}` + "\n"
					wantLookups = 1
				}
				if status != 3 || stdout.String() != want || stderr.Len() != 0 || lookups != wantLookups || captures != 0 {
					t.Fatalf("refusal: status=%d stdout=%q stderr=%q lookups=%d captures=%d", status, &stdout, &stderr, lookups, captures)
				}
				return
			}
			var document checkReport
			if err := json.Unmarshal(stdout.Bytes(), &document); status != 0 || stderr.Len() != 0 ||
				err != nil || document.Target != tc.target || document.Pane != target || document.Lines != 2 ||
				document.Output != "private capture" || document.Identity != nil || lookups != 1 || captures != 1 {
				t.Fatalf("capture: status=%d stdout=%q stderr=%q lookups=%d captures=%d (%v)", status, &stdout, &stderr, lookups, captures, err)
			}
		})
	}
}

func TestDirectCheckLookupErrorsMatchNativeFailure(t *testing.T) {
	const target = "%4"
	root := t.TempDir()
	socket := filepath.Join(root, "private.sock")
	pane := ports.PaneRef{Server: socket, PaneID: target}
	const generic = `{"error":{"code":"RECONCILIATION_FAILED","message":"Could not verify the recipient's tmux endpoint."}}` + "\n"
	const genericHuman = "error: Could not verify the recipient's tmux endpoint\n"
	const missing = `{"error":{"code":"PANE_NOT_FOUND","message":"Pane target '%4' was not found."}}` + "\n"
	for _, tc := range []struct {
		name   string
		failAt string
		reply  ports.Bounded
		err    error
		status int
		json   string
		human  string
	}{
		{name: "timed out", err: context.DeadlineExceeded, status: 1,
			json:  `{"error":{"code":"RECONCILIATION_FAILED","message":"Could not execute tmux operation (ETIMEDOUT)."}}` + "\n",
			human: "error: Could not execute tmux operation (ETIMEDOUT)\n"},
		{name: "output limit", reply: ports.Bounded{Truncated: true}, err: process.ErrOutputLimit, status: 1,
			json:  `{"error":{"code":"RECONCILIATION_FAILED","message":"Could not execute tmux operation (ENOBUFS)."}}` + "\n",
			human: "error: Could not execute tmux operation (ENOBUFS)\n"},
		{name: "output limit with unconfirmed cleanup", reply: ports.Bounded{Truncated: true},
			err:    errors.Join(process.ErrOutputLimit, process.ErrChildCleanupUnconfirmed),
			status: 1,
			json:   `{"error":{"code":"RECONCILIATION_FAILED","message":"Could not execute tmux operation (ENOBUFS) (cleanup failed)."}}` + "\n",
			human:  "error: Could not execute tmux operation (ENOBUFS) (cleanup failed)\n"},
		{name: "executable missing at spawn", err: errors.Join(process.ErrChildNotStarted, os.ErrNotExist), status: 1,
			json:  `{"error":{"code":"RECONCILIATION_FAILED","message":"Could not execute tmux operation (ENOENT)."}}` + "\n",
			human: "error: Could not execute tmux operation (ENOENT)\n"},
		{name: "ENOENT without spawn evidence", err: os.ErrNotExist,
			status: 1,
			json:   `{"error":{"code":"RECONCILIATION_FAILED","message":"Could not execute tmux operation (ENOENT)."}}` + "\n",
			human:  "error: Could not execute tmux operation (ENOENT)\n"},
		{name: "spawn failed with generic permission", err: errors.Join(process.ErrChildNotStarted, os.ErrPermission),
			status: 1,
			json:   `{"error":{"code":"RECONCILIATION_FAILED","message":"Could not execute tmux operation."}}` + "\n",
			human:  "error: Could not execute tmux operation\n"},
		{name: "spawn ENOENT with unconfirmed cleanup",
			err:    errors.Join(process.ErrChildNotStarted, os.ErrNotExist, process.ErrChildCleanupUnconfirmed),
			status: 1,
			json:   `{"error":{"code":"RECONCILIATION_FAILED","message":"Could not execute tmux operation (ENOENT) (cleanup failed)."}}` + "\n",
			human:  "error: Could not execute tmux operation (ENOENT) (cleanup failed)\n"},
		{name: "completed missing pane", reply: ports.Bounded{ExitCode: 1}, status: 3, json: missing,
			human: "error: Pane target '%4' was not found\n"},
		{name: "cleanup not confirmed", err: errors.Join(context.DeadlineExceeded, process.ErrChildCleanupUnconfirmed),
			status: 1,
			json:   `{"error":{"code":"RECONCILIATION_FAILED","message":"Could not execute tmux operation (ETIMEDOUT) (cleanup failed)."}}` + "\n",
			human:  "error: Could not execute tmux operation (ETIMEDOUT) (cleanup failed)\n"},
		{name: "scoped snapshot timed out", failAt: "list-panes", err: context.DeadlineExceeded, status: 1,
			json:  `{"error":{"code":"RECONCILIATION_FAILED","message":"Could not execute tmux operation (ETIMEDOUT)."}}` + "\n",
			human: "error: Could not execute tmux operation (ETIMEDOUT)\n"},
		{name: "scoped snapshot output limit", failAt: "list-panes", err: process.ErrOutputLimit, status: 1,
			json:  `{"error":{"code":"RECONCILIATION_FAILED","message":"Could not execute tmux operation (ENOBUFS)."}}` + "\n",
			human: "error: Could not execute tmux operation (ENOBUFS)\n"},
		// Native pane_presence takes current_snapshot's error to
		// binding_failure (target.rs :112, binding_error.rs :42-68): the
		// TmuxError's Display, which says a failed cleanup after its cause
		// (tmux/mod.rs :261-263).
		{name: "scoped snapshot cleanup not confirmed", failAt: "list-panes",
			err:    errors.Join(context.DeadlineExceeded, process.ErrChildCleanupUnconfirmed),
			status: 1,
			json:   `{"error":{"code":"RECONCILIATION_FAILED","message":"Could not execute tmux operation (ETIMEDOUT) (cleanup failed)."}}` + "\n",
			human:  "error: Could not execute tmux operation (ETIMEDOUT) (cleanup failed)\n"},
		// GO ONLY, not native's failure: native's snapshot of a pane target
		// reads no process (its session has no discovery fence,
		// tmux/binding.rs :279-299; host.rs for_target :646-659), so it has
		// no such refusal and no sentence for it. Go proves the pane's
		// process and says so in its own words.
		{name: "pane process proof timed out", failAt: "ps", err: context.DeadlineExceeded, status: 1, json: generic, human: genericHuman},
		{name: "resolved pane", reply: ports.Bounded{Stdout: []byte(socket + "\t" + target + "\n")},
			json:  `{"target":"%4","pane":"%4","lines":2,"output":"private capture"}` + "\n",
			human: "OUTPUT %4 %4\nprivate capture\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			captures := 0
			client := tmux.Client{Path: filepath.Join(root, "fake-tmux"),
				Process: checkPaneLookupRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
					op := "ps"
					if spec.Path != "/bin/ps" {
						if len(spec.Args) < 4 || !slices.Equal(spec.Args[:3], []string{"-u", "-S", socket}) || spec.Timeout <= 0 {
							t.Fatalf("unexpected tmux command: %+v", spec)
						}
						op = spec.Args[3]
					}
					calls = append(calls, op)
					switch op {
					case "display-message":
						want := []string{"-p", "-t", target}
						if len(spec.Args) != 8 || !slices.Equal(spec.Args[4:7], want) {
							t.Fatalf("unexpected pane lookup: %+v", spec)
						}
						if tc.failAt != "" {
							return ports.Bounded{Stdout: []byte(socket + "\t" + target + "\n")}, nil
						}
						return tc.reply, tc.err
					case "list-panes":
						want := []string{"-a", "-f", "#{==:#{pane_id}," + target + "}", "-F"}
						if len(spec.Args) != 9 || !slices.Equal(spec.Args[4:8], want) {
							t.Fatalf("unexpected pane snapshot: %+v", spec)
						}
					}
					if op == tc.failAt {
						return tc.reply, tc.err
					}
					if reply, ok := directCheckSnapshotReply(spec, socket, target); ok {
						return reply, nil
					}
					t.Fatalf("unexpected probe command: %+v", spec)
					return ports.Bounded{}, nil
				}),
			}
			app := application{
				store: callerTestStore{},
				tmux:  func() (tmux.Client, error) { return client, nil },
				caller: callerSelector{lookup: func(key string) (string, bool) {
					switch key {
					case "TMUX":
						return socket + ",42,0", true
					case "TMUX_PANE":
						return target, true
					default:
						return "", false
					}
				}},
				live: liveTalkHost{capture: func(_ context.Context, got ports.PaneRef, options ports.CaptureOpts) (ports.Screen, error) {
					captures++
					if tc.status != 0 || got != pane || options.Lines != 2 {
						t.Fatalf("unexpected capture: %+v %+v", got, options)
					}
					return ports.Screen{Pane: pane, Text: "private capture"}, nil
				}},
			}
			report := app.checkDirect(t.Context(), home.Root{}, target, 2, nil)
			var stdout, stderr bytes.Buffer
			if status := publish(&stdout, &stderr, report, true); status != tc.status ||
				stdout.String() != tc.json || stderr.Len() != 0 {
				t.Fatalf("JSON: status=%d stdout=%q stderr=%q", status, &stdout, &stderr)
			}
			stdout.Reset()
			stderr.Reset()
			status := publish(&stdout, &stderr, report, false)
			if status != tc.status || status == 0 && (stdout.String() != tc.human || stderr.Len() != 0) ||
				status != 0 && (stderr.String() != tc.human || stdout.Len() != 0) {
				t.Fatalf("human: status=%d stdout=%q stderr=%q", status, &stdout, &stderr)
			}
			wantCalls := []string{"display-message"}
			if tc.failAt != "" || tc.status == 0 {
				wantCalls = append(wantCalls, "show-options", "list-panes")
			}
			if tc.failAt == "ps" || tc.status == 0 {
				wantCalls = append(wantCalls, "ps")
			}
			wantCaptures := 0
			if tc.status == 0 {
				wantCaptures = 1
			}
			if !slices.Equal(calls, wantCalls) || captures != wantCaptures {
				t.Fatalf("commands=%q captures=%d; want %q and %d captures", calls, captures, wantCalls, wantCaptures)
			}
		})
	}
}

func TestDirectCheckClassifiesTmuxLookupFailure(t *testing.T) {
	bin := t.TempDir()
	tool := filepath.Join(bin, "tmux")
	path := bin + string(os.PathListSeparator) + filepath.Join(bin, "absent")
	for _, tc := range []struct {
		name, path, want string
		mode             os.FileMode
		err              error
	}{
		{name: "absent", path: path, err: exec.ErrNotFound, want: "ENOENT"},
		{name: "existing non-executable", path: path, mode: 0600, err: exec.ErrNotFound, want: "EACCES"},
		{name: "executable appeared after lookup", path: path, mode: 0700, err: exec.ErrNotFound},
		{name: "relative path refusal", path: ".", err: exec.ErrDot},
		{name: "relative candidate", path: ".", err: exec.ErrNotFound},
		{name: "empty path", err: exec.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.mode != 0 {
				if err := os.WriteFile(tool, nil, tc.mode); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := os.Remove(tool); err != nil {
						t.Error(err)
					}
				})
			}
			if got := directCheckTmuxLookupErrno(tc.path, tc.err); got != tc.want {
				t.Fatalf("lookup errno = %q, want %q", got, tc.want)
			}
		})
	}
}

// The fake tmux records the one permitted read and never starts a server.
func TestDirectCheckDefaultLookupMatchesNative(t *testing.T) {
	binary := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if binary.err != nil {
		t.Fatal(binary.err)
	}
	for _, arm := range []struct{ name, executable string }{
		{"go", binary.path}, {"native", os.Getenv("TMT_GO_PARITY_NATIVE")},
	} {
		t.Run(arm.name, func(t *testing.T) {
			if arm.executable == "" || arm.name == "native" && !flavor.NativeCompatible {
				t.Skip("native oracle not configured")
			}
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			bin := filepath.Join(world, "bin")
			if err := os.Mkdir(bin, 0700); err != nil {
				t.Fatal(err)
			}
			const stub = `#!/bin/sh
case "$#:$1:$2:$3:$4:$5:$6" in
  '6:-u:display-message:-p:-t:%4:#{pane_id}'|6:-u:display-message:-p:-t:%4:*socket_path*pane_id*)
    printf 'lookup\n' >> lookup
    exit 1
    ;;
esac
printf 'unexpected\n' >> lookup
exit 97
`
			if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(stub), 0700); err != nil {
				t.Fatal(err)
			}
			goRoot := storagetest.Seed(t, filepath.Join(world, "go-state"))
			nativeRoot := filepath.Join(world, "native-state")
			if arm.name == "go" && flavor.NativeCompatible {
				nativeRoot = goRoot.Dir
			}
			result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
				Path: arm.executable, Dir: world, Args: []string{"check", "%4", "--json"},
				Env:     []string{"HOME=" + world, "PATH=" + bin, "TMT_HOME=" + nativeRoot, "TMT_GO_HOME=" + goRoot.Dir},
				Timeout: 8 * time.Second, MaxOut: 4096, MaxStderr: 4096,
			})
			const want = `{"error":{"code":"PANE_NOT_FOUND","message":"Pane target '%4' was not found."}}` + "\n"
			if err != nil || result.Truncated || result.ExitCode != 3 || string(result.Stdout) != want || len(result.Stderr) != 0 {
				t.Fatalf("default lookup = %d %q %q (%v), want %q", result.ExitCode, result.Stdout, result.Stderr, err, want)
			}
			calls, err := os.ReadFile(filepath.Join(world, "lookup"))
			if err != nil || string(calls) != "lookup\n" {
				t.Fatalf("default lookup calls = %q (%v), want one read-only lookup", calls, err)
			}
		})
	}
}

func TestDirectCheckPATHLookupMatchesNative(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Fatal("the private PATH permission fixture requires a non-root effective UID")
	}
	binary := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if binary.err != nil {
		t.Fatal(binary.err)
	}
	for _, tc := range []struct {
		name, errno string
		blocked     bool
	}{
		{name: "missing", errno: "ENOENT"},
		{name: "not executable", errno: "EACCES", blocked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, implementation := range []struct{ name, path string }{
				{"Go", binary.path}, {"Rust", os.Getenv("TMT_GO_PARITY_NATIVE")},
			} {
				t.Run(implementation.name, func(t *testing.T) {
					if implementation.path == "" {
						t.Skip("native oracle not configured")
					}
					world, err := filepath.EvalSymlinks(t.TempDir())
					if err != nil {
						t.Fatal(err)
					}
					bin := filepath.Join(world, "bin")
					if err := os.Mkdir(bin, 0700); err != nil {
						t.Fatal(err)
					}
					if tc.blocked {
						script := "#!/bin/sh\nprintf '%s\\n' \"$*\" > unexpected-tmux\n"
						if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0600); err != nil {
							t.Fatal(err)
						}
					}
					socket := filepath.Join(world, "no-server.sock")
					host, err := invoke.IsTmuxTestHostSocket(os.Getenv(invoke.TmuxGuardEnv), socket)
					if err != nil || host || socket == tmuxtest.HostDefaultSocket() {
						t.Fatalf("fixture must name a private non-host socket: %v", err)
					}
					goRoot := storagetest.Seed(t, filepath.Join(world, "go-state"))
					// Nativecompat Go selects TMT_HOME, while isolated Go
					// selects TMT_GO_HOME and requires disjoint roots.
					nativeRoot := filepath.Join(world, "native-state")
					if implementation.name == "Go" && flavor.NativeCompatible {
						nativeRoot = goRoot.Dir
					}
					result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
						Path: implementation.path, Dir: world, Args: []string{"check", "%4", "--json"},
						Env: []string{"HOME=" + world, "XDG_CONFIG_HOME=" + filepath.Join(world, "config"),
							"TMT_HOME=" + nativeRoot, "TMT_GO_HOME=" + goRoot.Dir,
							"PATH=" + bin, "TMUX=" + socket + ",42,0", "TMUX_PANE=%4"},
						Timeout: 8 * time.Second, MaxOut: 4096, MaxStderr: 4096,
					})
					want := `{"error":{"code":"RECONCILIATION_FAILED","message":"Could not execute tmux operation (` + tc.errno + `)."}}` + "\n"
					if err != nil || result.Truncated || result.ExitCode != 1 || string(result.Stdout) != want || len(result.Stderr) != 0 {
						t.Fatalf("lookup = %d %q %q (%v), want %q", result.ExitCode, result.Stdout, result.Stderr, err, want)
					}
					for _, path := range []string{socket, filepath.Join(world, "unexpected-tmux")} {
						if _, err := os.Lstat(path); !os.IsNotExist(err) {
							t.Fatalf("lookup touched %s: %v", path, err)
						}
					}
				})
			}
		})
	}
}

func TestDirectCheckReportsSpawnPermissionErrno(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Fatal("the private executable permission fixture requires a non-root effective UID")
	}
	const pane = "%4"
	root := t.TempDir()
	executable := filepath.Join(root, "denied")
	if err := os.WriteFile(executable, []byte("fixture"), 0000); err != nil {
		t.Fatal(err)
	}
	file, denied := os.Open(executable)
	if file != nil {
		_ = file.Close()
	}
	if !errors.Is(denied, os.ErrPermission) {
		t.Fatalf("private fixture did not produce a permission denial: %v", denied)
	}

	socket := filepath.Join(root, "synthetic.sock")
	calls := 0
	client := tmux.Client{Path: executable, Process: checkPaneLookupRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		calls++
		if spec.Path != executable {
			t.Fatalf("unexpected executable: %s", spec.Path)
		}
		return ports.Bounded{}, errors.Join(process.ErrChildNotStarted, denied)
	})}
	app := application{
		tmux: func() (tmux.Client, error) { return client, nil },
		caller: callerSelector{lookup: func(key string) (string, bool) {
			switch key {
			case "TMUX":
				return socket + ",42,0", true
			case "TMUX_PANE":
				return pane, true
			default:
				return "", false
			}
		}},
		live: liveTalkHost{capture: func(context.Context, ports.PaneRef, ports.CaptureOpts) (ports.Screen, error) {
			t.Fatal("spawn refusal reached capture")
			return ports.Screen{}, nil
		}},
	}
	report := app.checkDirect(t.Context(), home.Root{}, pane, 2, nil)
	var stdout, stderr bytes.Buffer
	const want = `{"error":{"code":"RECONCILIATION_FAILED","message":"Could not execute tmux operation (EACCES)."}}` + "\n"
	if status := publish(&stdout, &stderr, report, true); status != 1 || stdout.String() != want || stderr.Len() != 0 {
		t.Fatalf("JSON: status=%d stdout=%q stderr=%q", status, &stdout, &stderr)
	}
	stdout.Reset()
	if status := publish(&stdout, &stderr, report, false); status != 1 || stdout.Len() != 0 ||
		stderr.String() != "error: Could not execute tmux operation (EACCES)\n" || calls != 1 {
		t.Fatalf("human: status=%d stdout=%q stderr=%q lookups=%d", status, &stdout, &stderr, calls)
	}
}

func TestDirectCheckReportsPermissionDeniedOnPrivateSocket(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Fatal("the private socket permission fixture requires a non-root effective UID")
	}
	dir, err := os.MkdirTemp("/tmp", "tmt-check-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	socket := filepath.Join(dir, "s")
	if err := invoke.CheckTmuxTestObservedSocket(socket, tmuxtest.GuardEnv()); err != nil {
		t.Fatalf("fixture socket must be private: %v", err)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.Chmod(socket, 0000); err != nil {
		t.Fatal(err)
	}
	before, err := os.Lstat(socket)
	if err != nil {
		t.Fatal(err)
	}

	const target = "%4"
	lookups := 0
	defaultLookup := false
	client := tmux.Client{Path: filepath.Join(dir, "fake-tmux"),
		Process: checkPaneLookupRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
			lookups++
			want := []string{"-u"}
			if !defaultLookup {
				want = append(want, "-S", socket)
			}
			want = append(want, "display-message", "-p", "-t", target)
			if len(spec.Args) != len(want)+1 || !slices.Equal(spec.Args[:len(want)], want) {
				t.Fatalf("unexpected pane lookup: %+v", spec)
			}
			return ports.Bounded{ExitCode: 1, Stderr: []byte("error connecting to " + socket + " (Zugriff verweigert)\n")}, nil
		}),
	}
	app := application{
		tmux: func() (tmux.Client, error) { return client, nil },
		caller: callerSelector{lookup: func(key string) (string, bool) {
			switch key {
			case "TMUX":
				return socket + ",42,0", true
			case "TMUX_PANE":
				return target, true
			default:
				return "", false
			}
		}},
		live: liveTalkHost{capture: func(context.Context, ports.PaneRef, ports.CaptureOpts) (ports.Screen, error) {
			t.Fatal("permission failure reached capture")
			return ports.Screen{}, nil
		}},
	}
	report := app.checkDirect(t.Context(), home.Root{}, target, 2, nil)
	const message = "TMT cannot access the tmux socket. An agent sandbox may be blocking it: rerun this same command with the provider's escalation, or allow the socket. No pane input occurred"
	var stdout, stderr bytes.Buffer
	if status := publish(&stdout, &stderr, report, true); status != 1 ||
		stdout.String() != `{"error":{"code":"TMUX_PERMISSION_DENIED","message":"`+message+`."}}`+"\n" || stderr.Len() != 0 {
		t.Fatalf("JSON: status=%d stdout=%q stderr=%q", status, &stdout, &stderr)
	}
	stdout.Reset()
	if status := publish(&stdout, &stderr, report, false); status != 1 ||
		stderr.String() != "error: "+message+"\n" || stdout.Len() != 0 || lookups != 1 {
		t.Fatalf("human: status=%d stdout=%q stderr=%q lookups=%d", status, &stdout, &stderr, lookups)
	}
	assertDenial := func(report output.Report) {
		t.Helper()
		out, ok := report.(*output.Failure)
		if !ok || out == nil || out.Code != "TMUX_PERMISSION_DENIED" || out.Status != 1 {
			t.Fatalf("socket denial = %+v", report)
		}
	}
	nameCaller := bindingCLI{lookup: app.caller.lookup, discover: client.DiscoverCaller}
	_, failure := nameCaller.callerClaim(t.Context())
	assertDenial(failure)
	defaultLookup = true
	app.caller.lookup = func(string) (string, bool) { return "", false }
	assertDenial(app.checkDirect(t.Context(), home.Root{}, target, 2, nil))
	if lookups != 3 {
		t.Fatalf("explicit check, caller claim and default check ran %d pane lookups, want 3", lookups)
	}
	if nativeWorkerCutover {
		// Native name checks its caller before inspecting the data root.
		// The complete CLI must prefer the denied socket to the blocked root.
		config := filepath.Join(dir, "config")
		if err := os.WriteFile(config, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\nprintf 'error connecting to %s (Permission denied)\\n' \"$3\" >&2\nexit 1\n"
		if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		t.Setenv("HOME", dir)
		t.Setenv("XDG_CONFIG_HOME", config)
		t.Setenv(flavor.EnvHome, "")
		t.Setenv("TMUX", socket+",42,0")
		t.Setenv("TMUX_PANE", target)
		stdout.Reset()
		stderr.Reset()
		if status := systemApplication().run(t.Context(), []string{"name", "DeniedSocket", "--json"}, &stdout, &stderr); status != 1 ||
			!strings.Contains(stdout.String(), "\"code\":\"TMUX_PERMISSION_DENIED\"") || stderr.Len() != 0 {
			t.Fatalf("name before root inspection: status=%d stdout=%q stderr=%q", status, &stdout, &stderr)
		}
	}
	if after, err := os.Lstat(socket); err != nil || !os.SameFile(before, after) || after.Mode() != before.Mode() {
		t.Fatalf("private socket changed: %+v (%v)", after, err)
	}
}

func TestCheckRejectsMismatchedPinnedNameBeforeProbe(t *testing.T) {
	t.Setenv(flavor.EnvHome, t.TempDir())
	store, me, _ := requestIdentitiesFixture()
	app := application{
		store: callerTestStore{tx: callerTestTx{identityTxFake: identityTxFake{records: store.records}}},
		caller: callerSelector{probe: func(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
			t.Fatal("mismatched pin probed a host")
			return core.EndpointProbe{}, nil
		}},
	}
	assertResponse(t, app, []string{"check", string(me.ID), "--capture-only", "--expect-name", "Old", "--json"}, 5, map[string]any{
		"error": map[string]any{"code": "IDENTITY_CHANGED", "message": "The identity " + string(me.ID) + " is now named 'Worker', not 'Old'."},
	})
}

func TestCheckPinsCaptureToActiveUUIDBeforeHostAccess(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", world)
	t.Setenv(flavor.EnvHome, storagetest.Seed(t, filepath.Join(world, "state")).Dir)
	app := application{
		caller: callerSelector{probe: func(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
			t.Fatal("inactive or changed pin probed a host")
			return core.EndpointProbe{}, nil
		}},
	}
	run := func(status int, args ...string) map[string]any {
		t.Helper()
		var out, diagnostic bytes.Buffer
		if got := app.run(t.Context(), append(args, "--json"), &out, &diagnostic); got != status || diagnostic.Len() != 0 {
			t.Fatalf("%q exit %d, want %d: %s %s", args, got, status, &out, &diagnostic)
		}
		var result map[string]any
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatalf("%q: %v", out.String(), err)
		}
		return result
	}
	original := run(0, "identity", "create", "Alice")
	id := original["identity"].(map[string]any)["id"].(string)
	pin := func(expected string, status int, code, message string) {
		t.Helper()
		assertResponse(t, app, []string{"read", id, "--capture-only", "--expect-name", expected, "--lines=0", "--json"}, status, map[string]any{
			"error": map[string]any{"code": code, "message": message},
		})
	}
	pin("aLiCe", 3, "NAME_NOT_FOUND", "Identity '"+id+"' is not active.")
	run(0, "mv", "Alice", "Reviewer")
	run(0, "identity", "create", "Alice")
	pin("Alice", 5, "IDENTITY_CHANGED", "The identity "+id+" is now named 'Reviewer', not 'Alice'.")
	run(0, "rm", "--force", "Reviewer")
	pin("Reviewer", 5, "IDENTITY_CHANGED", "The identity "+id+" has been retired.")
	missing := "12345678-abcd-4abc-abcd-987654321098"
	assertResponse(t, app, []string{"check", missing, "--capture-only", "--expect-name", "Alice", "--json"}, 3, map[string]any{
		"error": map[string]any{"code": "NAME_NOT_FOUND", "message": "Identity '" + missing + "' was not found."},
	})
}

func TestCheckExplicitLinesStillValidatesConfigBeforeStorage(t *testing.T) {
	world := t.TempDir()
	// HOME stays outside the data root: a root containing HOME/.config/tmt
	// overlaps the native root and is refused.
	t.Setenv("HOME", t.TempDir())
	t.Setenv(flavor.EnvHome, world)
	config := filepath.Join(world, "config.json")
	before := []byte(`{"defaults":{"captureLines":"12junk"}}`)
	if err := os.WriteFile(config, before, 0600); err != nil {
		t.Fatal(err)
	}
	assertResponse(t, application{}, []string{"check", "%14", "--lines=0", "--json"}, 1, map[string]any{
		"error": map[string]any{"code": "CONFIG_ERROR", "message": "Could not read capture settings."},
	})
	if data, err := os.ReadFile(config); err != nil || !bytes.Equal(data, before) {
		t.Fatalf("config = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(world, flavor.DatabaseName)); !os.IsNotExist(err) {
		t.Fatalf("invalid config touched the database: %v", err)
	}
}

func TestDirectCheckBoundSelectorMatchesNative(t *testing.T) {
	launcher := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if launcher.err != nil {
		t.Fatal(launcher.err)
	}
	for _, implementation := range []struct{ name, path string }{
		{"Go", launcher.path}, {"Rust", os.Getenv("TMT_GO_PARITY_NATIVE")},
	} {
		t.Run(implementation.name, func(t *testing.T) {
			native := implementation.name == "Rust"
			if native && (implementation.path == "" || !flavor.NativeCompatible) {
				t.Skip("nativecompat oracle not configured")
			}
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			root := storagetest.Seed(t, filepath.Join(world, "state"))
			nativeRoot, goRoot := filepath.Join(world, "unused-native"), root.Dir
			if flavor.NativeCompatible {
				nativeRoot, goRoot = root.Dir, filepath.Join(world, "unused-go")
			}
			dir := filepath.Join(world, "bin")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			path := dir + string(os.PathListSeparator) + clitest.ToolPath
			selected, foreign := tmuxtest.Start(t), tmuxtest.Start(t)
			newPane := func(server *tmuxtest.Server) string {
				return strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:",
					"/bin/sh", "-c", `printf 'bound-selector-fixture\n'; read -r ignored`))
			}
			collision, elsewhere := newPane(selected), newPane(foreign)
			if collision != elsewhere {
				t.Fatalf("fixture needs the same pane ID on both servers: %q, %q", collision, elsewhere)
			}
			bound, unbound := newPane(selected), newPane(selected)
			run := func(executable string, server *tmuxtest.Server, caller string, args ...string) ports.Bounded {
				t.Helper()
				pid := strings.TrimSpace(server.Run("display-message", "-p", "-t", caller, "#{pid}"))
				result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
					Path: executable, Args: args, Dir: world, Timeout: 8 * time.Second,
					MaxOut: 16 << 10, MaxStderr: 4096, Env: []string{
						"HOME=" + world, "XDG_CONFIG_HOME=" + filepath.Join(world, "config"),
						"TMT_HOME=" + nativeRoot, "TMT_GO_HOME=" + goRoot, "PATH=" + path,
						"TMUX=" + server.Socket + "," + pid + ",0", "TMUX_PANE=" + caller,
					},
				})
				if err != nil || result.Truncated || result.ExitCode != 0 {
					t.Fatalf("%v exit=%d stdout=%q stderr=%q (%v)", args, result.ExitCode, result.Stdout, result.Stderr, err)
				}
				return result
			}
			run(launcher.path, selected, bound, "add", bound, "Worker", "--save", "--json")
			run(launcher.path, foreign, elsewhere, "add", elsewhere, "Foreign", "--save", "--json")
			db, err := sql.Open("sqlite", "file:"+root.Database+"?mode=rw&_pragma=busy_timeout(5000)")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			execSQL := func(query string) {
				t.Helper()
				if _, err := db.ExecContext(t.Context(), query); err != nil {
					t.Fatal(err)
				}
			}
			verified := func(name string) string {
				t.Helper()
				var value string
				err := db.QueryRowContext(t.Context(), `SELECT COALESCE((
					SELECT b.last_verified_at FROM identities i JOIN bindings b ON b.identity_id=i.id
					WHERE i.canonical_name=? AND i.retired_at_ms IS NULL), 'detached')`, name).Scan(&value)
				if err != nil {
					t.Fatal(err)
				}
				return value
			}
			indexed := strings.TrimSpace(selected.Run("display-message", "-p", "-t", bound, "#{window_index}.#{pane_index}"))
			for _, tc := range []struct {
				name, selector, pane       string
				captureOnly, active, stale bool
			}{
				{name: "exact active", selector: bound, pane: bound, active: true},
				{name: "indexed capture-only", selector: indexed, pane: bound, captureOnly: true, active: true},
				{name: "unbound", selector: unbound, pane: unbound},
				{name: "same pane ID on another server", selector: collision, pane: collision},
				{name: "stale saved marker", selector: bound, pane: bound, stale: true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					execSQL("UPDATE bindings SET last_verified_at='2100'")
					if tc.stale {
						selected.Run("set-option", "-p", "-u", "-t", bound, tmux.AgentOption)
					}
					var screen string
					waitForPrivateFake(t, t.Context(), func() (bool, error) {
						screen = selected.Run("capture-pane", "-p", "-t", tc.pane, "-S", "-1")
						return strings.Contains(screen, "bound-selector-fixture"), nil
					})
					args := []string{"check", tc.selector, "--lines=1", "--json"}
					if tc.captureOnly {
						args = append(args, "--capture-only")
					}
					got := run(implementation.path, selected, bound, args...)
					want := checkReport{Target: tc.selector, Pane: tc.pane, Lines: 1, Output: screen}
					if tc.active {
						want.Identity = &output.TargetIdentity{Name: "Worker", CanonicalName: "worker"}
					}
					expected, err := json.Marshal(want)
					if err != nil {
						t.Fatal(err)
					}
					if !bytes.Equal(got.Stdout, append(expected, '\n')) || len(got.Stderr) != 0 {
						t.Fatalf("capture=%q stderr=%q, want %q", got.Stdout, got.Stderr, expected)
					}
					if value := verified("worker"); tc.active {
						if value == "2100" || value == "detached" {
							t.Errorf("active binding was not touched: %s", value)
						}
					} else if tc.stale {
						if value != "detached" {
							t.Errorf("stale binding was not detached: %s", value)
						}
						var saved int
						if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM identities WHERE canonical_name='worker' AND retired_at_ms IS NULL").Scan(&saved); err != nil || saved != 1 {
							t.Errorf("stale binding lost the saved identity: %d (%v)", saved, err)
						}
					} else if value != "2100" {
						t.Errorf("worker binding changed: %s", value)
					}
					if value := verified("foreign"); value != "2100" {
						t.Errorf("foreign binding changed: %s", value)
					}
				})
			}
		})
	}
}

func TestOrdinaryCheckDeliversDueChecklistOnceBeforeCapture(t *testing.T) {
	for _, tc := range []struct {
		name string
		checkDigestFixture
	}{
		{name: "unmanaged"},
		{name: "preferred basic", checkDigestFixture: checkDigestFixture{preferred: core.DriverGemini}},
		{name: "preferred per-launch without owner", checkDigestFixture: checkDigestFixture{preferred: "pi"}},
		{name: "preferred installed hooks", checkDigestFixture: checkDigestFixture{preferred: core.DriverClaude, expectHeld: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("go", func(t *testing.T) { verifyCheckDigest(t, "", tc.checkDigestFixture) })
			if executable := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && executable != "" {
				t.Run("native", func(t *testing.T) { verifyCheckDigest(t, executable, tc.checkDigestFixture) })
			}
		})
	}
}

func TestDirectCheckBoundSelectorDigestMatchesNative(t *testing.T) {
	fixture := checkDigestFixture{direct: true}
	t.Run("go", func(t *testing.T) { verifyCheckDigest(t, "", fixture) })
	if executable := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && executable != "" {
		t.Run("native", func(t *testing.T) { verifyCheckDigest(t, executable, fixture) })
	}
}

func TestCheckRememberedTmuxPiDigestMatchesNative(t *testing.T) {
	fixture := checkDigestFixture{rememberedPi: true}
	t.Run("go", func(t *testing.T) { verifyCheckDigest(t, "", fixture) })
	if executable := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && executable != "" {
		t.Run("native", func(t *testing.T) { verifyCheckDigest(t, executable, fixture) })
	}
}

type checkDigestFixture struct {
	direct, rememberedPi bool
	preferred            core.DriverName
	expectHeld           bool
}

func verifyCheckDigest(t *testing.T, native string, fixture checkDigestFixture) {
	t.Helper()
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	t.Setenv("HOME", world)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	t.Setenv(flavor.EnvHome, root.Dir)
	if err := os.WriteFile(root.Config, []byte(`{"defaults":{"pasteEnterDelayMs":0}}`), 0600); err != nil {
		t.Fatal(err)
	}
	received := filepath.Join(world, "received")
	pane := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:",
		"/bin/sh", "-c", `printf 'check-recipient-ready\n'; exec /bin/cat >"$1"`, "digest-fixture", received))
	server.Run("set-option", "-w", "-t", pane, "pane-border-status", "top")
	serverPID := strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pid}"))
	app := systemApplication()
	app.caller.lookup = func(key string) (string, bool) {
		switch key {
		case "TMUX":
			return server.Socket + "," + serverPID + ",0", true
		case "TMUX_PANE":
			return pane, true
		}
		return "", false
	}

	run := func(args ...string) map[string]any {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if native != "" && args[0] == "check" {
			cmd := exec.CommandContext(t.Context(), native, append(args, "--json")...)
			tmuxPath, err := exec.LookPath("tmux")
			if err != nil {
				t.Fatal(err)
			}
			cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+world,
				"XDG_CONFIG_HOME="+filepath.Join(world, "config"), "TMT_HOME="+root.Dir,
				"PATH="+filepath.Dir(tmuxPath)+":/usr/bin:/bin")
			if fixture.direct {
				cmd.Env = append(cmd.Env, "TMUX="+server.Socket+","+serverPID+",0", "TMUX_PANE="+pane)
			}
			cmd.Dir, cmd.Stdout, cmd.Stderr = world, &stdout, &stderr
			if err := clitest.Run(cmd); err != nil || stderr.Len() != 0 {
				t.Fatalf("native %q: %v, stdout %s, stderr %s", args, err, &stdout, &stderr)
			}
		} else if status := app.run(t.Context(), append(args, "--json"), &stdout, &stderr); status != 0 || stderr.Len() != 0 {
			t.Fatalf("%q exit %d, stdout %s, stderr %s", args, status, &stdout, &stderr)
		}
		var doc map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	run("identity", "create", "Worker")
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_, _, sender := requestIdentitiesFixture()
	now := uint64(time.Now().UnixMilli())
	var worker *core.Identity
	err = store.Write(t.Context(), func(tx ports.StoreTx) error {
		var err error
		worker, err = tx.Identities().FindByCanonicalName("worker")
		if err != nil {
			return err
		}
		return tx.Identities().Insert(*sender, now)
	})
	if err != nil || worker == nil {
		t.Fatalf("identity setup: %+v %v", worker, err)
	}
	if _, err := store.WritePolicy(t.Context(), core.DigestPolicyWrite{
		IdentityID: worker.ID, OwnerID: sender.ID, SetterID: sender.ID, NowMs: now, UntilMs: now + 60_000,
	}); err != nil {
		t.Fatal(err)
	}
	// Retain the incoming item while the worker is unbound. Then bind it
	// to a pane without managed activity to exercise native ordinary delivery.
	input := core.PrepareRequest{
		RequestID: "req_a14a3d7c-c2aa-4c6a-a912-a90ffb79f72e", AttemptID: "a_req_a14a3d7c-c2aa-4c6a-a912-a90ffb79f72e",
		Kind: core.RequestKindRequest, Origin: core.RequestOriginAutomation,
		Originator: core.Originator{Kind: core.OriginatorUnknown}, Recipient: &worker.ID,
		Route: core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &worker.ID}, Message: "exact retained check prompt",
		ExpiresAtMs: now + 120_000, RetentionDays: 1,
		DeliveryPolicy: &core.RequestDeliveryPolicy{Kind: core.DigestKindReview, Mode: core.RequestDeliveryRequest, Automatic: true},
	}
	held, err := storage.NewRequestService(store, wallClock{}).Enqueue(t.Context(), input)
	if err != nil || held.DigestUntilMs == nil {
		t.Fatalf("retained request: %+v %v", held, err)
	}
	if due, err := store.MarkDue(t.Context(), core.DigestDueQuery{IdentityID: worker.ID, NowMs: now}); err != nil || due.HeldCount != 1 {
		t.Fatalf("mark due: %+v %v", due, err)
	}
	run("name", "Worker", "-s")
	if fixture.preferred != "" {
		db, err := sql.Open("sqlite", root.Database)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.ExecContext(t.Context(), `INSERT INTO identity_session_preferences(identity_id,preferred_harness)
			VALUES (?,?)`, worker.ID, fixture.preferred); err != nil {
			t.Fatal(err)
		}
	}
	if fixture.rememberedPi {
		pid, err := strconv.Atoi(strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pane_pid}")))
		if err != nil {
			t.Fatal(err)
		}
		seen, err := (runtime.Observer{Process: process.Runner{}}).Observe(t.Context(), pid)
		if err != nil || seen.State != runtime.Alive {
			t.Fatalf("private pane process = %+v, %v", seen, err)
		}
		db, err := sql.Open("sqlite", root.Database)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		seedCheckIdleActivity(t, t.Context(), db, string(worker.ID), "pi", seen.Incarnation, seen.Incarnation)
	}
	history := func() core.DigestHistoryPage {
		t.Helper()
		page, err := store.ReadHistory(t.Context(), core.DigestChecklistQuery{IdentityID: worker.ID, NowMs: uint64(time.Now().UnixMilli()), Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	target := "Worker"
	if fixture.direct {
		target = pane
	}
	captured := run("check", target, "--capture-only")
	if fixture.direct {
		want := map[string]any{"name": "Worker", "canonicalName": "worker"}
		if identity := captured["identity"]; !reflect.DeepEqual(identity, want) {
			t.Fatalf("capture-only identity = %v, want %v", identity, want)
		}
	}
	before, err := os.ReadFile(received)
	if err != nil || len(before) != 0 || len(history().Checklists) != 0 {
		t.Fatalf("capture-only delivered input: %q %v", before, err)
	}
	for i := range 2 {
		doc := run("check", target)
		_, ok := doc["output"].(string)
		if doc["pane"] != pane || doc["target"] != target || !ok {
			t.Fatalf("ordinary check lost capture output: %v", doc)
		}
		if !fixture.expectHeld && i == 0 {
			first := history()
			if len(first.Checklists) != 1 || first.Checklists[0].Outcome != core.DigestStateDelivered {
				t.Fatalf("first check did not complete delivery: %+v", first)
			}
		}
	}
	page := history()
	if fixture.expectHeld {
		input, readErr := os.ReadFile(received)
		policies, err := store.ReadPolicies(t.Context(), core.DigestIdentityQuery{
			IdentityIDs: []core.IdentityID{worker.ID}, NowMs: uint64(time.Now().UnixMilli()),
		})
		if readErr != nil || len(input) != 0 || len(page.Checklists) != 0 ||
			err != nil || len(policies) != 1 || policies[0].HeldCount != 1 {
			t.Fatalf("ineligible check changed held work: input=%q (%v), history=%+v, policies=%+v (%v)",
				input, readErr, page, policies, err)
		}
		return
	}
	if len(page.Checklists) != 1 || page.Checklists[0].Summary != nil ||
		page.Checklists[0].Outcome != core.DigestStateDelivered {
		t.Fatalf("expected one delivered full checklist: %+v", page)
	}
	waitForPrivateFake(t, t.Context(), func() (bool, error) {
		data, err := os.ReadFile(received)
		return bytes.Count(data, []byte(input.Message)) == 1 && bytes.Contains(data, []byte(input.RequestID)), err
	})
}
