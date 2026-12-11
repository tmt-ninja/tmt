//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

// Native pty/supervisor.rs run (:525-528) reaps the program and records its
// end (ended_with :576-600: at most 256 drains, the Exited broadcast, then
// `self.ended = Some(exit)`) before it serves another client, whatever any
// client reads. So once the program's pid is gone, Inspect answers ended
// (TUI G3: `tmt rm --force` right after a member's program exits). A caller
// observes the exited program gone while it is still an unreaped zombie of
// the supervisor (runtime.Observer: an unowned zombie is Gone); native's
// next wake reaps it before the control is answered, Go reaped only on its
// 200 ms tick. Here an attached client also stops reading while a job the
// program left behind still writes; the answer is ended within the bound.
func TestMemberInspectAnswersEndedAfterTheReapWhileAClientStopsReading(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	size := ptyprotocol.Size{Cols: 80, Rows: 24}
	jobPID := filepath.Join(t.TempDir(), "job.pid")
	member, err := startMemberProcess(ctx, shortMemberRoot(t), "ending", size, ports.ProcessSpec{
		Path: "/bin/sh", Args: []string{"-c", `(head -c 1048576 /dev/zero | tr '\000' x) & echo $! > "$1"; read _; exit 3`, "sh", jobPID},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if data, err := os.ReadFile(jobPID); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && pid > 1 {
				if job, err := os.FindProcess(pid); err == nil {
					_ = job.Kill()
				}
			}
		}
	})
	address := member.socket.listener.Addr().(*net.UnixAddr)
	served := make(chan error, 1)
	go func() { served <- member.serve(ctx, size) }()
	defer func() {
		cancel()
		select {
		case err := <-served:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("member service did not stop")
		}
	}()
	stalled := connectMemberService(t, address)
	// The stalled client never reads again; the program ends on its input.
	sendMemberFrame(t, stalled, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("\r")})
	asker := connectMemberService(t, address)
	observer := runtime.Observer{Process: process.Runner{}}
	program := member.child.pid
	for {
		observed, err := observer.Observe(ctx, program)
		if err == nil && observed.State == runtime.Gone {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("the program never ended")
		}
		time.Sleep(5 * time.Millisecond)
	}
	asked := time.Now()
	state := memberControl(t, asker, ptyprotocol.Control{Tag: ptyprotocol.ControlInspect})
	if state.Ended == nil || *state.Ended != (ptyprotocol.Exit{Kind: ptyprotocol.ExitCode, Value: 3}) {
		t.Fatalf("inspect once the program is gone = %+v, want ended (code 3) as native", state)
	}
	if waited := time.Since(asked); waited > 3*time.Second {
		t.Fatalf("inspect once the program is gone took %v, want the bounded drain only", waited)
	}
}
