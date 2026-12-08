package tmux

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestResolvePaneUsesTheExplicitPrivateSocket(t *testing.T) {
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	c := Client{Path: path, Process: process.Runner{}}
	id := strings.TrimSpace(server.Run("split-window", "-d", "-t", "=t:0.0", "-P", "-F", "#{pane_id}"))
	t.Setenv("TMUX", "/invalid/ambient/socket,1,0")
	t.Setenv("TMUX_PANE", "%9999")
	want := ports.PaneRef{Server: server.Socket, PaneID: id}
	for _, target := range []string{id, "0.1", "t:0.1"} {
		if got, err := c.ResolvePane(t.Context(), server.Socket, target); err != nil || got != want {
			t.Fatalf("ResolvePane(%q) = %+v, %v, want %+v", target, got, err, want)
		}
	}
	if got, err := c.ResolvePane(t.Context(), server.Socket, "%9999"); err == nil || got != (ports.PaneRef{}) {
		t.Fatalf("missing exact pane resolved: %+v, %v", got, err)
	}
}

func TestResolvePaneRefusesUnusableEvidence(t *testing.T) {
	const socket = "/test/socket"
	for _, output := range []string{"/other/socket\t%1\n", socket + "\t%2\n",
		socket + "\t%1\n" + socket + "\t%3\n", socket + "\t!1\n"} {
		c := Client{Path: "/fixture/tmux", Process: runFunc(func(_ context.Context, _ ports.ProcessSpec) (ports.Bounded, error) {
			return ports.Bounded{Stdout: []byte(output)}, nil
		})}
		if got, err := c.ResolvePane(t.Context(), socket, "%1"); !errors.Is(err, ErrPaneNotFound) || got != (ports.PaneRef{}) {
			t.Errorf("ResolvePane with %q = %+v, %v", output, got, err)
		}
	}
}

func TestResolvePaneReturnsObservedSocketFromDefaultRead(t *testing.T) {
	const socket = "/fixture/private.sock"
	t.Setenv("TMUX_TMPDIR", "/fixture")
	t.Setenv("TMUX", "/other/socket,10,0")
	t.Setenv("TMUX_PANE", "%99")
	calls := 0
	client := Client{Path: "/fixture/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		calls++
		if !slices.Equal(spec.Args, []string{"-u", "display-message", "-p", "-t", "%12", fields("socket_path", "pane_id")}) ||
			spec.MaxOut != 1024 || !slices.Contains(spec.Env, "TMUX_TMPDIR=/fixture") ||
			slices.ContainsFunc(spec.Env, func(entry string) bool {
				return strings.HasPrefix(entry, "TMUX=") || strings.HasPrefix(entry, "TMUX_PANE=")
			}) {
			t.Fatalf("default lookup arguments = %v", spec.Args)
		}
		return ports.Bounded{Stdout: []byte(socket + "\t%12\n")}, nil
	})}
	want := ports.PaneRef{Server: socket, PaneID: "%12"}
	if got, err := client.ResolvePane(t.Context(), "", "%12"); err != nil || got != want || calls != 1 {
		t.Fatalf("default lookup = %+v, %v; calls = %d", got, err, calls)
	}
}

func TestPaneReadsNeverRetryAnExplicitSocketOnDefault(t *testing.T) {
	const socket = "/fixture/specified.sock"
	calls := 0
	client := Client{Path: "/fixture/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		calls++
		if !slices.Equal(spec.Args[:3], []string{"-u", "-S", socket}) {
			t.Fatalf("explicit lookup arguments = %v", spec.Args)
		}
		return ports.Bounded{ExitCode: 1}, nil
	})}
	if _, err := client.ResolvePane(t.Context(), socket, "%12"); err == nil || calls != 1 {
		t.Fatalf("explicit pane lookup error = %v; calls = %d", err, calls)
	}
	if _, err := client.DiscoverCaller(t.Context(), socket, 42, "%12", 0); err == nil || calls != 2 {
		t.Fatalf("explicit caller lookup error = %v; calls = %d", err, calls)
	}
}

func TestPaneLookupSocketPermissionRequiresExactConnectDiagnostic(t *testing.T) {
	const socket = "/fixture/private.sock"
	denied := func(op, path string, status int) error {
		return &commandExit{op: op, status: status, diagnostic: "error connecting to " + path + " (Zugriff verweigert)"}
	}
	for _, tc := range []struct {
		name          string
		err           error
		defaultLookup bool
		confirm       bool
		called        bool
	}{
		{name: "localized connect failure", err: denied("display-message", socket, 1), confirm: true, called: true},
		{name: "default lookup connect failure", err: denied("display-message", socket, 1), defaultLookup: true, confirm: true, called: true},
		{name: "default lookup needs kernel denial", err: denied("display-message", socket, 1), defaultLookup: true, called: true},
		{name: "default lookup refuses relative diagnostic", err: denied("display-message", "private.sock", 1), defaultLookup: true},
		{name: "kernel denial absent", err: denied("display-message", socket, 1), called: true},
		{name: "different socket", err: denied("display-message", "/fixture/foreign.sock", 1)},
		// Native asks socket_permission_denied of whatever command failed
		// (target.rs recipient_failure :171-197): the listing of a recorded
		// server counts, on its recorded socket only.
		{name: "listing of the recorded server", err: denied("list-panes", socket, 1), confirm: true, called: true},
		{name: "listing needs kernel denial", err: denied("list-panes", socket, 1), called: true},
		{name: "listing of another socket", err: denied("list-panes", "/fixture/foreign.sock", 1)},
		{name: "listing with no recorded socket", err: denied("list-panes", socket, 1), defaultLookup: true},
		{name: "different operation", err: denied("capture-pane", socket, 1)},
		{name: "runner deadline", err: &commandFailure{context.DeadlineExceeded}},
		{name: "runtime signal", err: denied("display-message", socket, -1)},
		{name: "bare permission text", err: &commandExit{op: "display-message", status: 1, diagnostic: "Permission denied"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			selected := socket
			if tc.defaultLookup {
				selected = ""
			}
			if got := paneLookupSocketDenied(selected, tc.err, func(path string) bool {
				calls++
				if path != socket {
					t.Fatalf("permission check addressed unexpected socket %q", path)
				}
				return tc.confirm
			}); got != tc.confirm || (calls == 1) != tc.called {
				t.Fatalf("denied = %t, checks = %d, want denied %t and check %t", got, calls, tc.confirm, tc.called)
			}
		})
	}
}

func TestPaneLookupExitedIsNativeAbsentTarget(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{&commandExit{op: "display-message", status: 1, diagnostic: "can't find pane: %99"}, true},
		{&commandExit{op: "display-message", status: 97}, true},
		{&commandExit{op: "list-panes", status: 1}, false},
		{&commandExit{op: "display-message", status: -1}, false},
		{&commandFailure{errors.New("deadline")}, false},
		{nil, false},
	} {
		if got := PaneLookupExited(tc.err); got != tc.want {
			t.Errorf("PaneLookupExited(%v) = %t, want %t", tc.err, got, tc.want)
		}
	}
}
