package remotestore

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// The owner gives the manage right to one confirmed browser here. Role and
// confirmation do not bring it, and an invitation lives as long as the right.
func TestOnlyAConfirmedBrowserOfAnOwnerCanManage(t *testing.T) {
	ctx := t.Context()
	f := household(t)
	if err := f.BindOrigin(ctx, testOrigin, false); err != nil {
		t.Fatal(err)
	}
	// join claims an invitation; the device's ID is the invitation's.
	join := func(inv Invitation) error {
		t.Helper()
		code, err := remoteprotocol.ParsePairingCode(inv.Secret)
		if err != nil {
			t.Fatal(err)
		}
		offer, err := f.Offer(ctx, testOrigin, code)
		if err != nil {
			t.Fatal(err)
		}
		e := remoteprotocol.Enrollment{MachineID: f.request.RemoteID, OfferID: inv.ID, Origin: testOrigin, Kind: offer.Kind, Name: "Laptop"}
		copy(e.PublicKey[:], inv.ID)
		if offer.Confirm {
			if err := f.ConfirmInvite(ctx, inv.ID, e.PublicKey); err != nil {
				t.Fatal(err)
			}
		}
		_, err = f.ClaimInvite(ctx, e, code, [32]byte{})
		return err
	}
	invite := func(in InviteRequest) Invitation {
		t.Helper()
		inv, err := f.Invite(ctx, testOrigin, nil, in)
		if err != nil {
			t.Fatal(err)
		}
		return inv
	}
	device := func(in InviteRequest) string {
		t.Helper()
		inv := invite(in)
		if err := join(inv); err != nil {
			t.Fatal(err)
		}
		return inv.ID
	}
	manages := func(id string) bool {
		t.Helper()
		g, ok, err := f.Grant(ctx, id)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		p, err := f.Principal(ctx, g)
		if err != nil {
			t.Fatal(err)
		}
		return p.Manages
	}

	laptop := device(InviteRequest{Name: "Pat", Role: "owner", Confirm: true})
	pending := invite(InviteRequest{Name: "Kim", Role: "owner", Confirm: true})
	for name, id := range map[string]string{
		"an owner's browser that nobody confirmed": device(InviteRequest{Name: "Lee", Role: "owner"}),
		"another person's confirmed browser":       device(InviteRequest{Name: "Sam", Confirm: true}),
		"a browser of this machine":                f.a.ClientID,
		"an invitation that nobody used":           pending.ID,
		"no device":                                remoteprotocol.NewID(),
	} {
		if err := f.SetManager(ctx, id, true); err == nil {
			t.Error(name)
		}
	}
	f.check("SELECT count(*) FROM network_managers", 0)
	if manages(laptop) {
		t.Fatal("confirming alone gave the right")
	}
	if _, err := f.Invite(ctx, testOrigin, nil, InviteRequest{Name: "Ann", By: laptop}); err == nil {
		t.Fatal("a device without the right invited a person")
	}
	if err := f.SetManager(ctx, laptop, true); err != nil || !manages(laptop) {
		t.Fatal("not given", err)
	}

	// Remote makes invitations of role user for that device, and of nothing else.
	actor, _, err := f.Grant(ctx, laptop)
	if err != nil {
		t.Fatal(err)
	}
	for name, in := range map[string]InviteRequest{
		"an owner": {Name: "Ann", Role: "owner", By: laptop},
		"an agent": {Name: "Ann", Owner: "@owner", By: laptop},
	} {
		if _, err := f.Invite(ctx, testOrigin, nil, in); err == nil {
			t.Error("invited", name)
		}
	}
	if _, err := f.Invite(ctx, testOrigin, &actor, InviteRequest{Name: "Ann", By: laptop}); err == nil {
		t.Error("a network request named the inviting device")
	}
	ann := invite(InviteRequest{Name: "Ann", By: laptop})
	if err := join(ann); err != nil {
		t.Fatal(err)
	}
	late := invite(InviteRequest{Name: "Bo", By: laptop})

	// Without the right the open invitation ends; who joined stays, and is listed
	// with the device that brought them.
	if err := f.SetManager(ctx, laptop, false); err != nil || manages(laptop) {
		t.Fatal("not taken back", err)
	}
	if err := join(late); err == nil {
		t.Fatal("an invitation outlived the right of its device")
	}
	guests, err := f.NetworkGuests(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]NetworkGuest{}
	for _, g := range guests {
		seen[g.Name] = g
	}
	if a, s := seen["Ann"], seen["Sam"]; len(guests) != 3 || a.Member != ann.Member || !a.Joined || a.InvitedBy == nil || *a.InvitedBy != (Device{laptop, "Laptop"}) || s.InvitedBy != nil || seen["Bo"].Joined {
		t.Fatalf("guests = %+v", guests)
	}

	// A device that is paired again is another device.
	if err := f.SetManager(ctx, laptop, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(ctx, "UPDATE network_managers SET public_key=zeroblob(32)"); err != nil {
		t.Fatal(err)
	}
	if manages(laptop) {
		t.Fatal("the right follows another key")
	}
}
