//go:build darwin || linux

package tmux

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

const focusFixture = "TMT_TEST_PRIVATE_FOCUS"

func TestPrivateFocusAndSwapExactInvokingClient(t *testing.T) {
	server := tmuxtest.Start(t)
	script, err := exec.LookPath("script")
	if err != nil {
		t.Skip("script is required to provide an isolated terminal client")
	}
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	testPath, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	result := filepath.Join(t.TempDir(), "focus-result")
	caller := strings.TrimSpace(server.Run("display-message", "-p", "-t", "=t:", "#{pane_id}"))
	neighbour := strings.TrimSpace(server.Run("split-window", "-h", "-d", "-P", "-F", "#{pane_id}", "-t", caller))
	target := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "=t:"))
	serverPID := strings.TrimSpace(server.Run("display-message", "-p", "-t", caller, "#{pid}"))

	// The program inside the invoking pane proves its own ancestry, then
	// waits for the second, tmux-attached fixture process to appear.
	args := []string{testPath, "-test.run=^TestPrivateFocusHelper$"}
	env := []string{focusFixture + "=1", "TMT_FOCUS_SOCKET=" + server.Socket,
		"TMT_FOCUS_TMUX=" + tmuxPath, "TMT_FOCUS_PID=" + serverPID, "TMT_FOCUS_CALLER=" + caller,
		"TMT_FOCUS_NEIGHBOUR=" + neighbour, "TMT_FOCUS_TARGET=" + target, "TMT_FOCUS_RESULT=" + result}
	childWords := []string{"env"}
	for _, value := range append(env, args...) {
		childWords = append(childWords, fixtureShellWord(value))
	}
	server.Run("respawn-pane", "-k", "-t", caller, strings.Join(childWords, " "))

	ctx, cancel := context.WithTimeout(t.Context(), 18*time.Second)
	defer cancel()
	clientArgs := []string{tmuxPath, "-u", "-S", server.Socket, "attach-session", "-t", "=t:"}
	envForClient := append(tmuxtest.Env(), "TERM=xterm-256color")
	if err := tmuxtest.CheckCommand(clientArgs[1:], envForClient); err != nil {
		t.Fatal(err)
	}
	var client *exec.Cmd
	if goruntime.GOOS == "darwin" {
		client = exec.CommandContext(ctx, script, append([]string{"-q", "/dev/null"}, clientArgs...)...)
	} else {
		for i, arg := range clientArgs {
			clientArgs[i] = fixtureShellWord(arg)
		}
		client = exec.CommandContext(ctx, script, "-q", "-c", strings.Join(clientArgs, " "), "/dev/null")
	}
	client.Env = envForClient
	input, err := client.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	client.Stdout, client.Stderr = io.Discard, io.Discard
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		_ = client.Wait()
	}()

	timer := time.NewTicker(25 * time.Millisecond)
	defer timer.Stop()
	for {
		got, err := os.ReadFile(result)
		if err == nil {
			if string(got) != "ok" {
				t.Fatal(string(got))
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("focus helper did not finish: %s", server.Run("capture-pane", "-p", "-t", caller))
		case <-timer.C:
		}
	}
}

type tracingFocusRunner struct {
	process.Runner
	before func(ports.ProcessSpec)
}

func (r tracingFocusRunner) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	r.before(spec)
	return r.Runner.Run(ctx, spec)
}

func TestPrivateFocusHelper(t *testing.T) {
	if os.Getenv(focusFixture) != "1" {
		return
	}
	socket := os.Getenv("TMT_FOCUS_SOCKET")
	if !filepath.IsAbs(socket) || filepath.Base(socket) != "s" ||
		!strings.HasPrefix(filepath.Base(filepath.Dir(socket)), "tmtgo-tmux-") ||
		filepath.Clean(socket) == filepath.Clean(tmuxtest.HostDefaultSocket()) {
		t.Fatal("focus fixture requires its private tmuxtest socket")
	}
	result := os.Getenv("TMT_FOCUS_RESULT")
	run := func() error {
		pid, err := strconv.ParseUint(os.Getenv("TMT_FOCUS_PID"), 10, 31)
		if err != nil {
			return err
		}
		c := Client{Path: os.Getenv("TMT_FOCUS_TMUX"), Process: process.Runner{}}
		claim := TmuxCaller{Socket: socket, ServerPID: pid, PaneID: os.Getenv("TMT_FOCUS_CALLER")}
		want, neighbour := os.Getenv("TMT_FOCUS_TARGET"), os.Getenv("TMT_FOCUS_NEIGHBOUR")
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		defer cancel()
		var client ClientView
		tick := time.NewTicker(30 * time.Millisecond)
		defer tick.Stop()
		for {
			client, err = c.InvokerClient(ctx, claim)
			if err == nil {
				break
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("invoker proof: %w", err)
			case <-tick.C:
			}
		}
		keyJob := TmuxCaller{Socket: claim.Socket, ServerPID: claim.ServerPID, SessionID: client.SessionID}
		if view, err := c.InvokerClient(ctx, keyJob); err != nil || view != client {
			return fmt.Errorf("pane-less key job = %+v, %v", view, err)
		}
		readPane := func(id string) (PaneSnapshot, error) {
			panes, err := c.Discover(ctx, claim.Socket, id)
			if err != nil || len(panes.Candidates) != 1 {
				return PaneSnapshot{}, fmt.Errorf("pane %s: %v", id, err)
			}
			return panes.Candidates[0], nil
		}
		target, err := readPane(want)
		if err != nil {
			return err
		}
		stale := target
		stale.Process.StartIdentity = "ps-v1:Sat Jan 1 00:00:00 2000"
		if _, err := c.SwapInto(ctx, claim, client, stale, SwapRight); !errors.Is(err, ErrFocusChanged) {
			return fmt.Errorf("stale swap = %v", err)
		}
		beside, err := readPane(neighbour)
		if err != nil {
			return err
		}
		var mutations []string
		c.Process = tracingFocusRunner{before: func(spec ports.ProcessSpec) {
			if spec.Path == c.Path {
				for _, arg := range spec.Args[3:] {
					if strings.HasPrefix(arg, "swap-pane") || strings.HasPrefix(arg, "select-") ||
						strings.HasPrefix(arg, "switch-client") || strings.HasPrefix(arg, "kill-") {
						mutations = append(mutations, arg)
					}
				}
			}
		}}
		after, err := c.SwapInto(ctx, claim, client, target, SwapRight)
		if err != nil || after != (SwapResult{View: client, Target: want, Neighbour: neighbour}) {
			return fmt.Errorf("swap did not report its exact participating panes: %+v, %v", after, err)
		}
		exactSwap := "swap-pane -d -s " + want + " -t " + neighbour
		if len(mutations) != 1 || mutations[0] != exactSwap {
			return fmt.Errorf("swap actions = %v, want %q", mutations, exactSwap)
		}
		swapped, err := readPane(neighbour)
		if err != nil || swapped.WindowID != target.WindowID || swapped.PaneIndex != target.PaneIndex {
			return fmt.Errorf("neighbour did not move to expected location: %+v, %v", swapped, err)
		}
		moved, err := readPane(want)
		if err != nil || moved.WindowID != beside.WindowID || moved.PaneIndex != beside.PaneIndex {
			return fmt.Errorf("target did not move to expected location: %+v, %v", moved, err)
		}
		already, err := c.SwapInto(ctx, claim, client, moved, SwapRight)
		if err != nil || already != (SwapResult{View: client, Target: want, Neighbour: want, Already: true}) ||
			len(mutations) != 1 {
			return fmt.Errorf("already beside = %+v, %v; swap actions = %v", already, err, mutations)
		}
		unchanged, err := readPane(want)
		if err != nil || !samePaneSnapshot(unchanged, moved) || unchanged.PaneIndex != moved.PaneIndex {
			return fmt.Errorf("already-beside changed the target: %+v, %v", unchanged, err)
		}
		before, err := c.FocusPane(ctx, claim, swapped.Pane.PaneID)
		if err != nil || before != client {
			return fmt.Errorf("focus previous view = %+v, %v", before, err)
		}
		// Observe the result in the fixture, not in the command under test.
		view, err := c.InvokerClient(ctx, claim)
		if err != nil || view.PaneID != neighbour || view.Process != client.Process {
			return fmt.Errorf("focused view = %+v, %v", view, err)
		}
		return nil
	}
	data := "ok"
	if err := run(); err != nil {
		data = err.Error()
	}
	pending := result + ".pending"
	if err := os.WriteFile(pending, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(pending, result); err != nil {
		t.Fatal(err)
	}
}

// Port of native a_key_binding_job_without_a_pane_uses_the_session_in_tmux,
// including control-mode clients and selection by activity within the session.
func TestKeyBindingJobUsesTheSessionInTmux(t *testing.T) {
	const socket = "/tmp/unit-only-socket"
	const other = "/dev/ttys001\t/dev/ttys001\t11\t$2\t@1\t%7\t" + socket + "\t100\t90\t0\n"
	const wanted = "/dev/ttys002\t/dev/ttys002\t12\t$9\t@2\t%4\t" + socket + "\t100\t10\t0\n"
	const second = "/dev/ttys003\t/dev/ttys003\t13\t$9\t@2\t%4\t" + socket + "\t100\t20\t0\n"
	const control = "client-14\t\t14\t$9\t@2\t%4\t" + socket + "\t100\t30\t1\n"
	const wrongControlPID = "client-15\t\t14\t$9\t@2\t%4\t" + socket + "\t100\t30\t1\n"
	const missingTTY = "client-14\t\t14\t$9\t@2\t%4\t" + socket + "\t100\t30\t0\n"
	for _, tc := range []struct {
		name, session, rows string
		serverPID           uint64
		tmuxCalls           int
		want                string
	}{
		{"unique selected session", "$9", other + wanted, 100, 1, "/dev/ttys002"},
		{"missing session claim", "", other + wanted, 100, 0, ""},
		{"no client in session", "$9", other, 100, 1, ""},
		{"most recent client in session", "$9", other + wanted + second, 100, 1, "/dev/ttys003"},
		{"piped control client", "$9", other + control, 100, 1, "client-14"},
		{"wrong control client pid", "$9", wrongControlPID, 100, 1, ""},
		{"tty missing from non-control client", "$9", missingTTY, 100, 1, ""},
		{"plain focus uses the session despite a stale server pid", "$9", other + wanted, 101, 1, "/dev/ttys002"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var tmuxCalls, psCalls int
			c := Client{Path: "/unit/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if spec.Path == "/bin/ps" {
					psCalls++
					return ports.Bounded{Stdout: []byte("Sat Jan 1 00:00:00 2000 S\n")}, nil
				}
				tmuxCalls++
				if len(spec.Args) < 4 || spec.Args[1] != "-S" || spec.Args[2] != socket || spec.Args[3] != "list-clients" {
					t.Fatalf("key job attempted a different tmux command: %v", spec.Args)
				}
				return ports.Bounded{Stdout: []byte(tc.rows)}, nil
			})}
			view, err := c.InvokerClient(t.Context(), TmuxCaller{Socket: socket, ServerPID: tc.serverPID, SessionID: tc.session})
			if tc.want != "" {
				if err != nil || view.Name != tc.want || view.PaneID != "%4" || psCalls != 1 {
					t.Fatalf("key job view = %+v, %v, process calls %d", view, err, psCalls)
				}
			} else if !errors.Is(err, ErrInvokerClient) || psCalls != 0 {
				t.Fatalf("key job refusal = %+v, %v, process calls %d", view, err, psCalls)
			}
			if tmuxCalls != tc.tmuxCalls {
				t.Fatalf("tmux calls = %d, want %d", tmuxCalls, tc.tmuxCalls)
			}
		})
	}
	t.Run("swap rejects a stale server PID", func(t *testing.T) {
		client := Client{Path: "/unit/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
			if spec.Args[3] != "list-clients" {
				t.Fatalf("unexpected swap client command: %v", spec.Args)
			}
			return ports.Bounded{Stdout: []byte(wanted)}, nil
		})}
		if _, err := client.SwapInvokerClient(t.Context(), TmuxCaller{Socket: socket, ServerPID: 101, SessionID: "$9"}); !errors.Is(err, ErrInvokerClient) {
			t.Fatalf("swap selected a client despite the stale server PID: %v", err)
		}
	})
}

func TestFocusSelectsTheMostRecentViewerAndDoesNotReread(t *testing.T) {
	const socket = "/tmp/unit-only-socket"
	const target = "%9"
	pid := strconv.Itoa(os.Getpid())
	commands := [][]string{
		{"display-message", "-p", "-t", target, "#{pane_id}"},
		{"display-message", "-p", "-t", "%1", "#{session_id}"},
		{"list-clients", "-F"},
		{"switch-client", "-c", "/dev/ttys002", "-t", target, ";", "select-window", "-t", target, ";", "select-pane", "-t", target},
	}
	calls := 0
	client := Client{Path: "/unit/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		if spec.Path == "/bin/ps" {
			return ports.Bounded{Stdout: []byte("Sat Jan 1 00:00:00 2000 S\n")}, nil
		}
		if calls >= len(commands) || len(spec.Args) < 4 || !slices.Equal(spec.Args[:3], []string{"-u", "-S", socket}) {
			t.Fatalf("unexpected tmux command %q", spec.Args)
		}
		args := spec.Args[3:]
		want := commands[calls]
		if calls == 2 {
			if len(args) != len(want)+1 {
				t.Fatalf("list-clients args = %q", args)
			}
			args = args[:2]
		}
		if !slices.Equal(args, want) {
			t.Fatalf("command %d = %q, want %q", calls, args, want)
		}
		calls++
		switch calls {
		case 1:
			return ports.Bounded{Stdout: []byte(target + "\n")}, nil
		case 2:
			return ports.Bounded{Stdout: []byte("$1\n")}, nil
		case 3:
			var rows strings.Builder
			for _, name := range []string{"/dev/ttys001", "/dev/ttys002"} {
				rows.WriteString(strings.Join([]string{name, name, pid, "$1", "@1", "%1", socket, "100", "20", "0"}, "\t") + "\n")
			}
			return ports.Bounded{Stdout: []byte(rows.String())}, nil
		default:
			return ports.Bounded{}, nil
		}
	})}
	view, err := client.FocusPane(t.Context(), TmuxCaller{Socket: socket, PaneID: "%1", ServerPID: 99}, target)
	if err != nil || view.Name != "/dev/ttys002" || view.PaneID != "%1" || calls != len(commands) {
		t.Fatalf("previous view=%+v, calls=%d, err=%v", view, calls, err)
	}
}

func fixtureShellWord(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

// This exercises client selection using fixed evidence and never executes tmux.
func TestInvokerClientSelectsMostRecentSessionViewer(t *testing.T) {
	const executable = "/fixture/tmux"
	socket := filepath.Join(t.TempDir(), "fixture.sock")
	pid, serverPID := os.Getpid(), os.Getppid()
	c := Client{Path: executable, Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		if spec.Path == "/bin/ps" {
			const start = "Sat Dec  6 01:02:03 2025 S\n"
			switch {
			case strings.Join(spec.Args, " ") == "-A -o pid=,ppid=,comm=":
				return ports.Bounded{Stdout: []byte(fmt.Sprintf("%d %d caller\n%d 1 server\n", pid, serverPID, serverPID))}, nil
			case spec.Args[len(spec.Args)-1] == "pid=,lstart=,stat=":
				var output strings.Builder
				for _, id := range strings.Split(spec.Args[1], ",") {
					output.WriteString(id + " " + start)
				}
				return ports.Bounded{Stdout: []byte(output.String())}, nil
			case strings.Join(spec.Args[2:], " ") == "-o lstart= -o stat=":
				return ports.Bounded{Stdout: []byte(start)}, nil
			}
		}
		if spec.Path != executable {
			return ports.Bounded{}, fmt.Errorf("unexpected process query: %s %q", spec.Path, spec.Args)
		}
		if len(spec.Args) < 4 || spec.Args[1] != "-S" || spec.Args[2] != socket {
			t.Fatalf("missing exact private socket: %q", spec.Args)
		}
		switch spec.Args[3] {
		case "display-message":
			if spec.Args[6] == "%2" {
				return ports.Bounded{Stdout: []byte("$7\n")}, nil
			}
			return ports.Bounded{Stdout: []byte("\n")}, nil
		case "list-panes":
			if !strings.Contains(strings.Join(spec.Args, " "), "%2") {
				return ports.Bounded{}, nil
			}
			row := []string{socket, strconv.Itoa(serverPID), "", "123", "%2", strconv.Itoa(pid),
				"", "$7", "board", "@3", "0", "0", "", "sh", "/fixture"}
			return ports.Bounded{Stdout: []byte(strings.Join(row, "\t") + "\n")}, nil
		case "list-clients":
			var output strings.Builder
			for _, row := range []struct{ name, session, pane, activity string }{
				{"old-pane", "$7", "%2", "5"},
				{"latest-pane", "$7", "%5", "20"},
				{"old-fallback", "$8", "%6", "2"},
				{"latest-fallback", "$8", "%7", "50"},
				{"other-session", "$9", "%9", "100"},
			} {
				fields := []string{row.name, "/dev/pts/1", strconv.Itoa(pid), row.session, "@3", row.pane, socket, strconv.Itoa(serverPID)}
				if strings.Contains(spec.Args[len(spec.Args)-1], "client_activity") {
					fields = append(fields, row.activity, "0")
				}
				output.WriteString(strings.Join(fields, "\t") + "\n")
			}
			return ports.Bounded{Stdout: []byte(output.String())}, nil
		default:
			t.Fatalf("unexpected tmux command: %q", spec.Args)
			return ports.Bounded{}, nil
		}
	})}
	for _, tc := range []struct{ name, pane, want string }{
		{"verified_pane_prefers_its_session", "%2", "latest-pane"},
		{"pane_without_session_uses_tmux_session", "%8", "latest-fallback"},
		{"popup_uses_tmux_session", "", "latest-fallback"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			view, err := c.InvokerClient(t.Context(), TmuxCaller{Socket: socket, ServerPID: uint64(serverPID), PaneID: tc.pane, SessionID: "$8"})
			if err != nil || view.Name != tc.want {
				t.Fatalf("invoking client = %q (%v), want %q", view.Name, err, tc.want)
			}
		})
	}
}
