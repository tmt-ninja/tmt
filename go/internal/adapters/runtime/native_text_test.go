//go:build darwin || linux

package runtime

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// The production runner answers names and argv natively, so no production
// path falls back to ps (native process.rs CommandRunner defaults: only a
// runner without these reads keeps ps).
var (
	_ nativeTextReader    = process.Runner{}
	_ nativeProcessReader = process.Runner{}
)

// namedRunner adds native names and argv to a native link tree. A missing name
// is unreadable; a denied pid answers ArgsDenied for both reads.
type namedRunner struct {
	*nativeLinkRunner
	names  map[int]string
	argv   map[int][]string
	denied []int
}

func (r *namedRunner) NativeProcessName(_ context.Context, pid int) (string, sys.ArgsStatus) {
	if slices.Contains(r.denied, pid) {
		return "", sys.ArgsDenied
	}
	name, ok := r.names[pid]
	if !ok {
		return "", sys.ArgsUnreadable
	}
	return name, sys.ArgsRead
}

func (r *namedRunner) NativeProcessArgv(_ context.Context, pid int) ([]string, sys.ArgsStatus) {
	if slices.Contains(r.denied, pid) {
		return nil, sys.ArgsDenied
	}
	argv, ok := r.argv[pid]
	if !ok {
		return nil, sys.ArgsUnreadable
	}
	return argv, sys.ArgsRead
}

// The caller 50 runs under tmt 40, a shell 30, Claude 20, the pane shell 10
// and tmux 5, which init parents.
func paneTree(t *testing.T) *namedRunner {
	return &namedRunner{
		nativeLinkRunner: newNativeLinkRunner(t, map[int]sys.ProcessStart{
			50: liveLink(40, 6_000, 0),
			40: liveLink(30, 5_000, 0),
			30: liveLink(20, 4_000, 0),
			20: liveLink(10, 3_000, 0),
			10: liveLink(5, 2_000, 0),
			5:  liveLink(1, 1_000, 0),
		}),
		names: map[int]string{50: "tmt", 40: "/usr/local/bin/tmt", 30: "sh", 20: "/opt/bin/claude", 10: "-zsh", 5: "tmux"},
		argv:  map[int][]string{},
	}
}

// Native ancestry native_links_and_names_build_the_named_chain_without_a_subprocess
// and a_denied_link_is_verified_but_named_by_nothing (#7366).
func TestCallerCommandsComeFromNativeNamesWithoutASubprocess(t *testing.T) {
	runner := paneTree(t)
	table, err := (Observer{Process: runner}).ReadCallerProcessTable(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	commands, err := table.Commands(50)
	if err != nil || !slices.Equal(commands, []string{"tmt", "tmt", "sh", "claude", "-zsh", "tmux"}) {
		t.Fatalf("commands = %q, %v", commands, err)
	}
	if runner.reads[1] != 0 {
		t.Fatal("PID 1 was read")
	}
	// Another user's process keeps its verified link but no name.
	denied := paneTree(t)
	denied.denied = []int{30}
	table, _ = (Observer{Process: denied}).ReadCallerProcessTable(t.Context())
	if commands, err := table.Commands(50); err != nil || commands[2] != "" {
		t.Fatalf("denied commands = %q, %v", commands, err)
	}
	// An unreadable name fails the chain closed; ps is never read instead.
	unreadable := paneTree(t)
	delete(unreadable.names, 30)
	table, _ = (Observer{Process: unreadable}).ReadCallerProcessTable(t.Context())
	if _, err := table.Commands(50); err == nil {
		t.Fatal("an unreadable name must fail the chain closed")
	}
}

// Native evidence the_main_provider_in_a_pane_is_found_from_native_links_without_ps
// (#7368); also the resume move's movable process, which reads MainInPane.
func TestMainInPaneReadsTheNativeNamedChainWithoutPS(t *testing.T) {
	for _, tc := range []struct {
		name    string
		between string
		denied  bool
		missing bool
		want    int
	}{
		{name: "main provider", between: "sh", want: 20},
		{name: "denied link never hides it", denied: true, want: 20},
		{name: "nested provider", between: "claude"},
		{name: "unreadable name", missing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := paneTree(t)
			runner.names[30] = tc.between
			if tc.denied {
				runner.denied = []int{30}
			}
			if tc.missing {
				delete(runner.names, 30)
			}
			got, err := (Observer{Process: runner}).MainInPane(t.Context(), 50, 10, "claude")
			if err != nil || got.PID != tc.want {
				t.Fatalf("main in pane = %+v, %v; want pid %d", got, err, tc.want)
			}
		})
	}
}

// Native ancestry caller_arguments_are_read_natively_and_fail_closed (#7366).
func TestProcessTextReadsArgvNativelyAndFailsClosed(t *testing.T) {
	runner := paneTree(t)
	runner.argv[20] = []string{"/opt/bin/claude", "--resume"}
	runner.denied = []int{30}
	observer := Observer{Process: runner}
	if args, err := observer.processText(t.Context(), 20, psArgs, 1024); err != nil || args != "/opt/bin/claude --resume" {
		t.Fatalf("argv = %q, %v", args, err)
	}
	if comm, err := observer.processText(t.Context(), 20, psComm, 1024); err != nil || comm != "/opt/bin/claude" {
		t.Fatalf("comm = %q, %v", comm, err)
	}
	for _, pid := range []int{30, 40} {
		if _, err := observer.processText(t.Context(), pid, psArgs, 1024); !errors.Is(err, errCallerAncestry) {
			t.Fatalf("pid %d argv error = %v", pid, err)
		}
	}
	// The process exited or its pid was reused between the link reads.
	reused := paneTree(t)
	reused.argv[20] = []string{"claude"}
	changed := liveLink(10, 9_000, 0)
	reused.then(20, &changed)
	if _, err := (Observer{Process: reused}).processText(t.Context(), 20, psArgs, 1024); !errors.Is(err, errCallerAncestry) {
		t.Fatalf("reused pid argv error = %v", err)
	}
}

// Native launch_process interpreter handoff native rows (#7368): the launch probe
// reads comm and argv natively, with no ps.
func TestProbeLaunchCommandReadsCommAndArgvNatively(t *testing.T) {
	runner := paneTree(t)
	runner.names[20] = "node"
	runner.argv[20] = []string{"/usr/bin/node", "/opt/lib/codex.js"}
	observer := Observer{Process: runner}
	launch, err := observer.Observe(t.Context(), 20)
	if err != nil || launch.State != Alive {
		t.Fatalf("launch = %+v, %v", launch, err)
	}
	var seen []string
	ok, err := observer.ProbeLaunchCommand(t.Context(), launch.Incarnation, func(command, args string) bool {
		seen = []string{command, args}
		return true
	})
	if err != nil || !ok || !slices.Equal(seen, []string{"node", "/usr/bin/node /opt/lib/codex.js"}) {
		t.Fatalf("probe = %v, %v, saw %q", ok, err, seen)
	}
	runner.denied = []int{20}
	if ok, err := observer.ProbeLaunchCommand(t.Context(), launch.Incarnation, func(string, string) bool { return true }); ok || err != nil {
		t.Fatalf("denied probe = %v, %v", ok, err)
	}
}

// A handoff starts the next agent with a prompt of many lines. Its line
// breaks once made the arguments unreadable, so its hooks never committed.
func TestProbeLaunchCommandReadsAPromptOfManyLines(t *testing.T) {
	runner := paneTree(t)
	runner.names[20] = "codex"
	runner.argv[20] = []string{"codex", "--no-daemon", "--", "Continue.\nNotes: the app-server restarts\n"}
	observer := Observer{Process: runner}
	launch, err := observer.Observe(t.Context(), 20)
	if err != nil || launch.State != Alive {
		t.Fatalf("launch = %+v, %v", launch, err)
	}
	ok, err := observer.ProbeLaunchCommand(t.Context(), launch.Incarnation, func(command, args string) bool {
		embedded, parsed := embeddedCodexHookCommand(command, args)
		return embedded && parsed
	})
	if err != nil || !ok {
		t.Fatalf("probe = %v, %v", ok, err)
	}
	if args, ok := (Observer{Process: psArgsRunner{"node /opt/codex.js -- one\ntwo\n"}}).LaunchField(t.Context(), 20, "args="); !ok ||
		args != "node /opt/codex.js -- one\ntwo" {
		t.Fatalf("args = %q, %v", args, ok)
	}
	if name, ok := (Observer{Process: psArgsRunner{"node\nother\n"}}).LaunchField(t.Context(), 20, "comm="); ok {
		t.Fatalf("a name of two lines was read as %q", name)
	}
}

type psArgsRunner struct{ stdout string }

func (r psArgsRunner) Run(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
	return ports.Bounded{Stdout: []byte(r.stdout)}, nil
}

func TestIdentifyCallerRexShells(t *testing.T) {
	// The default shell has a setuid login parent. Its name is denied,
	// but both its link and the rest of the chain must still be verified.
	loginShell := func() *namedRunner {
		return &namedRunner{
			nativeLinkRunner: newNativeLinkRunner(t, map[int]sys.ProcessStart{
				40: liveLink(30, 4, 0), 30: liveLink(20, 3, 0),
				20: liveLink(10, 2, 0), 10: liveLink(1, 1, 0),
			}),
			names:  map[int]string{40: "tmt", 30: "-zsh", 10: "rex"},
			denied: []int{20},
		}
	}
	identify := func(r *namedRunner) (RecognizedCaller, bool, error) {
		return (Observer{Process: r}).IdentifyCaller(t.Context(), 40, CallerMarkers{})
	}
	explicit := loginShell()
	explicit.tree[30] = liveLink(10, 3, 0)
	explicit.names[30] = "/bin/sh"
	for _, r := range []*namedRunner{loginShell(), explicit} {
		if got, found, err := identify(r); err != nil || found || got != (RecognizedCaller{}) || r.reads[10] != 2 {
			t.Fatalf("independent shell: %+v, %t, %v, reads %v", got, found, err, r.reads)
		}
	}
	unreadable := loginShell()
	unreadable.denied = nil
	changed := loginShell()
	changed.then(20, nil)
	for _, r := range []*namedRunner{unreadable, changed} {
		if _, found, err := identify(r); found || !errors.Is(err, ErrCallerAncestryUnavailable) {
			t.Fatalf("unverified ancestry: found %t, error %v", found, err)
		}
	}
	shared := loginShell()
	shared.tree[10] = liveLink(5, 1, 0)
	shared.tree[5] = liveLink(1, 0, 0)
	shared.names[5] = "codex"
	shared.argv = map[int][]string{5: {"codex", "app-server"}}
	want := RecognizedCaller{Driver: core.DriverCodex, Host: core.HostAmbiguous}
	if got, found, err := identify(shared); err != nil || !found || got != want {
		t.Fatalf("shared ancestor: %+v, %t, %v", got, found, err)
	}
}
