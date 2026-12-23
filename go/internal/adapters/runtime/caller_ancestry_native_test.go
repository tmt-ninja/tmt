//go:build darwin || linux

package runtime

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// nativeLinkRunner answers native link reads from a fixed tree and refuses
// any subprocess: native ancestry.rs tests NativeOnly (#6705). second answers
// a pid's second and later reads; a nil entry means the process is gone.
type nativeLinkRunner struct {
	t      *testing.T
	tree   map[int]sys.ProcessStart
	second map[int]*sys.ProcessStart
	reads  map[int]int
}

func newNativeLinkRunner(t *testing.T, tree map[int]sys.ProcessStart) *nativeLinkRunner {
	return &nativeLinkRunner{t: t, tree: tree, second: map[int]*sys.ProcessStart{}, reads: map[int]int{}}
}

func (r *nativeLinkRunner) then(pid int, link *sys.ProcessStart) *nativeLinkRunner {
	r.second[pid] = link
	return r
}

func (r *nativeLinkRunner) Run(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
	r.t.Fatal("available native evidence must not launch ps")
	return ports.Bounded{}, nil
}

func (r *nativeLinkRunner) NativeProcessStarts(_ context.Context, pids []int) ([]sys.ProcessStart, bool) {
	if len(pids) != 1 {
		r.t.Fatalf("native link read of %v", pids)
	}
	pid := pids[0]
	r.reads[pid]++
	if again, ok := r.second[pid]; ok && r.reads[pid] > 1 {
		if again == nil {
			return nil, false
		}
		return []sys.ProcessStart{*again}, true
	}
	link, ok := r.tree[pid]
	if !ok {
		return nil, false
	}
	return []sys.ProcessStart{link}, true
}

func liveLink(parent int, seconds uint64, micros uint32) sys.ProcessStart {
	return sys.ProcessStart{Parent: parent, Seconds: 1_700_000_000 + seconds, Micros: micros, State: 'S', Precise: true}
}

func nativeLinkTree() map[int]sys.ProcessStart {
	return map[int]sys.ProcessStart{1000: liveLink(900, 4_000, 0), 900: liveLink(700, 3_000, 0), 700: liveLink(1, 2_000, 0)}
}

func soonContext(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// Native ancestry.rs native_links_build_the_chain_without_a_subprocess.
func TestCallerAncestryNativeLinksBuildTheChainWithoutASubprocess(t *testing.T) {
	runner := newNativeLinkRunner(t, nativeLinkTree())
	got, err := Observer{Process: runner}.CallerAncestry(soonContext(t), 1000)
	if err != nil || !slices.Equal(got, []int{1000, 900, 700, 1}) {
		t.Fatalf("native chain = %v, %v", got, err)
	}
	// Every link was read twice: the walk, then the agreement check.
	for pid, reads := range runner.reads {
		if reads != 2 {
			t.Fatalf("pid %d read %d times: %v", pid, reads, runner.reads)
		}
	}
	// A parent that started in the same instant as its child is in order.
	same := newNativeLinkRunner(t, map[int]sys.ProcessStart{1000: liveLink(900, 4_000, 5), 900: liveLink(1, 4_000, 5)})
	got, err = Observer{Process: same}.CallerAncestry(soonContext(t), 1000)
	if err != nil || !slices.Equal(got, []int{1000, 900, 1}) {
		t.Fatalf("same-instant chain = %v, %v", got, err)
	}
}

// Native ancestry.rs a_native_chain_that_cannot_be_verified_fails_closed_without_ps.
func TestCallerAncestryNativeChainThatCannotBeVerifiedFailsClosedWithoutPS(t *testing.T) {
	reparented, restarted := liveLink(500, 3_000, 0), liveLink(1, 2_500, 0)
	zombie := liveLink(700, 3_000, 0)
	zombie.State = 'Z'
	for _, tc := range []struct {
		name   string
		runner func(t *testing.T) *nativeLinkRunner
	}{
		// A parent that started after its child is a reused pid, not the parent.
		{"reused", func(t *testing.T) *nativeLinkRunner {
			return newNativeLinkRunner(t, map[int]sys.ProcessStart{1000: liveLink(900, 4_000, 0), 900: liveLink(700, 4_000, 1), 700: liveLink(1, 2_000, 0)})
		}},
		// A mid-chain native read that fails is never completed by ps.
		{"missing", func(t *testing.T) *nativeLinkRunner {
			return newNativeLinkRunner(t, map[int]sys.ProcessStart{1000: liveLink(900, 4_000, 0), 700: liveLink(1, 2_000, 0)})
		}},
		// A link reparented between the walk and the second read.
		{"reparented", func(t *testing.T) *nativeLinkRunner {
			return newNativeLinkRunner(t, nativeLinkTree()).then(900, &reparented)
		}},
		// A link whose start changed: another process now holds the pid.
		{"restarted", func(t *testing.T) *nativeLinkRunner {
			return newNativeLinkRunner(t, nativeLinkTree()).then(700, &restarted)
		}},
		// A link that is gone at the second read.
		{"gone", func(t *testing.T) *nativeLinkRunner { return newNativeLinkRunner(t, nativeLinkTree()).then(1000, nil) }},
		// A zombie on the chain is not a live ancestor.
		{"zombie", func(t *testing.T) *nativeLinkRunner {
			return newNativeLinkRunner(t, map[int]sys.ProcessStart{1000: liveLink(900, 4_000, 0), 900: zombie, 700: liveLink(1, 2_000, 0)})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := (Observer{Process: tc.runner(t)}).CallerAncestry(soonContext(t), 1000); err == nil {
				t.Fatalf("unverifiable native chain = %v", got)
			}
		})
	}
}

// The launcher above the supervisor 900 exits while the chain is read: gone
// before it is read, or 900 has another parent at the second read. A chain that
// ends at the supervisor holds; the complete one goes on from its new parent.
func TestCallerAncestryToLeavesTheLauncherUnread(t *testing.T) {
	adopted, other := liveLink(1, 3_000, 0), liveLink(700, 3_500, 0)
	gone := func() *nativeLinkRunner {
		return newNativeLinkRunner(t, map[int]sys.ProcessStart{1000: liveLink(900, 4_000, 0), 900: liveLink(700, 3_000, 0)}).then(900, &adopted)
	}
	runner := gone()
	got, err := Observer{Process: runner}.CallerAncestryTo(soonContext(t), 1000, 900)
	if err != nil || !slices.Equal(got, []int{1000, 900}) || runner.reads[700] != 0 {
		t.Fatalf("chain = %v, %v, reads %v", got, err, runner.reads)
	}
	if got, err := (Observer{Process: gone()}).CallerAncestry(soonContext(t), 1000); err != nil || !slices.Equal(got, []int{1000, 900, 1}) {
		t.Fatalf("complete chain without its launcher = %v, %v", got, err)
	}
	// The end is still read twice: another process under its ID refuses.
	reused := newNativeLinkRunner(t, nativeLinkTree()).then(900, &other)
	if got, err := (Observer{Process: reused}).CallerAncestryTo(soonContext(t), 1000, 900); err == nil {
		t.Fatalf("chain with a replaced end = %v", got)
	}
	// The main process of a pane lies between the caller and the pane, so the
	// launcher above the pane is not read either.
	named := namedLinkRunner{gone(), map[int]string{1000: "tmt", 900: "claude"}}
	main, err := Observer{Process: named, ReportCallerProbeFailure: true}.MainInPane(soonContext(t), 1000, 900, "claude")
	if err != nil || main.PID != 900 || named.reads[700] != 0 {
		t.Fatalf("main in pane = %+v, %v, reads %v", main, err, named.reads)
	}
	// A chain that does not hold the end is complete.
	got, err = Observer{Process: newNativeLinkRunner(t, nativeLinkTree())}.CallerAncestryTo(soonContext(t), 1000, 55)
	if err != nil || !slices.Equal(got, []int{1000, 900, 700, 1}) {
		t.Fatalf("chain without the end = %v, %v", got, err)
	}
}

type namedLinkRunner struct {
	*nativeLinkRunner
	names map[int]string
}

func (r namedLinkRunner) NativeProcessName(_ context.Context, pid int) (string, sys.ArgsStatus) {
	if name := r.names[pid]; name != "" {
		return name, sys.ArgsRead
	}
	return "", sys.ArgsGone
}

func (namedLinkRunner) NativeProcessArgv(context.Context, int) ([]string, sys.ArgsStatus) {
	return nil, sys.ArgsGone
}

// exitedParentTree is a chain whose process 900 exits before read number
// exits of any link: its child 1000 then belongs to adopter (#8694).
type exitedParentTree struct {
	*nativeLinkRunner
	exits, seen int
	adopter     int
}

func (r *exitedParentTree) NativeProcessStarts(ctx context.Context, pids []int) ([]sys.ProcessStart, bool) {
	r.seen++
	if r.seen == r.exits {
		child := r.tree[1000]
		child.Parent = r.adopter
		r.tree[1000] = child
		// The native read reports a gone process in state X.
		r.tree[900] = sys.ProcessStart{State: 'X'}
	}
	return r.nativeLinkRunner.NativeProcessStarts(ctx, pids)
}

// An ancestor that exits at any point of the walk leaves the chain its child
// has now: the launcher of a built-in member exits while the member's first
// command reads its ancestry (#8694).
func TestCallerAncestryFollowsAnAncestorThatExits(t *testing.T) {
	for _, adopter := range []int{1, 700} {
		full, left := []int{1100, 1000, 900, 700, 1}, []int{1100, 1000, 1}
		if adopter == 700 {
			left = []int{1100, 1000, 700, 1}
		}
		run := func(exits int, read func(Observer) ([]int, error)) (int, []int) {
			tree := nativeLinkTree()
			tree[1100] = liveLink(1000, 5_000, 0)
			runner := &exitedParentTree{nativeLinkRunner: newNativeLinkRunner(t, tree), exits: exits, adopter: adopter}
			got, err := read(Observer{Process: runner})
			if err != nil {
				t.Fatalf("adopter %d, exit at read %d: %v", adopter, exits, err)
			}
			return runner.seen, got
		}
		for name, read := range map[string]func(Observer) ([]int, error){
			"verified": func(o Observer) ([]int, error) { return o.CallerAncestry(soonContext(t), 1100) },
			"pinned": func(o Observer) ([]int, error) {
				links, err := o.PinnedCallerAncestry(soonContext(t), 1100)
				var pids []int
				for _, link := range links {
					pids = append(pids, link.PID)
				}
				return append(pids, 1), err
			},
		} {
			reads, got := run(0, read)
			if !slices.Equal(got, full) {
				t.Fatalf("%s chain with no exit = %v", name, got)
			}
			followed := 0
			for exits := 1; exits <= reads; exits++ {
				_, got := run(exits, read)
				if slices.Equal(got, left) {
					followed++
				} else if !slices.Equal(got, full) {
					t.Fatalf("%s chain, adopter %d, exit at read %d = %v", name, adopter, exits, got)
				}
			}
			if followed == 0 {
				t.Fatalf("%s: no exit was seen in %d reads", name, reads)
			}
		}
	}
}

// The refusal says which link failed and why, by PID only.
func TestCallerAncestryRefusalNamesTheLink(t *testing.T) {
	runner := newNativeLinkRunner(t, nativeLinkTree()).then(700, nil)
	_, err := (Observer{Process: runner}).CallerAncestry(soonContext(t), 1000)
	if !errors.Is(err, errCallerAncestry) || err.Error() != "Process 700 could not be read again." {
		t.Fatalf("refusal = %v", err)
	}
	public := ancestryFailure(t.Context(), err)
	if !errors.Is(public, ErrCallerAncestryUnavailable) ||
		public.Error() != "The process ancestry was incomplete or invalid. Process 700 could not be read again." {
		t.Fatalf("public refusal = %v", public)
	}
}

// Native ancestry.rs pid_one_is_an_anchor_that_is_never_read (#7368): PID 1 has
// neither a native read nor a ps row, so any read of it would refuse; the pinned
// chain still ends at the link whose parent is 1, with no PID 1 entry and no ps.
func TestPinnedCallerAncestryEndsAtThePIDOneAnchorUnread(t *testing.T) {
	runner := newNativeLinkRunner(t, map[int]sys.ProcessStart{
		100: liveLink(90, 3_000, 500),
		90:  liveLink(80, 3_000, 400),
		80:  liveLink(1, 2_000, 0),
	})
	chain, err := (Observer{Process: runner}).PinnedCallerAncestry(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	var got []int
	for _, link := range chain {
		got = append(got, link.PID)
	}
	if !slices.Equal(got, []int{100, 90, 80}) || runner.reads[1] != 0 {
		t.Fatalf("pinned chain = %v, PID 1 reads %d", got, runner.reads[1])
	}
}

// psChildRunner answers the child by ps alone and every other link natively.
type psChildRunner struct {
	*nativeLinkRunner
	child int
	row   string
}

func (r psChildRunner) Run(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
	return ports.Bounded{Stdout: []byte(r.row)}, nil
}

func (r psChildRunner) NativeProcessStarts(ctx context.Context, pids []int) ([]sys.ProcessStart, bool) {
	if len(pids) == 1 && pids[0] == r.child {
		return nil, false
	}
	return r.nativeLinkRunner.NativeProcessStarts(ctx, pids)
}

// Native StartOrder (process/ancestry.rs :586-612): two starts both read
// natively compare by seconds and then micros; when either came from ps
// they compare at whole seconds, since a ps start has lost its fraction. A
// parent later than its child refuses the chain.
func TestPinnedCallerAncestryOrdersStartsAsNative(t *testing.T) {
	// 1_700_003_000 is Tue Nov 14 23:03:20 2023 UTC.
	psChild := func(parent sys.ProcessStart) ports.Process {
		return psChildRunner{nativeLinkRunner: newNativeLinkRunner(t, map[int]sys.ProcessStart{90: parent}), child: 100,
			row: "100 90 Tue Nov 14 23:03:20 2023 S\n"}
	}
	for _, tc := range []struct {
		name   string
		runner ports.Process
		built  bool
	}{
		{"both native, the same second, the parent's micros later", newNativeLinkRunner(t, map[int]sys.ProcessStart{
			100: liveLink(90, 3_000, 400), 90: liveLink(1, 3_000, 500)}), false},
		{"both native, the same second, the parent's micros earlier", newNativeLinkRunner(t, map[int]sys.ProcessStart{
			100: liveLink(90, 3_000, 500), 90: liveLink(1, 3_000, 400)}), true},
		{"both native, the parent a second later", newNativeLinkRunner(t, map[int]sys.ProcessStart{
			100: liveLink(90, 3_000, 0), 90: liveLink(1, 3_001, 0)}), false},
		{"the child by ps, the native parent later within the same second", psChild(liveLink(1, 3_000, 900_000)), true},
		{"the child by ps, the native parent a second later", psChild(liveLink(1, 3_001, 0)), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chain, err := (Observer{Process: tc.runner}).PinnedCallerAncestry(t.Context(), 100)
			if built := err == nil && len(chain) == 2; built != tc.built {
				t.Fatalf("chain = %v, %v; want built=%t", chain, err, tc.built)
			}
		})
	}
}

func TestCallerOnPaneTerminalExcludesANearerTerminalHost(t *testing.T) {
	const paneTTY, innerTTY = 7, 9
	for _, row := range []struct {
		name                    string
		hook, agent, pane, root uint64
		main                    int
		want                    bool
	}{
		{"hook on the pane's terminal", paneTTY, paneTTY, paneTTY, 0, 900, true},
		{"detached hook below its agent", 0, paneTTY, paneTTY, 0, 900, true},
		{"pane is the caller itself", paneTTY, 0, 0, 0, 1100, true},
		{"terminal host inside the pane", innerTTY, innerTTY, paneTTY, 0, 900, false},
		{"detached hook below an inner host", 0, innerTTY, paneTTY, 0, 900, false},
		{"detached host between", paneTTY, 0, paneTTY, 0, 900, false},
		{"pane without a terminal", 0, 0, 0, 0, 900, false},
		{"pane off the ancestry", paneTTY, paneTTY, paneTTY, 0, 800, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			tree := map[int]sys.ProcessStart{}
			for _, link := range []struct {
				pid, parent int
				seconds     uint64
				terminal    uint64
			}{{1100, 1000, 5_000, row.hook}, {1000, 900, 4_000, row.agent}, {900, 700, 3_000, row.pane}, {700, 1, 2_000, row.root}} {
				start := liveLink(link.parent, link.seconds, 0)
				start.Terminal = link.terminal
				tree[link.pid] = start
			}
			chain, err := Observer{Process: newNativeLinkRunner(t, tree)}.PinnedCallerAncestry(soonContext(t), 1100)
			if err != nil {
				t.Fatal(err)
			}
			pane := Incarnation{PID: row.main, Start: chain[0].Start}
			for _, link := range chain {
				if link.PID == row.main {
					pane = link
				}
			}
			observer := Observer{Process: newNativeLinkRunner(t, tree)}
			if got := observer.CallerOnPaneTerminal(soonContext(t), 1100, pane); got != row.want {
				t.Fatalf("on the pane's terminal = %t, want %t", got, row.want)
			}
			pane.Start = "another start"
			if (Observer{Process: newNativeLinkRunner(t, tree)}).CallerOnPaneTerminal(soonContext(t), 1100, pane) {
				t.Fatal("a reused pid owns the caller")
			}
		})
	}
}
