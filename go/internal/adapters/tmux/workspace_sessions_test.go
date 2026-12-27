package tmux

import (
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestWorkspaceSessionNamesUsesExactSocketAndBoundedEvidence(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "workspace.sock")
	calls := 0
	client := Client{Path: "/unit/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		calls++
		want := []string{"-u", "-S", socket, "list-sessions", "-F",
			"#{m/r:[[:cntrl:]],#{session_name}}__TMT_FIELD_4f1c__#{session_name}"}
		if !slices.Equal(spec.Args, want) || spec.MaxOut != 1024*1024 {
			t.Fatalf("unexpected workspace session read: %q, %d bytes", spec.Args, spec.MaxOut)
		}
		row := "0__TMT_FIELD_4f1c__name__TMT_FIELD_4f1c__suffix"
		return ports.Bounded{Stdout: []byte(row + "\n")}, nil
	})}
	if got, err := client.WorkspaceSessionNames(t.Context(), socket); err != nil ||
		!slices.Equal(got, []string{"name__TMT_FIELD_4f1c__suffix"}) {
		t.Fatalf("session names = %q, %v", got, err)
	}
	if _, err := client.WorkspaceSessionNames(t.Context(), ""); err == nil || calls != 1 {
		t.Fatalf("unscoped read reached runner, calls = %d, error = %v", calls, err)
	}
}

func TestWorkspaceSessionNamesRejectsUnboundedOrAmbiguousRows(t *testing.T) {
	row := "0__TMT_FIELD_4f1c__session\n"
	for _, invalid := range []string{
		"session\n", "\n", "0__TMT_FIELD_4f1c__\n",
		"1__TMT_FIELD_4f1c__session\n", "0__TMT_FIELD_4f1c__a\rb",
		"0__TMT_FIELD_4f1c__a\u0085b", "0__TMT_FIELD_4f1c__a\ufffdb",
		"0__TMT_FIELD_4f1c__a\xffb", strings.Repeat(row, 1025),
	} {
		if got, err := parseWorkspaceSessionNames(invalid); err == nil {
			t.Errorf("accepted malformed inventory: %.100q", got)
		}
	}
	if got, err := parseWorkspaceSessionNames(strings.Repeat(row, 1024)); err != nil || len(got) != 1024 {
		t.Fatalf("inventory at cap = %d, %v", len(got), err)
	}
	if got, err := parseWorkspaceSessionNames(""); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty observation = %v, %v", got, err)
	}
}

func TestWorkspaceSessionNamesOnPrivateServer(t *testing.T) {
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	server.Run("new-session", "-d", "-s", "two words")
	client := Client{Path: path, Process: process.Runner{}}
	names, err := client.WorkspaceSessionNames(t.Context(), server.Socket)
	if err != nil || !slices.Contains(names, "two words") || !slices.Contains(names, "t") || len(names) != 2 {
		t.Fatalf("private inventory = %q, %v", names, err)
	}
	if marker := server.Run("show-options", "-s", "-q", "-v", ServerIDOption); strings.TrimSpace(marker) != "" {
		t.Fatal("session name read initialized server identity")
	}
}

func TestHostSessionsNeedsEvidenceOfAbsence(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "private.sock")
	if socket == tmuxtest.HostDefaultSocket() {
		t.Fatal("refusing default socket")
	}
	for _, tc := range []struct {
		result           ports.Bounded
		failure          error
		running, unknown bool
	}{
		{result: ports.Bounded{ExitCode: 1}},
		{failure: context.DeadlineExceeded, unknown: true},
		{result: ports.Bounded{Stdout: []byte("malformed")}, unknown: true},
		{result: ports.Bounded{Stdout: []byte(strings.Repeat("0"+workspaceSessionSeparator+"work\n", 1025))}, running: true},
	} {
		client := Client{Path: "/unit/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
			if !slices.Equal(spec.Args, []string{"-u", "-S", socket, "list-sessions", "-F", workspaceSessionFormat}) {
				t.Fatalf("unexpected call: %q", spec.Args)
			}
			return tc.result, tc.failure
		})}
		names, running, err := client.HostSessions(t.Context(), socket)
		if running != tc.running || (err != nil) != tc.unknown || running && len(names) != 1025 {
			t.Fatalf("got %d sessions running=%t err=%v", len(names), running, err)
		}
	}
}
