package workspace

import (
	"context"
	"os"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

type nativeTree struct {
	calls []int
	links map[int]processLink
}

func (tree *nativeTree) read(_ context.Context, pid int) (processLink, bool) {
	tree.calls = append(tree.calls, pid)
	link, ok := tree.links[pid]
	return link, ok
}

func treeLink(parent int, start uint64) processLink {
	return processLink{parent: parent, start: sys.ProcessStart{Seconds: start, Precise: true}}
}

// Native tmux/workspace.rs
// capture_native_ancestry_is_shared_and_never_falls_back_per_pane, row for
// row, plus the 64-link bound, a stopped deadline and same-second order.
func TestCaptureAncestryIsSharedAndNeverFallsBackPerPane(t *testing.T) {
	ctx := context.Background()
	tree := &nativeTree{links: map[int]processLink{30: treeLink(20, 3), 31: treeLink(20, 3), 20: treeLink(1, 2), 1: treeLink(0, 1)}}
	ancestry := newCaptureAncestry(tree.read)
	if !ancestry.contains(ctx, 30, 20) || !ancestry.contains(ctx, 31, 20) {
		t.Fatal("pane children are not contained")
	}
	if !slices.Equal(tree.calls, []int{30, 20, 31}) {
		t.Fatalf("calls = %v, want the shared link read once", tree.calls)
	}
	if ancestry.contains(ctx, 99, 20) || ancestry.contains(ctx, 99, 20) {
		t.Fatal("an unreadable link was contained")
	}
	if count := len(slices.DeleteFunc(slices.Clone(tree.calls), func(pid int) bool { return pid != 99 })); count != 1 {
		t.Fatalf("unreadable link read %d times, want once", count)
	}

	reused := &nativeTree{links: map[int]processLink{30: treeLink(20, 3), 20: treeLink(1, 4)}}
	if newCaptureAncestry(reused.read).contains(ctx, 30, 20) {
		t.Fatal("a parent that started after its child (reused pid) was accepted")
	}
	cycle := &nativeTree{links: map[int]processLink{20: treeLink(20, 1)}}
	if newCaptureAncestry(cycle.read).contains(ctx, 20, 1) {
		t.Fatal("a cycle was accepted")
	}
	sameSecond := &nativeTree{links: map[int]processLink{
		30: {parent: 20, start: sys.ProcessStart{Seconds: 5, Micros: 10, Precise: true}},
		20: {parent: 1, start: sys.ProcessStart{Seconds: 5, Micros: 11, Precise: true}},
	}}
	if newCaptureAncestry(sameSecond.read).contains(ctx, 30, 20) {
		t.Fatal("a parent started later within the same second was accepted")
	}
	steppedTicks := &nativeTree{links: map[int]processLink{
		30: {parent: 20, start: sys.ProcessStart{Seconds: 1_700_000_400, Precise: true, Ticks: 40_000, HasTicks: true}},
		20: {parent: 1, start: sys.ProcessStart{Seconds: 1_700_003_900, Precise: true, Ticks: 30_000, HasTicks: true}},
	}}
	if !newCaptureAncestry(steppedTicks.read).contains(ctx, 30, 20) {
		t.Fatal("parent earlier in ticks was rejected after forward wall-clock step")
	}
	reusedTicks := &nativeTree{links: map[int]processLink{
		30: {parent: 20, start: sys.ProcessStart{Seconds: 1_700_000_400, Precise: true, Ticks: 40_000, HasTicks: true}},
		20: {parent: 1, start: sys.ProcessStart{Seconds: 1_699_996_800, Precise: true, Ticks: 40_001, HasTicks: true}},
	}}
	if newCaptureAncestry(reusedTicks.read).contains(ctx, 30, 20) {
		t.Fatal("parent later in ticks was accepted after backward wall-clock step")
	}

	long := &nativeTree{links: map[int]processLink{}}
	for pid := 1000; pid < 1100; pid++ {
		long.links[pid] = treeLink(pid+1, 1)
	}
	if !newCaptureAncestry(long.read).contains(ctx, 1000, 1063) {
		t.Fatal("the 64th link was not reached")
	}
	if newCaptureAncestry(long.read).contains(ctx, 1000, 1064) {
		t.Fatal("a 65th link was walked")
	}

	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if newCaptureAncestry(tree.read).contains(stopped, 30, 20) {
		t.Fatal("a spent deadline was accepted")
	}
}

// The native reader proves this test process is under its parent.
func TestReadNativeProcessLinkReadsThisProcess(t *testing.T) {
	link, ok := readNativeProcessLink(context.Background(), os.Getpid())
	if !ok || link.parent != os.Getppid() {
		t.Fatalf("link = %+v ok=%v, want parent %d", link, ok, os.Getppid())
	}
	if !newCaptureAncestry(readNativeProcessLink).contains(context.Background(), os.Getpid(), os.Getppid()) {
		t.Fatal("this process is not contained by its parent")
	}
}
