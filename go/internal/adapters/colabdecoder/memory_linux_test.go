//go:build linux

package colabdecoder

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// overBudgetRuns nested maps integrate to about 506 bytes each in ygo
// (calibrated in budget, linear from 100,000 to 300,000), about 660 MB: over
// the child's 512 MiB data limit from a fixed 7.8 MB input well inside the
// 24 MiB state cap. They come in two consecutive updates: ygo decodes at most
// 1<<20 structs from one, which alone stays under the limit.
const overBudgetPerUpdate = 650_000
const overBudgetRuns = 1_300_000

// TestOverBudgetInputEndsTheChildBeforeOwnerReuse is gate 1. A fixed input
// the caps admit drives the child past its data limit: it ends with the Go
// runtime's out-of-memory failure and no result, is reaped, leaks no
// descriptor, and the same owner then decodes under the limit.
func TestOverBudgetInputEndsTheChildBeforeOwnerReuse(t *testing.T) {
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only row (memory boundary): it drives a decoder child past its 512 MiB data limit, so it runs only on the hosted Linux runner")
	}
	input := nestedMapUpdates(overBudgetRuns, overBudgetPerUpdate)
	if size := len(input[0]) + len(input[1]); size > MaxStateBytes {
		t.Fatalf("the over-budget input is %d bytes, past the state cap", size)
	}
	fixture := newChildFixture(t, "")
	descriptors := openDescriptors(t)
	output, failure := runChild(fixture.program, contentFrame(input...), time.Minute)
	if failure != nil {
		t.Fatalf("over-budget child did not end by itself: %v", failure)
	}
	assertGone(t, fixture.recordedPID(t))
	diagnostic := string(output.Stderr)
	if output.Status.Success() || len(output.Stdout) != 0 {
		t.Fatalf("over-budget child returned a result: %+v %q", output.Status, output.Stdout)
	}
	if raceBuild {
		// A race-instrumented child runs without the limit: the caps and the
		// projection still refuse the input.
		if !strings.Contains(diagnostic, "decoder rejected") {
			t.Fatalf("race child diagnostic = %q", diagnostic)
		}
	} else if !endedAtDataLimit(diagnostic) {
		t.Fatalf("over-budget child did not end at its data limit: %.400q", diagnostic)
	}

	owner, err := NewOwner(fixture.program)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.SetDeadline(time.Minute); err != nil {
		t.Fatal(err)
	}
	fixture.forget(t)
	if _, err := owner.Decode(Batch{Namespace: "content", Updates: input}, nil); !errors.Is(err, ErrRejected) {
		t.Fatalf("owner decode of the over-budget input = %v; want rejected", err)
	}
	assertGone(t, fixture.recordedPID(t))
	reply, err := owner.Decode(Batch{Namespace: "content", Updates: [][]byte{interleavedText(1000)}}, nil)
	if err != nil {
		t.Fatalf("owner not reusable after the memory failure: %v", err)
	}
	assertGone(t, reply.ChildPID)
	if want := memoryEnforced; !raceBuild && reply.MemoryLimit != want {
		t.Fatalf("memory limit = %q; want %q", reply.MemoryLimit, want)
	}
	if after := openDescriptors(t); after != descriptors {
		t.Fatalf("descriptors leaked: %d before, %d after", descriptors, after)
	}
}

// endedAtDataLimit reports a child whose whole diagnostic is one of the Go
// runtime's allocation-failure fatals. The runtime throws "out of memory"
// from the heap and "cannot allocate memory" from persistentalloc, depending
// on which allocation meets RLIMIT_DATA first. That it is the first line also
// proves the child installed the limit before it read the input: a child
// without it writes "memory limit unavailable" or "decoder memory limit
// failed" before anything else.
func endedAtDataLimit(diagnostic string) bool {
	for _, fatal := range []string{
		"fatal error: runtime: out of memory\n",
		"fatal error: runtime: cannot allocate memory\n",
	} {
		if strings.HasPrefix(diagnostic, fatal) {
			return true
		}
	}
	return false
}
