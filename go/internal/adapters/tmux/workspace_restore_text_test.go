package tmux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// scriptedRestoreTmux answers each tmux command with the next scripted
// output and starts no tmux. Process observations go to the real runner, so
// a row names this test's own process as the live server or pane shell.
type scriptedRestoreTmux struct {
	process.Runner
	answers []string
	calls   int
	// seen is each tmux command's arguments, in order.
	seen [][]string
	// late gives no more answers in time. limit is what the last command had.
	late  bool
	limit time.Duration
}

const scriptedTmuxPath = "/nonexistent/scripted-tmux"

func (r *scriptedRestoreTmux) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	if spec.Path != scriptedTmuxPath {
		return r.Runner.Run(ctx, spec)
	}
	r.calls++
	r.seen = append(r.seen, append([]string(nil), spec.Args...))
	r.limit = spec.Timeout
	if r.late {
		return ports.Bounded{}, context.DeadlineExceeded
	}
	if len(r.answers) == 0 {
		return ports.Bounded{}, errors.New("scripted tmux has no answer left")
	}
	answer := r.answers[0]
	r.answers = r.answers[1:]
	return ports.Bounded{Stdout: []byte(answer)}, nil
}

// Native's sentences for the checks the restore adapter makes itself
// (tmux/workspace_restore.rs:1202-1228), at the sites where native says them.
// Every one is still ErrWorkspaceRestoreChanged to errors.Is.
func TestWorkspaceRestoreRefusalsSayNativeSentences(t *testing.T) {
	const (
		server = "The tmux server restarted or exited while the workspace was being restored, so the restore stopped. " +
			"Run the restore again once the server is up"
		pane = "The restored pane changed or its shell is no longer idle, so no agent was started in it. " +
			"Start the agent there yourself, or restore again"
		agent = "The agent command to start is empty or holds a NUL byte, so no agent was started in the restored pane"
	)
	unexpected := func(what string) string {
		return "tmux answered with something unexpected about " + what + ", so the restore stopped. " +
			"A different tmux version may be running; restore again, and report it if it repeats"
	}
	// A path that exists, so the restore asks the scripted tmux about it.
	socket := filepath.Join(t.TempDir(), "socket")
	if err := os.WriteFile(socket, nil, 0600); err != nil {
		t.Fatal(err)
	}
	self, parent := fmt.Sprint(os.Getpid()), fmt.Sprint(os.Getppid())
	row := func(values ...string) string { return strings.Join(values, "\t") + "\n" }
	created := func(session, window, paneID, pid, index string) string {
		return row(socket, self, "22", session, window, paneID, pid, index)
	}
	begin := func(t *testing.T, answers ...string) (*WorkspaceRestoreHost, *scriptedRestoreTmux, error) {
		t.Helper()
		tmux := &scriptedRestoreTmux{answers: append([]string{row(socket, self, "22")}, answers...)}
		host, err := Client{Path: scriptedTmuxPath, Process: tmux}.BeginWorkspaceRestore(t.Context(), socket)
		return host, tmux, err
	}
	require := func(t *testing.T, err error, want string) {
		t.Helper()
		if err == nil || err.Error() != want || !errors.Is(err, ErrWorkspaceRestoreChanged) {
			t.Fatalf("refusal = %v, want %q (and still ErrWorkspaceRestoreChanged)", err, want)
		}
	}

	// Native observe_server (:354-370).
	for _, test := range []struct{ name, answer, want string }{
		{"first server read is not three fields", "one\ttwo\n", server},
		{"first server read names another socket", row("/tmp/other", self, "22"), server},
		{"server pid is not a number", row(socket, "ten", "22"), unexpected("a number")},
		{"server process is not there", row(socket, "0", "22"), server},
		{"server start time is not a number", row(socket, self, "soon"), unexpected("a number")},
	} {
		t.Run(test.name, func(t *testing.T) {
			tmux := &scriptedRestoreTmux{answers: []string{test.answer}}
			_, err := Client{Path: scriptedTmuxPath, Process: tmux}.BeginWorkspaceRestore(t.Context(), socket)
			require(t, err, test.want)
		})
	}

	// Native created (:446-478).
	for _, test := range []struct{ name, answer, want string }{
		{"created row is not eight fields", row(socket, self, "22"), unexpected("the window it just created")},
		{"created row names another socket", strings.Replace(created("$1", "@1", "%1", self, "0"), socket, "/tmp/other", 1),
			unexpected("the window it just created")},
		{"created row has no window id", created("$1", "old:target", "%1", self, "0"), unexpected("the window it just created")},
		{"created row names another server", row(socket, parent, "22", "$1", "@1", "%1", self, "0"), server},
		{"created row names another start time", row(socket, self, "23", "$1", "@1", "%1", self, "0"), server},
		{"pane pid is not a number", created("$1", "@1", "%1", "shell", "0"), unexpected("a number")},
		{"pane process is not there", created("$1", "@1", "%1", "0", "0"), server},
		{"window index is not a number", created("$1", "@1", "%1", self, "first"), unexpected("a number")},
	} {
		t.Run(test.name, func(t *testing.T) {
			host, _, err := begin(t, test.answer)
			if err != nil {
				t.Fatal(err)
			}
			_, err = host.CreateSession(t.Context(), "work", "shell", "/tmp", 80, 24, false, "unfinished 7/$1", "7/%1")
			require(t, err, test.want)
		})
	}

	// Native session, merge and lay_out (:600-602, :680-682, :924-926): what
	// tmux created is somewhere else than asked.
	t.Run("new window in another session", func(t *testing.T) {
		host, _, err := begin(t, created("$1", "@1", "%1", self, "0"), created("$2", "@2", "%2", self, "1"))
		if err != nil {
			t.Fatal(err)
		}
		anchor, err := host.CreateSession(t.Context(), "work", "shell", "/tmp", 80, 24, false, "unfinished 7/$1", "7/%1")
		if err != nil {
			t.Fatal(err)
		}
		_, err = host.CreateWindow(t.Context(), anchor, 1, "next", "/tmp", false, "unfinished 7/$1", "7/%2")
		require(t, err, server)
	})
	t.Run("split in another window", func(t *testing.T) {
		host, _, err := begin(t, created("$1", "@1", "%1", self, "0"), created("$1", "@2", "%2", self, "0"))
		if err != nil {
			t.Fatal(err)
		}
		anchor, err := host.CreateSession(t.Context(), "work", "shell", "/tmp", 80, 24, false, "unfinished 7/$1", "7/%1")
		if err != nil {
			t.Fatal(err)
		}
		_, err = host.SplitWindow(t.Context(), anchor, true, 40, "/tmp", false, "7/%3")
		require(t, err, server)
	})

	// Native guarded (:417): no fenced server, and nothing is asked of tmux.
	t.Run("no fenced server", func(t *testing.T) {
		tmux := &scriptedRestoreTmux{}
		host, err := Client{Path: scriptedTmuxPath, Process: tmux}.BeginWorkspaceRestore(t.Context(), socket+"-absent")
		if err != nil {
			t.Fatal(err)
		}
		target := RestoredTarget{Session: "$1", Window: "@1", Pane: "%1"}
		host.owned[target.Pane] = target
		require(t, host.MarkSession(t.Context(), target, "7/$1"), server)
		require(t, host.ReleaseWindowSize(t.Context(), target), server)
		if tmux.calls != 0 {
			t.Fatalf("asked tmux %d times without a fenced server", tmux.calls)
		}
	})

	// Native workspace_start_pane (:140-144, :162-171).
	t.Run("revival", func(t *testing.T) {
		host, tmux, err := begin(t, created("$1", "@1", "%1", self, "0"))
		if err != nil {
			t.Fatal(err)
		}
		target, err := host.CreateSession(t.Context(), "work", "shell", "/tmp", 80, 24, true, "unfinished 7/$1", "7/%1")
		if err != nil {
			t.Fatal(err)
		}
		asked := tmux.calls
		require(t, start(host, target, []string{"only"}...), agent)
		require(t, start(host, target, []string{"agent", "nul\x00byte"}...), agent)
		if tmux.calls != asked {
			t.Fatalf("an unusable agent command asked tmux %d times", tmux.calls-asked)
		}
		// Native looks at the terminal before the default shell: a pane with
		// both faults says the pane changed.
		tmux.answers = []string{row("/dev/null", "relative-shell")}
		require(t, start(host, target, []string{"agent", "run"}...), pane)
	})

	// A command without an answer names itself and its limit, never the raw
	// error, and what it asked for is not called undone (#8948).
	t.Run("late answer", func(t *testing.T) {
		host, tmux, err := begin(t, created("$1", "@1", "%1", self, "0"))
		if err != nil {
			t.Fatal(err)
		}
		anchor, err := host.CreateSession(t.Context(), "work", "shell", "/tmp", 80, 24, false, "unfinished 7/$1", "7/%1")
		if err != nil {
			t.Fatal(err)
		}
		tmux.late = true
		_, err = host.CreateWindow(t.Context(), anchor, 1, "next", "/tmp", false, "unfinished 7/$1", "7/%2")
		if want := "tmux did not answer new-window within 10 seconds"; err == nil || err.Error() != want || !IsCommandFailure(err) {
			t.Fatalf("late answer = %v, want %q", err, want)
		}
		if tmux.limit != WorkspaceRestoreTimeout {
			t.Fatalf("the command had %s, want %s", tmux.limit, WorkspaceRestoreTimeout)
		}
		if host.Lost(t.Context()) {
			t.Fatal("a late answer counts as a lost server")
		}
	})

	// Native inspect_live (:767, :771-773).
	t.Run("session list", func(t *testing.T) {
		live := func(session int, index string) string {
			return row(self, "22", fmt.Sprintf("$%d", session), fmt.Sprintf("s%d", session), fmt.Sprintf("@%d", session), index,
				fmt.Sprintf("%%%d", session), self, "", "", "", "", "")
		}
		host, tmux, err := begin(t)
		if err != nil {
			t.Fatal(err)
		}
		tmux.answers = []string{live(1, "first")}
		_, err = host.RestoreSessions(t.Context())
		require(t, err, unexpected("a number"))
		// Native parses the window index of every admitted row (:761-769),
		// not only a fresh candidate's: a restored, a bound and a two-pane
		// session with a bad index stop the restore before any planning.
		bad := func(session int, pane int, agent, marker string) string {
			return row(self, "22", fmt.Sprintf("$%d", session), fmt.Sprintf("s%d", session), fmt.Sprintf("@%d", session), "first",
				fmt.Sprintf("%%%d", pane), self, agent, "", marker, "", "")
		}
		for name, rows := range map[string]string{
			"restored":  bad(1, 1, "", "7/$1"),
			"bound":     bad(1, 1, "alice", ""),
			"two panes": bad(1, 1, "", "") + bad(1, 2, "", ""),
			"too large": strings.Replace(bad(1, 1, "", "7/$1"), "first", "18446744073709551616", 1),
		} {
			tmux.answers = []string{rows}
			if _, err := host.RestoreSessions(t.Context()); err == nil || err.Error() != unexpected("a number") {
				t.Errorf("%s session with a bad window index = %v, want %q", name, err, unexpected("a number"))
			}
		}
		// A decimal index beyond what a fresh target can use is still a
		// number: a session that is not a fresh candidate is listed.
		tmux.answers = []string{strings.Replace(bad(1, 1, "", "7/$1"), "first", "4294967296", 1)}
		if found, err := host.RestoreSessions(t.Context()); err != nil || len(found) != 1 || found[0].Marker != "7/$1" {
			t.Errorf("a restored session with a large index = %+v, %v", found, err)
		}
		var many strings.Builder
		for session := range 1025 {
			many.WriteString(live(session, "0"))
		}
		tmux.answers = []string{many.String()}
		if _, err := host.RestoreSessions(t.Context()); err == nil || err.Error() != unexpected("the session list") {
			t.Fatalf("1025 sessions = %v, want %q", err, unexpected("the session list"))
		}
	})
}

func start(host *WorkspaceRestoreHost, target RestoredTarget, argv ...string) error {
	_, err := host.StartRevival(context.Background(), target, "fixture/%1", "/tmp", argv)
	return err
}
