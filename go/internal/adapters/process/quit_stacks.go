//go:build darwin || linux

package process

import (
	"net"
	"os"
	"os/signal"
	"runtime"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// DumpStacksOnQuit makes SIGQUIT end this process with the stacks of all
// goroutines, on trace and on stderr. Only a traced test run calls it.
//
// The runtime's own SIGQUIT dump does not reliably hold a goroutine that leaves
// a system call: it can run on and overwrite the stack being printed, which then
// ends early with "unexpected return pc" (#8915). runtime.Stack stops the world.
func DumpStacksOnQuit(trace net.Conn) {
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, sys.QuitSignal)
	go func() {
		<-quit
		stacks := make([]byte, 128*1024)
		stacks = append([]byte("SIGQUIT: stopped\n"), stacks[:runtime.Stack(stacks, true)]...)
		_ = trace.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
		_, _ = trace.Write(stacks)
		_, _ = os.Stderr.Write(stacks)
		os.Exit(2) // As the runtime's dump does.
	}()
}
