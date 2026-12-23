//go:build darwin || linux

package runtime

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// exitingParent ends one real process before read number exits.
type exitingParent struct {
	process.Runner
	exits, seen int
	end         func()
}

func (r *exitingParent) NativeProcessStarts(ctx context.Context, pids []int) ([]sys.ProcessStart, bool) {
	r.seen++
	if r.seen == r.exits {
		r.end()
	}
	return r.Runner.NativeProcessStarts(ctx, pids)
}

// The kernel gives a child another parent when its parent exits; the walk
// follows it wherever the exit falls (#8694).
func TestCallerAncestryFollowsARealParentExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	// Before the caller is read, before its parent is read, and after both.
	for exits := 1; exits <= 3; exits++ {
		parent := exec.CommandContext(ctx, "/bin/sh", "-c", "/bin/sleep 30 & echo $!; wait")
		home := t.TempDir()
		parent.Env = []string{"HOME=" + home, "PATH=" + clitest.ToolPath, "XDG_CONFIG_HOME=" + home + "/config", "TMT_HOME=" + home + "/tmt", "TMT_GO_HOME=" + home + "/go"}
		out, err := parent.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := clitest.Start(parent); err != nil {
			t.Fatal(err)
		}
		var child int
		if _, err := fmt.Fscan(out, &child); err != nil || child <= 1 {
			t.Fatalf("child pid %d: %v", child, err)
		}
		orphan, err := os.FindProcess(child)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = orphan.Kill() })
		runner := &exitingParent{exits: exits, end: func() {
			_ = parent.Process.Kill()
			_ = parent.Wait()
		}}
		chain, err := (Observer{Process: runner}).CallerAncestry(ctx, child)
		if err != nil || chain[0] != child || chain[len(chain)-1] != 1 {
			t.Fatalf("exit at read %d: chain %v, %v", exits, chain, err)
		}
		if slices.Contains(chain, parent.Process.Pid) {
			t.Fatalf("exit at read %d: the exited parent is in %v", exits, chain)
		}
	}
}
