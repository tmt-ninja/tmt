//go:build darwin || linux

package runtime

import (
	"context"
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

func tickLink(parent int, btime, ticks uint64) sys.ProcessStart {
	const hz = 100
	return sys.ProcessStart{
		Parent:   parent,
		Seconds:  btime + ticks/hz,
		Micros:   uint32(ticks % hz * 1_000_000 / hz),
		State:    'S',
		Precise:  true,
		Ticks:    ticks,
		HasTicks: true,
	}
}

func TestNativeLinksCompareKernelTicksAcrossWallClockSteps(t *testing.T) {
	const baseBoot = 1_700_000_000
	tree := func() map[int]sys.ProcessStart {
		return map[int]sys.ProcessStart{
			1000: tickLink(900, baseBoot, 40_050),
			900:  tickLink(700, baseBoot, 30_025),
			700:  tickLink(1, baseBoot, 20_000),
		}
	}
	for _, tc := range []struct {
		name  string
		btime uint64
	}{
		{"forward step", baseBoot + 3_600},
		{"backward step", baseBoot - 3_600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steppedChild := tickLink(900, tc.btime, 40_050)
			steppedMid := tickLink(700, tc.btime, 30_025)
			steppedRoot := tickLink(1, tc.btime, 20_000)
			runner := newNativeLinkRunner(t, tree()).
				then(1000, &steppedChild).then(900, &steppedMid).then(700, &steppedRoot)
			got, err := (Observer{Process: runner}).CallerAncestry(soonContext(t), 1000)
			if err != nil || !slices.Equal(got, []int{1000, 900, 700, 1}) {
				t.Fatalf("chain across %s = %v, %v", tc.name, got, err)
			}
		})
	}

	// Reused PID whose ticks changed while btime stepped in the opposite
	// direction so wall-clock Seconds and Micros stayed identical: must refuse.
	reusedSameWall := tickLink(700, baseBoot-3_600, 30_025+360_000)
	if reusedSameWall.Seconds != tree()[900].Seconds || reusedSameWall.Micros != tree()[900].Micros {
		t.Fatal("test setup error: expected identical wall-clock seconds and micros")
	}
	reparented := tickLink(500, baseBoot+3_600, 30_025)
	stopped := tickLink(700, baseBoot+3_600, 30_025)
	stopped.State = 'T'
	for _, tc := range []struct {
		name   string
		second *sys.ProcessStart
	}{
		{"reused pid with matching wall clock", &reusedSameWall},
		{"reparented across step", &reparented},
		{"stopped across step", &stopped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := newNativeLinkRunner(t, tree()).then(900, tc.second)
			if got, err := (Observer{Process: runner}).CallerAncestry(soonContext(t), 1000); err == nil {
				t.Fatalf("%s unexpectedly succeeded: %v", tc.name, got)
			}
		})
	}

	// Parent-not-younger-than-child uses ticks even when btime steps between
	// reading child and parent.
	pinned := newNativeLinkRunner(t, map[int]sys.ProcessStart{
		100: tickLink(90, baseBoot, 40_000),
		90:  tickLink(1, baseBoot+3_600, 30_000),
	})
	if chain, err := (Observer{Process: pinned}).PinnedCallerAncestry(soonContext(t), 100); err != nil || len(chain) != 2 {
		t.Fatalf("pinned chain across forward step = %v, %v", chain, err)
	}
	reusedParent := newNativeLinkRunner(t, map[int]sys.ProcessStart{
		100: tickLink(90, baseBoot, 40_000),
		90:  tickLink(1, baseBoot-3_600, 40_001),
	})
	if chain, err := (Observer{Process: reusedParent}).PinnedCallerAncestry(soonContext(t), 100); err == nil {
		t.Fatalf("reused parent with backward step unexpectedly succeeded: %v", chain)
	}
}
