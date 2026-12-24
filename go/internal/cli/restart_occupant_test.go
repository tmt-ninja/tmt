//go:build darwin || linux

package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// What cannot be read may be a program at work: a start never takes such a
// terminal for a free one while its supervisor runs (#9080).
func TestATerminalThatCannotBeReadIsNotFree(t *testing.T) {
	self, err := (runtime.Observer{Process: process.Runner{}}).Observe(t.Context(), os.Getpid())
	if err != nil || !self.Incarnation.Valid() {
		t.Fatalf("own process: %+v, %v", self, err)
	}
	dir := t.TempDir()
	identity := core.Identity{ID: "60000000-0000-4000-8000-000000000010", Name: "worker", CanonicalName: "worker"}
	for name, start := range map[string]string{"running": self.Incarnation.Start, "gone": "ps-v1:Sat Jan 01 00:00:00 2000"} {
		t.Run(name, func(t *testing.T) {
			binding := &core.Binding{IdentityID: identity.ID, PaneID: "pty_0123456789abcdef0123456789abcdef",
				Server: core.ServerEvidence{Host: "pty", Socket: dir + "/none.sock", PID: uint64(os.Getpid()), StartTime: start}}
			free, failure := application{}.terminalOccupant(t.Context(), home.Root{Dir: dir}, identity, binding, "tmt restart -- worker",
				func(string) personAnswer { t.Error("asked about a terminal that was not read"); return saidYes })
			if free != nil || (failure != nil) != (name == "running") {
				t.Fatalf("free %t, failure %+v", free != nil, failure)
			}
			if failure != nil && (failure.Code != "TERMINAL_UNREADABLE" || !strings.Contains(failure.Message, "could not be read. Nothing was ended.")) {
				t.Fatalf("failure %+v", failure)
			}
		})
	}
}
