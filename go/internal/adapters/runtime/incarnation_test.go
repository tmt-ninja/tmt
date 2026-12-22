//go:build darwin || linux

package runtime

import (
	"bufio"
	"context"
	"os/exec"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
)

func TestPSV1Observation(t *testing.T) {
	expected := Incarnation{PID: 42, Start: "ps-v1:Sat Jan 1 00:00:00 2000"}
	for _, tc := range []struct {
		output string
		state  State
		match  State
	}{
		{"Sat Jan  1 00:00:00 2000 S+", Alive, Alive},
		{"Sat Jan  1 00:00:00 2000 T", Suspended, Unknown},
		{"Sat Jan  1 00:00:00 2000 t", Suspended, Unknown},
		{"Sun Jan  2 00:00:00 2000 T", Suspended, Gone},
		{"Sat Jan  1 00:00:00 2000 Z", Gone, Gone},
		{"Sat Jan  1 00:00:00 2000 ?E", Gone, Gone},
		{"Sat Jan  1 00:00:00 2000 X", Gone, Gone},
		{"Sat Jan  1 00:00:00 2000 ?", Unknown, Unknown},
		{"Sat Jan  1 00:00:00 2000 S\nSat Jan  1 00:00:00 2000 R", Unknown, Unknown},
		{"Sat Jan  1 00:00:00 2000 S\xff", Unknown, Unknown},
		{"", Unknown, Unknown},
	} {
		got := parse(expected.PID, []byte(tc.output), false)
		if got.State != tc.state || got.Match(expected) != tc.match {
			t.Errorf("parse(%q) = %+v, match %v", tc.output, got, got.Match(expected))
		}
		if tc.match == Alive && !got.Incarnation.Same(expected) {
			t.Errorf("start token = %q, want %q", got.Incarnation.Start, expected.Start)
		}
	}
}

func TestOwnedExecChildRetainsStartEvidenceWithoutAuthorizingDelivery(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	observer := Observer{Process: process.Runner{}}
	child := exec.CommandContext(ctx, "/bin/sh", "-c", `exec /usr/bin/awk 'BEGIN { print "ready"; fflush(); getline; exit 23 }'`)
	input, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = input.Close()
		if child.ProcessState == nil {
			_ = child.Process.Kill()
			_ = child.Wait()
		}
	})
	if line, err := bufio.NewReader(output).ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatalf("exec readiness = %q, %v", line, err)
	}
	live, err := observer.ObserveOwnedChild(ctx, child.Process)
	if err != nil || live.State != Alive || !live.Incarnation.Valid() || live.Incarnation.PID != child.Process.Pid {
		t.Fatalf("owned live observation = %+v, %v", live, err)
	}
	if err := input.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		exited, err := observer.ObserveOwnedChild(ctx, child.Process)
		if err != nil {
			t.Fatal(err)
		}
		if exited.State == UnreapedZombie {
			if exited.Incarnation.PID != live.Incarnation.PID || exited.Incarnation.Start != live.Incarnation.Start || exited.Match(live.Incarnation) != Unknown {
				t.Fatalf("owned exited observation = %+v, live = %+v", exited, live)
			}
			break
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatalf("child did not exit: %+v", exited)
		}
	}
	ordinary, err := observer.Observe(ctx, child.Process.Pid)
	if err != nil || ordinary.Match(live.Incarnation) != Gone {
		t.Fatalf("ordinary exited observation = %+v, %v", ordinary, err)
	}
	if err := child.Wait(); process.ForegroundExit(err) != 23 {
		t.Fatalf("owned child exit = %v", err)
	}
}

func TestOwnedPSV1KeepsExitingAndStoppedEvidence(t *testing.T) {
	for status, state := range map[string]State{"Z": UnreapedZombie, "?E": UnreapedZombie, "T": Suspended} {
		got := parse(42, []byte("Sat Jan  1 00:00:00 2000 "+status), true)
		if got.State != state || !got.Incarnation.Valid() || got.Match(got.Incarnation) != Unknown {
			t.Errorf("owned %s observation = %+v", status, got)
		}
	}
}
