//go:build linux

package colabdecoder

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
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
	} else if reason := runtimeCrashAfterLimit(output); reason != "" {
		t.Fatalf("over-budget child did not end in a Go runtime crash after the enforced limit (%s): %+v %.400q", reason, output.Status, diagnostic)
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

// Linux signal numbers; archtest keeps syscall in internal/sys, and this file
// builds only on Linux.
const (
	linuxSIGABRT = 6
	linuxSIGKILL = 9
	linuxSIGSEGV = 11
)

// runtimeCrashAfterLimit requires both an allocation fatal and evidence
// of the allocator in the leading runtime frames. A throw may interrupt
// another throw, and the caller below the allocator can be decoder code.
// The separate GC SIGSEGV case still requires an entirely runtime stack.
func runtimeCrashAfterLimit(output *invoke.Output) string {
	status := output.Status
	switch {
	case status.Signaled && (status.Signal == linuxSIGSEGV || status.Signal == linuxSIGKILL):
	case !status.Signaled && status.Code == 2:
	default:
		return "exit status is not a Go runtime crash"
	}
	if len(output.Stdout) != 0 {
		return "stdout is not empty"
	}
	diagnostic := string(output.Stderr)
	for _, refused := range []string{"memory limit unavailable", "decoder memory limit failed", "decoder rejected"} {
		if strings.Contains(diagnostic, refused) {
			return "stderr names " + refused
		}
	}
	first, _, _ := strings.Cut(diagnostic, "\n")
	if first == "SIGSEGV: segmentation violation" {
		if !firstStackInRuntime(diagnostic, false) {
			return "the SIGSEGV report's first stack is not all in package runtime"
		}
		return ""
	}
	// A throw nested in another throw prints the prefix again, so the
	// allocation failure may follow any number of "fatal error: " prefixes.
	fatal := false
	for {
		rest, ok := strings.CutPrefix(first, "fatal error: ")
		if !ok {
			break
		}
		first, fatal = rest, true
	}
	allocation := strings.Contains(first, "out of memory") || strings.Contains(first, "cannot allocate memory")
	if !fatal || !allocation {
		return "stderr does not start with a runtime allocation failure or a SIGSEGV report"
	}
	if !firstStackInRuntime(diagnostic, true) {
		return "allocation fatal lacks a leading runtime allocator frame"
	}
	return ""
}

// Inspect only the first stack. For an allocation fatal, the runtime
// prefix must reach an allocator before any application frame.
func firstStackInRuntime(diagnostic string, requireAllocator bool) bool {
	lines := strings.Split(diagnostic, "\n")
	start := -1
	for i, line := range lines {
		if line == "runtime stack:" || (strings.HasPrefix(line, "goroutine ") && strings.HasSuffix(line, ":")) {
			start = i + 1
			break
		}
	}
	if start < 0 {
		return false
	}
	frames := 0
	for _, line := range lines[start:] {
		if line == "" {
			break
		}
		if strings.HasPrefix(line, "\t") {
			continue
		}
		frame, ok := strings.CutPrefix(line, "runtime.")
		if !ok {
			return false
		}
		if requireAllocator && allocatorFrame(frame) {
			return true
		}
		frames++
	}
	return !requireAllocator && frames > 0
}

func allocatorFrame(frame string) bool {
	// Match function families, never arguments, file paths or later stacks.
	function, heap := strings.CutPrefix(frame, "(*mheap).")
	name, _, ok := strings.Cut(function, "(")
	if !ok {
		return false
	}
	if heap {
		return strings.HasPrefix(name, "alloc") || name == "grow" || name == "sysAlloc"
	}
	return strings.HasPrefix(name, "mallocgc") ||
		strings.HasPrefix(name, "persistentalloc") || strings.HasPrefix(name, "newArena") ||
		strings.HasPrefix(name, "sysAlloc") || strings.HasPrefix(name, "sysMap") || name == "stackalloc"
}

// TestRuntimeCrashAfterLimitAcceptsOnlyTheObservedProperty runs everywhere:
// the observed endings are accepted and every near miss is refused.
func TestRuntimeCrashAfterLimitAcceptsOnlyTheObservedProperty(t *testing.T) {
	// Observed on hosted ubuntu-latest, Go 1.27.4. The crash depends on
	// which allocation first reaches RLIMIT_DATA.
	//
	// MG 49026092790, job 150799008687: out of memory allocating heap arena
	// metadata in runtime.(*mheap).sysAlloc (first 400 bytes as logged).
	const metadata = "fatal error: out of memory allocating heap arena metadata\n\nruntime stack:\nruntime.throw({0x6ab75d?, 0x4000000?})\n\t/opt/hostedtoolcache/go/1.27.4/x64/src/runtime/panic.go:1245 +0x48 fp=0x7ffeac2a8eb0 sp=0x7ffeac2a8e80 pc=0x48aa68\nruntime.(*mheap).sysAlloc(0x9909e0, 0x7ffeac2a8ef0?, 0x9a0be8, 0x9a0c10)\n\t/opt/hostedtoolcache/go/1.27.4/x64/src/runtime/malloc.go:884 +0x32d fp=0x7ffeac2a8f60 sp=0x7ffeac"
	// Gate 1 runs on 6ac58418d2: heap out of memory.
	const heap = "fatal error: runtime: out of memory\n\nruntime stack:\nruntime.throw({0x6a53e9?, 0x0?})\n\t/go/src/runtime/panic.go:1245 +0x48\nruntime.(*mheap).sysAlloc(0x0)\n\t/go/src/runtime/malloc.go:1 +0x1\n\ngoroutine 1 gp=0x1 m=0 mp=0x1 [running]:\nmain.main()\n"
	// MG 48931615677, job 150495125601: persistentalloc cannot allocate memory.
	const persistent = "fatal error: runtime: cannot allocate memory\n\nruntime stack:\nruntime.throw({0x6a53e9?, 0xffffffffffffc040?})\n\t/go/src/runtime/panic.go:1245 +0x48\nruntime.persistentalloc1(0x0)\n\t/go/src/runtime/malloc.go:1 +0x1\n"
	// MG 48951381128: newArenaMayUnlock cannot allocate memory on a decoder goroutine.
	const arena = "fatal error: runtime: cannot allocate memory\nfatal error: runtime: cannot allocate memory\n\ngoroutine 18 gp=0x1 m=0 mp=0x1 [running]:\nruntime.throw({0x6a6518?, 0x5?})\n\t/go/src/runtime/panic.go:1245 +0x48\nruntime.newArenaMayUnlock()\n\t/go/src/runtime/mheap.go:3013 +0xa5\nruntime.mallocgc(0x0)\n\t/go/src/runtime/malloc.go:1 +0x1\ngithub.com/ygo.(*Doc).integrate(0x0)\n\t/y\n"
	// MG 48980285721, job 150652683051: nested throws double the fatal prefix.
	const doubled = "fatal error: fatal error: runtime: cannot allocate memory\nruntime: cannot allocate memory\n\ngoroutine 1 gp=0x1 m=0 mp=0x1 [running]:\nruntime.throw({0x6a6518?, 0x5?})\n\t/go/src/runtime/panic.go:1245 +0x48\nruntime.newArenaMayUnlock()\n"
	// Run 48934127541, job 150504122816: Green Tea GC SIGSEGV in (*spanQueue).tryDrain after a failed allocation.
	const gc = "SIGSEGV: segmentation violation\nPC=0x434e1c m=5 sigcode=1 addr=0x0\n\ngoroutine 0 gp=0x2dfd41e43c0 m=5 mp=0x2dfd3ea3008 [idle]:\nruntime.(*spanQueue).tryDrain(0x72fd00002000?)\n\t/go/src/runtime/mgcmark_greenteagc.go:520 +0x5c\nruntime.(*spanQueue).drain(0x2dfd3e8b278, 0x80)\n\t/go/src/runtime/mgcmark_greenteagc.go:1 +0x1\n"
	crash := invoke.ExitStatus{Code: 2}
	for _, row := range []struct {
		name   string
		output invoke.Output
		want   bool
	}{
		{"heap arena metadata", invoke.Output{Status: crash, Stderr: []byte(metadata)}, true},
		{"decoder above allocator", invoke.Output{Status: crash, Stderr: []byte(strings.Replace(heap, "runtime.throw", "main.decode", 1))}, false},
		{"non-allocation fatal in allocator", invoke.Output{Status: crash, Stderr: []byte(strings.Replace(heap, "out of memory", "unexpected return pc", 1))}, false},
		{"metadata exit 1", invoke.Output{Status: invoke.ExitStatus{Code: 1}, Stderr: []byte(metadata)}, false},
		{"mallocgc", invoke.Output{Status: crash, Stderr: []byte(strings.Replace(heap, "runtime.(*mheap).sysAlloc", "runtime.mallocgc", 1))}, true},
		{"heap free is not allocation", invoke.Output{Status: crash, Stderr: []byte(strings.Replace(heap, "sysAlloc", "freeSpan", 1))}, false},
		{"no allocator", invoke.Output{Status: crash, Stderr: []byte(strings.Replace(heap, "runtime.(*mheap).sysAlloc", "runtime.schedule", 1))}, false},
		{"allocator only in later stack", invoke.Output{Status: crash, Stderr: []byte(strings.Replace(heap, "runtime.(*mheap)", "\ngoroutine 2 [running]:\nruntime.(*mheap)", 1))}, false},
		{"missing stack", invoke.Output{Status: crash, Stderr: []byte("fatal error: runtime: out of memory\n")}, false},
		{"heap out of memory", invoke.Output{Status: crash, Stderr: []byte(heap)}, true},
		{"persistentalloc", invoke.Output{Status: crash, Stderr: []byte(persistent)}, true},
		{"arena on a decoder goroutine", invoke.Output{Status: crash, Stderr: []byte(arena)}, true},
		{"nested throw doubles the prefix", invoke.Output{Status: crash, Stderr: []byte(doubled)}, true},
		{"Green Tea GC SIGSEGV", invoke.Output{Status: crash, Stderr: []byte(gc)}, true},
		{"killed by SIGSEGV", invoke.Output{Status: invoke.ExitStatus{Signal: linuxSIGSEGV, Signaled: true}, Stderr: []byte(gc)}, true},
		{"killed by SIGKILL", invoke.Output{Status: invoke.ExitStatus{Signal: linuxSIGKILL, Signaled: true}, Stderr: []byte(heap)}, true},
		{"exit 1", invoke.Output{Status: invoke.ExitStatus{Code: 1}, Stderr: []byte(heap)}, false},
		{"killed by SIGABRT", invoke.Output{Status: invoke.ExitStatus{Signal: linuxSIGABRT, Signaled: true}, Stderr: []byte(heap)}, false},
		{"reply frame", invoke.Output{Status: crash, Stdout: []byte{0}, Stderr: []byte(heap)}, false},
		{"limit never installed", invoke.Output{Status: crash, Stderr: []byte("memory limit unavailable\n" + heap)}, false},
		{"limit install failed later", invoke.Output{Status: crash, Stderr: []byte(heap + "decoder memory limit failed\n")}, false},
		{"caps refused", invoke.Output{Status: crash, Stderr: []byte(heap + "decoder rejected\n")}, false},
		{"Go panic", invoke.Output{Status: crash, Stderr: []byte("panic: boom\n\ngoroutine 1 [running]:\nmain.main()\n")}, false},
		{"SIGSEGV in decoder code", invoke.Output{Status: crash, Stderr: []byte("SIGSEGV: segmentation violation\nPC=0x1 m=0 sigcode=1 addr=0x0\n\ngoroutine 1 gp=0x1 m=0 mp=0x1 [running]:\nruntime.sigpanic()\n\t/x\ngithub.com/ygo.(*Doc).apply(0x0)\n\t/y\n")}, false},
		{"doubled prefix on another fatal error", invoke.Output{Status: crash, Stderr: []byte("fatal error: fatal error: runtime: unexpected return pc\n")}, false},
		{"allocation failure without the prefix", invoke.Output{Status: crash, Stderr: []byte("runtime: cannot allocate memory\n")}, false},
		{"doubled prefix exiting 1", invoke.Output{Status: invoke.ExitStatus{Code: 1}, Stderr: []byte(doubled)}, false},
		{"other runtime fatal error", invoke.Output{Status: crash, Stderr: []byte("fatal error: runtime: unexpected return pc\n\ngoroutine 1 [running]:\nruntime.throw()\n")}, false},
		{"allocation failure not on the first line", invoke.Output{Status: crash, Stderr: []byte("ygo: decoding\n" + heap)}, false},
		{"SIGSEGV report without a stack", invoke.Output{Status: crash, Stderr: []byte("SIGSEGV: segmentation violation\nPC=0x1 m=0 sigcode=1 addr=0x0\n")}, false},
	} {
		reason := runtimeCrashAfterLimit(&row.output)
		if (reason == "") != row.want {
			t.Errorf("%s: reason %q, want accepted=%v", row.name, reason, row.want)
		}
	}
}
