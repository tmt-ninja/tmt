package workspace

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// dispatchTmux answers each tmux command with the next scripted output and
// starts no tmux; it records each command, its deadline and any other
// program the preparation would start.
type dispatchTmux struct {
	process.Runner
	answers   []string
	calls     [][]string
	deadlines []time.Time
	others    []string
}

const dispatchTmuxPath = "/nonexistent/dispatch-tmux"

func (r *dispatchTmux) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	if spec.Path != dispatchTmuxPath {
		r.others = append(r.others, spec.Path)
		return r.Runner.Run(ctx, spec)
	}
	deadline, _ := ctx.Deadline()
	r.calls, r.deadlines = append(r.calls, slices.Clone(spec.Args)), append(r.deadlines, deadline)
	answer := ""
	if len(r.answers) != 0 {
		answer, r.answers = r.answers[0], r.answers[1:]
	}
	return ports.Bounded{Stdout: []byte(answer)}, nil
}

func dispatchFixture(t *testing.T, answers ...string) (home.Root, ports.PaneRef, *dispatchTmux, tmux.Client) {
	t.Helper()
	dir := t.TempDir()
	root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json"), Database: filepath.Join(dir, home.DatabaseName)}
	runner := &dispatchTmux{answers: answers}
	return root, ports.PaneRef{Server: "/tmp/dispatch.sock", PaneID: "%7"}, runner, tmux.Client{Path: dispatchTmuxPath, Process: runner}
}

// Native adapters/src/workspace/tests.rs:115
// eligible_dispatch_only_reads_selected_tty_and_owner_then_writes_marker. A
// foreground extension's marker costs one read of the selected pane's tty,
// one start read for the caller and one option write, under one deadline
// inside the capture budget, with no topology read and no store or database.
// (Native's start read is a ps; Go's is in process, so tmux is asked twice
// and nothing else is started.)
func TestWorkspaceDispatchMarkerReadsOnlyTheSelectedTTYAndOwnerThenWritesTheMarker(t *testing.T) {
	root, pane, runner, client := dispatchFixture(t, "/dev/pts/7\n", "")
	before := time.Now()
	cleanup := prepareDispatchMarker(t.Context(), root, pane, os.Getpid(), "example", []string{"literal $(data)"}, client,
		func(string, int) bool { return true })
	if cleanup == nil {
		t.Fatal("an eligible dispatch prepared no marker")
	}
	if len(runner.calls) != 2 || len(runner.others) != 0 {
		t.Fatalf("commands = %q, other programs = %q; want the tty read and the marker write only", runner.calls, runner.others)
	}
	read, write := runner.calls[0], runner.calls[1]
	if !slices.Equal(read[len(read)-7:], []string{"-S", "/tmp/dispatch.sock", "display-message", "-p", "-t", "%7", "#{pane_tty}"}) {
		t.Fatalf("tty read = %q", read)
	}
	option := flavor.OptionNamespace + "workspace-command"
	if !slices.Equal(write[len(write)-8:len(write)-1], []string{"-S", "/tmp/dispatch.sock", "set-option", "-p", "-t", "%7", option}) {
		t.Fatalf("marker write = %q", write)
	}
	for _, call := range runner.calls {
		if slices.Contains(call, "list-panes") {
			t.Fatalf("the preparation read the topology: %q", call)
		}
	}
	if !runner.deadlines[0].Equal(runner.deadlines[1]) || runner.deadlines[0].Before(before) ||
		runner.deadlines[0].After(time.Now().Add(CaptureBudget)) {
		t.Fatalf("deadlines = %v, want one deadline within %s of the start", runner.deadlines, CaptureBudget)
	}
	for _, path := range []string{filepath.Join(root.Dir, "workspace"), root.Database} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("%s exists before exec: %v", path, err)
		}
	}
	command := decodeSnapshotCommandMarker(write[len(write)-1])
	if command == nil {
		t.Fatalf("marker %q does not decode", write[len(write)-1])
	}
	if !slices.Equal(command.Argv, []string{"tmt", "example", "literal $(data)"}) || command.Owner.PID != uint64(os.Getpid()) {
		t.Fatalf("marker = %+v", command)
	}
}

// Native adapters/src/workspace/tests.rs:188
// foreign_or_unknown_selected_tty_refuses_before_starts_or_marker_write.
func TestWorkspaceDispatchMarkerRefusesAForeignOrUnknownSelectedTTYAfterItsOneRead(t *testing.T) {
	for _, tty := range []string{"/dev/pts/8\n", "malformed\n", "/dev/pts/7\nextra\n"} {
		root, pane, runner, client := dispatchFixture(t, tty)
		cleanup := prepareDispatchMarker(t.Context(), root, pane, os.Getpid(), "example", nil, client,
			func(tty string, _ int) bool { return tty == "/dev/tty" })
		if cleanup != nil {
			t.Fatalf("tty %q: a marker was prepared", tty)
		}
		if len(runner.calls) != 1 || len(runner.others) != 0 {
			t.Fatalf("tty %q: commands = %q, other programs = %q; want the one tty read", tty, runner.calls, runner.others)
		}
	}
	// Not the controlling terminal's foreground at all: nothing is asked.
	root, pane, runner, client := dispatchFixture(t)
	if prepareDispatchMarker(t.Context(), root, pane, os.Getpid(), "example", nil, client,
		func(string, int) bool { return false }) != nil || len(runner.calls) != 0 || len(runner.others) != 0 {
		t.Fatalf("a non-foreground dispatch asked %q and started %q", runner.calls, runner.others)
	}
}
