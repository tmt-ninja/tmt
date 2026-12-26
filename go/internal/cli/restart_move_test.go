//go:build darwin || linux

package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// A new place that did not answer may still start its agent. Starting the old
// one again as well would put two agents into one conversation.
func TestAMemberDoesNotGoBackWhileItsNewStartMayStillCome(t *testing.T) {
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app := systemApplication()
	app.store = store
	worker := &restartWorker{app: app, root: root, operationID: "operation", self: ownNoticeProcess(t.Context()), unconfirmed: true}
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		worker.id = core.IdentityID(talkUUID())
		if err := tx.Identities().Insert(core.Identity{ID: worker.id, Name: "worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}, 1); err != nil {
			return err
		}
		return writeOperation(tx, worker.id, &core.MemberOperation{ID: "operation", Kind: core.MemberRestart, State: core.OperationStarting,
			Driver: core.DriverCodex, From: core.DriverCodex, Host: core.HeadlessHost, FromHost: "tmux", Stopped: true, Worker: worker.self})
	}); err != nil {
		t.Fatal(err)
	}
	failure := worker.goBack(t.Context(), bindingFailure("LAUNCH_FAILED", "No new agent was started.", 1))
	if !strings.Contains(failure.Message, "may still come") || !strings.HasSuffix(failure.Message, " restart -- worker") {
		t.Fatal(failure.Message)
	}
	if view, err := worker.view(t.Context()); err != nil || view.operation.Back {
		t.Fatalf("it went back: %+v, %v", view, err)
	}
}
