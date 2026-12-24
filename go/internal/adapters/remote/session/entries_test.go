package session

import (
	"bytes"
	"crypto/ed25519"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

const testNetwork = "https://desk.example"

// bothEntries are the two entries of one Remote on one store, each with a browser
// that is paired there: the owner's own one and one of a network owner.
type bothEntries struct {
	t              *testing.T
	local, network *ownerDoor
}

func newEntries(t *testing.T) *bothEntries {
	t.Helper()
	local := newOwnerDoor(t, doorOptions{kind: "browser"})
	if err := local.store.BindOrigin(t.Context(), testNetwork, false); err != nil {
		t.Fatal(err)
	}
	network := *local
	e := &bothEntries{t: t, local: local, network: &network}
	network.grant.Origin = testNetwork
	network.sessions, network.window = e.serve(testNetwork)
	e.claim(&network, nil, remotestore.InviteRequest{Name: "Pat", Role: "owner"}, 48)
	return e
}

func (e *bothEntries) serve(origin string) (*Sessions, string) {
	e.t.Helper()
	machine, err := e.local.store.Machine(e.t.Context())
	if err != nil {
		e.t.Fatal(err)
	}
	window := remoteprotocol.NewID()
	return New(Config{MachineID: machine.ID, WindowID: window, DoorOrigin: origin, CookiePath: machine.RoutePrefix + "/x/",
		Key: e.local.machine, Store: e.local.store, Idle: Idle, Clock: e.local.clock.Now, SessionLimit: func() *int { return nil }}), window
}

// claim gives the door d a new key and the grant that an invitation of actor gives.
func (e *bothEntries) claim(d *ownerDoor, actor *remoteprotocol.Grant, in remotestore.InviteRequest, seed byte) remotestore.Claim {
	e.t.Helper()
	ctx := e.t.Context()
	invite, err := d.store.Invite(ctx, testNetwork, actor, in)
	if err != nil {
		e.t.Fatal(err)
	}
	code, err := remoteprotocol.ParsePairingCode(invite.Secret)
	if err != nil {
		e.t.Fatal(err)
	}
	d.key = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
	claim, err := d.store.ClaimInvite(ctx, remoteprotocol.Enrollment{MachineID: d.id, WindowID: d.window, OfferID: invite.ID, Origin: testNetwork,
		Kind: "browser", Name: "Laptop", PublicKey: [32]byte(d.key.Public().(ed25519.PublicKey))}, code, d.machine.Public())
	if err != nil {
		e.t.Fatal(err)
	}
	d.grant = claim.Grant
	return claim
}

// again is the next run on the same files. After a crash nothing of the run
// before was ended: its sessions are still in the store as live ones.
func (e *bothEntries) again(crash bool) {
	e.t.Helper()
	ctx := e.t.Context()
	doors := []*ownerDoor{e.local, e.network}
	if !crash {
		for _, d := range doors {
			d.sessions.Shutdown(ctx)
		}
	}
	if err := e.local.store.Close(); err != nil {
		e.t.Fatal(err)
	}
	store, err := remotestore.OpenServing(ctx, e.local.root)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = store.Close() })
	if err := store.ForgetSessions(ctx); err != nil {
		e.t.Fatal(err)
	}
	e.local.store, e.network.store = store, store
	for _, d := range doors {
		before := d.window
		if d.sessions, d.window = e.serve(d.grant.Origin); d.window == before {
			e.t.Fatal("the next run has the same window")
		}
	}
}

func TestSessionsOfBothEntriesOutliveTheCleanupAndEndWithTheirRun(t *testing.T) {
	ctx := t.Context()
	e := newEntries(t)
	doors := []struct {
		name, operation string
		door            *ownerDoor
	}{{"loopback", "capabilities", e.local}, {"network", "network.status", e.network}}
	type kept struct{ cookie, session, window string }
	signIn := func() []kept {
		var all []kept
		for _, entry := range doors {
			cookie, session := entry.door.browserCookie()
			entry.door.admitOnce(entry.door.wire(session, "1", entry.operation, []byte("{}")))
			all = append(all, kept{cookie, session, entry.door.window})
		}
		return all
	}
	for _, crash := range []bool{false, true} {
		old := signIn()
		e.local.clock.Advance(MaintenanceInterval)
		for _, entry := range doors {
			if err := entry.door.sessions.Maintain(ctx); err != nil {
				t.Fatal(err)
			}
		}
		for i, entry := range doors {
			if _, ok := entry.door.sessions.Context(ctx, &old[i].cookie); !ok {
				t.Fatalf("%s: the cleanup ended a live cookie", entry.name)
			}
			entry.door.admitOnce(entry.door.wire(old[i].session, "2", entry.operation, []byte("{}")))
		}
		e.again(crash)
		refused := func(when string) {
			t.Helper()
			for i, entry := range doors {
				d := entry.door
				if _, ok := d.sessions.Context(ctx, &old[i].cookie); ok {
					t.Fatalf("%s, crash %t, %s: an old cookie was admitted", entry.name, crash, when)
				}
				if _, ok := d.sessions.ContextFor(ctx, &old[i].cookie, &old[i].session); ok {
					t.Fatalf("%s, crash %t, %s: an old cookie was admitted with its session", entry.name, crash, when)
				}
				live := d.window
				for _, window := range []string{live, old[i].window} {
					d.window = window
					if !d.unauthenticated(d.admit(d.wire(old[i].session, "3", entry.operation, []byte("{}")))) {
						t.Fatalf("%s, crash %t, %s: an old session was answered", entry.name, crash, when)
					}
				}
				d.window = live
			}
		}
		refused("before a new sign-in")
		// The devices keep their access, and their new sessions do not wake the old ones.
		signIn()
		refused("after a new sign-in")
	}
}

func TestAReplacedBrowserStaysOutOfTheNextRun(t *testing.T) {
	ctx := t.Context()
	e := newEntries(t)
	old := *e.network
	cookie, _ := old.browserCookie()
	member, err := old.store.Principal(ctx, old.grant)
	if err != nil {
		t.Fatal(err)
	}
	if claim := e.claim(e.network, &old.grant, remotestore.InviteRequest{Self: true, Rotate: true}, 49); claim.Replaced != old.grant.ClientID {
		t.Fatalf("replaced = %q; want %q", claim.Replaced, old.grant.ClientID)
	}
	old.sessions.EndDevice(ctx, old.grant.ClientID)

	window := old.window
	e.again(false)
	old.store, old.sessions, old.window = e.network.store, e.network.sessions, e.network.window
	if old.window == window {
		t.Fatal("the next run has the same window")
	}
	refused := func(when string) {
		t.Helper()
		if _, ok := old.sessions.Context(ctx, &cookie); ok {
			t.Fatalf("%s: the old cookie was admitted", when)
		}
		if code := old.openCode(old.openWire()); code != "REMOTE_DEVICE_REVOKED" {
			t.Fatalf("%s: the old key in the live window = %q", when, code)
		}
	}
	refused("before the new sign-in")
	fresh, _ := e.network.browserCookie()
	admitted, ok := e.network.sessions.Context(ctx, &fresh)
	if !ok || admitted.Context.MemberID != member.ID || admitted.Context.DeviceID == old.grant.ClientID {
		t.Fatalf("the new key = %+v, %t; want the member %s", admitted.Context, ok, member.ID)
	}
	refused("after the new sign-in")
}
