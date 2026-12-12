package operations

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// The external integration test imports control, which itself uses operations.
// Share the signed door and process fixture without a production dependency.
type ControlHold struct {
	Store                                    *remotestore.Store
	Sessions                                 *session.Sessions
	Approval                                 *Approval
	Window, Machine, ID, Recipient, ClientID string
	Sends                                    func() int
	Phase                                    func() string
}

func NewControlHold(t *testing.T, root string) ControlHold {
	t.Helper()
	d := newOwnerDoor(t, doorOptions{mode: "hold", root: root})
	core := newCoreFixture(t)
	ops := core.operations()
	id, recipient := remoteprotocol.NewID(), remoteprotocol.NewID()
	sid := d.open()
	if v := d.append(ops, d.sendWire(sid, 1, id, recipient, "frozen")); v["state"] != "held" {
		t.Fatal(v)
	}
	if v := d.append(ops, d.wire(sid, 2, "approve", mustJSON(object_("operationId", id)))); path(v, "error", "code") != "REMOTE_INPUT_INVALID" {
		t.Fatal(v)
	}
	assertUndispatched(t, core)
	return ControlHold{d.store, d.sessions, NewApproval(d.sessions, ops), d.window, d.id, id, recipient, d.grant.ClientID, core.sends, func() string { return d.owned(id).Phase }}
}
