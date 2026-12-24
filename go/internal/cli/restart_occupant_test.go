//go:build darwin || linux

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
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

// A new agent that fails at once is the operation's to tell; the command fails
// only for an old agent that stays.
func TestOnlyAnOldAgentThatStaysRefusesARestart(t *testing.T) {
	store, err := storage.Open(t.Context(), storagetest.Seed(t, filepath.Join(t.TempDir(), "state")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	self, err := (runtime.Observer{Process: process.Runner{}}).Observe(t.Context(), os.Getpid())
	if err != nil || !self.Incarnation.Valid() {
		t.Fatalf("own process: %+v, %v", self, err)
	}
	stays := &core.ProcessIncarnation{PID: uint64(os.Getpid()), StartIdentity: self.Incarnation.Start}
	gone := &core.ProcessIncarnation{PID: uint64(os.Getpid()), StartIdentity: "ps-v1:Sat Jan 01 00:00:00 2000"}
	app := application{store: store}
	operation := core.MemberOperation{ID: "d092a9fe-c775-455d-9217-135450d5061a", Kind: core.MemberRestart, State: core.OperationFailed,
		Driver: core.DriverClaude, From: core.DriverClaude, Reason: "It failed.", RequestedAtMs: 1789000000000, SinceMs: 1789000000000}
	id := core.IdentityID("60000000-0000-4000-8000-000000000010")
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		if err := tx.Identities().Insert(core.Identity{ID: id, Name: "worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}, 1000); err != nil {
			return err
		}
		return writeOperation(tx, id, &operation)
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		old  *core.ProcessIncarnation
		want string
	}{{"stays", stays, "It failed."}, {"gone", gone, ""}, {"none", nil, ""}} {
		operation.Runtime = tc.old
		if got := app.refusedRestart(t.Context(), id, operation); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
