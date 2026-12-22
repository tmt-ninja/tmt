//go:build (darwin || linux) && pinnedprocps

package runtime

import (
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// The Docker runner supplies pinned procps. Exposing only ports.Process forces
// the second observer to use ps, while nativeOnlyRunner rejects any fallback.
func pinnedObservers() (Observer, Observer) {
	return Observer{Process: nativeOnlyRunner{}}, Observer{Process: struct{ ports.Process }{process.Runner{}}}
}

func TestPinnedProcpsStoppedAndExitedChildren(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	native, ps := pinnedObservers()
	self := os.Getpid()
	live, err := native.Observe(ctx, self)
	if err != nil || live.State != Alive || !live.Incarnation.Valid() {
		t.Fatalf("native self: %+v, %v", live, err)
	}
	if got, err := ps.Observe(ctx, self); err != nil || got.State != live.State || !got.Incarnation.Same(live.Incarnation) {
		t.Fatalf("ps self: %+v, %v, want %+v", got, err, live)
	}
	child := exec.CommandContext(ctx, "/bin/sh", "-c", "kill -STOP $$")
	home := t.TempDir()
	child.Env = []string{"HOME=" + home, "PATH=" + clitest.ToolPath, "XDG_CONFIG_HOME=" + home + "/config", "TMT_HOME=" + home + "/tmt", "TMT_GO_HOME=" + home + "/go"}
	if err := clitest.Start(child); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if child.ProcessState == nil {
			_ = child.Process.Kill()
			_ = child.Wait()
		}
	}()
	pid := child.Process.Pid
	// Wait for the stopped state through the same bounded native reader.
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		observed, err := native.Observe(ctx, pid)
		if err != nil || (observed.State != Alive && observed.State != Suspended) {
			t.Fatalf("owned child: %+v, %v", observed, err)
		}
		if observed.State == Suspended {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-tick.C:
		}
	}
	starts, err := native.ObserveStarts(ctx, []int{pid})
	if err != nil || len(starts) != 1 || !starts[pid].Valid() {
		t.Fatalf("stopped: %v, %v", starts, err)
	}
	if got, err := ps.ObserveStarts(ctx, []int{pid}); err != nil || !maps.EqualFunc(got, starts, Incarnation.Same) {
		t.Fatalf("ps stopped: %v, %v, want %v", got, err, starts)
	}
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	var exit *exec.ExitError
	if err := child.Wait(); !errors.As(err, &exit) || ctx.Err() != nil {
		t.Fatalf("reap: %v, context %v", err, ctx.Err())
	}
	if got, err := native.Observe(ctx, pid); err != nil || got.State != Gone {
		t.Fatalf("reaped: %+v %v", got, err)
	}
	batch, ok := sys.ReadProcessStarts(ctx, []int{self, pid})
	if !ok || len(batch) != 2 || batch[0].Parent != os.Getppid() || batch[0].Seconds == 0 || batch[1].State != 'X' {
		t.Fatalf("mixed batch: %+v %v", batch, ok)
	}
	if got, err := native.ObserveStarts(ctx, []int{self, pid}); err != nil || len(got) != 1 || !got[self].Same(live.Incarnation) {
		t.Fatalf("mixed starts: %+v %v", got, err)
	}
	if got, err := native.ObserveStarts(ctx, []int{pid}); err != nil || len(got) != 0 {
		t.Fatalf("gone starts: %+v %v", got, err)
	}
}

func TestPinnedProcpsRealAncestry(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	native, ps := pinnedObservers()
	pid := os.Getpid()
	links, err := native.PinnedCallerAncestry(ctx, pid)
	if err != nil || len(links) == 0 || links[0].PID != pid {
		t.Fatalf("native links: %v %v", links, err)
	}
	if got, err := ps.PinnedCallerAncestry(ctx, pid); err != nil || !slices.EqualFunc(got, links, Incarnation.Same) {
		t.Fatalf("ps links: %v %v, want %v", got, err, links)
	}
	plain, err := native.CallerAncestry(ctx, pid)
	if err != nil || len(plain) != len(links)+1 || plain[len(links)] != 1 {
		t.Fatalf("plain chain: %v %v", plain, err)
	}
	for i, link := range links {
		if plain[i] != link.PID || link.PID == 1 {
			t.Fatalf("plain %v, pinned %v", plain, links)
		}
	}
	child := exec.CommandContext(ctx, "/usr/bin/true")
	home := t.TempDir()
	child.Env = []string{"HOME=" + home, "PATH=" + clitest.ToolPath, "XDG_CONFIG_HOME=" + home + "/config", "TMT_HOME=" + home + "/tmt", "TMT_GO_HOME=" + home + "/go"}
	if err := clitest.Run(child); err != nil {
		t.Fatal(err)
	}
	for _, o := range []Observer{native, ps} {
		if _, err := o.PinnedCallerAncestry(ctx, child.Process.Pid); !errors.Is(err, errCallerAncestry) {
			t.Fatalf("reaped ancestry: %v", err)
		}
	}
}
