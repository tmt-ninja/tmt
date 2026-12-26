package remotestore

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

const testOrigin = "https://door.example"

func TestNetworkAuthority(t *testing.T) {
	ctx := t.Context()
	f := household(t)
	if err := f.BindOrigin(ctx, testOrigin, false); err != nil {
		t.Fatal(err)
	}
	issue := func(actor *remoteprotocol.Grant, in InviteRequest) (Invitation, remoteprotocol.Enrollment, [16]byte) {
		t.Helper()
		inv, err := f.Invite(ctx, testOrigin, actor, in)
		if err != nil {
			t.Fatal(err)
		}
		code, err := remoteprotocol.ParsePairingCode(inv.Secret)
		if err != nil {
			t.Fatal(err)
		}
		offer, err := f.Offer(ctx, testOrigin, code)
		if err != nil {
			t.Fatal(err)
		}
		e := remoteprotocol.Enrollment{MachineID: f.request.RemoteID, OfferID: inv.ID, Origin: testOrigin, Kind: offer.Kind, Name: "device"}
		copy(e.PublicKey[:], inv.ID)
		return inv, e, code
	}
	claim := func(e remoteprotocol.Enrollment, c [16]byte) Claim {
		t.Helper()
		v, err := f.ClaimInvite(ctx, e, c, [32]byte{})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	confirmed, candidate, secret := issue(nil, InviteRequest{Name: "Sam", Confirm: true})
	if _, err := f.ClaimInvite(ctx, candidate, secret, [32]byte{}); err == nil {
		t.Fatal("claimed before confirmation")
	}
	if err := f.ConfirmInvite(ctx, confirmed.ID, candidate.PublicKey); err != nil {
		t.Fatal(err)
	}
	if offer, err := f.Offer(ctx, testOrigin, secret); err != nil || offer.Confirm {
		t.Fatal("repeated confirmation", err)
	}
	wrong := candidate
	wrong.PublicKey[0]++
	if _, err := f.ClaimInvite(ctx, wrong, secret, [32]byte{}); err == nil {
		t.Fatal("approval accepted another device")
	}
	if p, err := f.Principal(ctx, claim(candidate, secret).Grant); err != nil || !p.Confirmed {
		t.Fatalf("confirmed device = %+v, %v", p, err)
	}
	person, e, code := issue(nil, InviteRequest{Name: "Pat", Role: "owner"})
	results := make(chan Claim, 2)
	for range 2 {
		go func() { v, _ := f.ClaimInvite(ctx, e, code, [32]byte{}); results <- v }()
	}
	first, second := <-results, <-results
	if first.Grant.ClientID == "" {
		first, second = second, first
	}
	g := first.Grant
	if g.ClientID == "" || second.Grant.ClientID != "" || g.Agents != "[]" || len(g.Scopes) != 1 || g.Scopes[0] != "ext.use" {
		t.Fatal("expected one extension-only winner")
	}
	if _, err := f.Invite(ctx, testOrigin, &g, InviteRequest{Name: "Other", Role: "owner"}); err == nil {
		t.Fatal("browser bootstrapped owner")
	}
	if _, err := f.Invite(ctx, testOrigin, &g, InviteRequest{Name: "Other"}); err == nil {
		t.Fatal("a network owner invited a person")
	}
	if p, err := f.Principal(ctx, g); err != nil || p.Role != "owner" || p.Confirmed {
		t.Fatalf("a device that nobody confirmed = %+v, %v", p, err)
	}
	// The owner's own browser stays the one on this machine.
	f.check("SELECT count(*) FROM settings_designation", 0)
	if _, err := f.Designate(ctx, g.ClientID, testOrigin); err == nil {
		t.Fatal("a network browser became the owner's own")
	}
	if _, err := f.SetTalk(ctx, g.ClientID, true); err == nil {
		t.Fatal("network member gained talk")
	}
	for i := 1; i <= DevicesPerMember; i++ {
		_, en, c := issue(&g, InviteRequest{Self: true})
		_, err := f.ClaimInvite(ctx, en, c, [32]byte{})
		if (err == nil) != (i < DevicesPerMember) {
			t.Fatalf("device %d: %v", i+1, err)
		}
	}
	_, exp, expired := issue(nil, InviteRequest{Name: "Expiring"})
	f.exec("UPDATE invites SET expires_at_ms=0 WHERE invite_id=?", exp.OfferID)
	if _, err := f.ClaimInvite(ctx, exp, expired, [32]byte{}); err == nil {
		t.Fatal("expired invitation succeeded")
	}
	agent, a, c := issue(&g, InviteRequest{Name: "Robot", Owner: person.Member})
	ag := claim(a, c).Grant
	if p, err := f.Principal(ctx, ag); err != nil || p != (Principal{ID: agent.Member, Role: "user", Kind: "agent"}) || ag.Kind != "cli" {
		t.Fatal("incorrect agent principal", err)
	}
	_, rot, rc := issue(&ag, InviteRequest{Self: true, Rotate: true})
	replacement := claim(rot, rc)
	if retry := claim(rot, rc); retry.Grant.ClientID != replacement.Grant.ClientID || replacement.Replaced != ag.ClientID {
		t.Fatal("rotation receipt changed")
	}
	rot.PublicKey[0]++
	if _, err := f.ClaimInvite(ctx, rot, rc, [32]byte{}); err == nil {
		t.Fatal("different key received rotation receipt")
	}
	f.reopen()
	if err := f.BindOrigin(ctx, "https://other.example", false); err == nil {
		t.Fatal("changed origin after restart")
	}
	m, err := f.ResolveMember(ctx, person.Member)
	if err != nil {
		t.Fatal(err)
	}
	if m.Role != "owner" {
		t.Fatal("owner role lost")
	}
	if _, err := f.TerminalMember(ctx, m.Target(), "revoke", "", false); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{g.ClientID, ag.ClientID, replacement.Grant.ClientID} {
		grant, ok, err := f.Grant(ctx, id)
		if err != nil || !ok || !grant.Disabled {
			t.Fatal("cascade left live device", err)
		}
	}
	f.check("SELECT count(*) FROM network_members JOIN members USING(remote_id,member_id) WHERE kind='agent' AND revoked_at_ms IS NULL", 0)
	files, err := filepath.Glob(filepath.Join(f.root, "remote", "remote.db*"))
	if err != nil || len(files) == 0 {
		t.Fatal("missing database")
	}
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil || bytes.Contains(raw, []byte(person.Secret)) || bytes.Contains(raw, code[:]) {
			t.Fatal("invite leaked in database or audit", err)
		}
	}
	if err := f.BindOrigin(ctx, "https://other.example", true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Offer(ctx, testOrigin, code); err == nil {
		t.Fatal("old offer survived")
	}
	if person.Expires < uint64(time.Now().Add(23*time.Hour).UnixMilli()) {
		t.Fatal("wrong lifetime")
	}
}

func TestAMemberAddsOnlyALimitedNumberOfAgentsAndInvitations(t *testing.T) {
	ctx := t.Context()
	f := household(t)
	if err := f.BindOrigin(ctx, testOrigin, false); err != nil {
		t.Fatal(err)
	}
	invite := func(actor *remoteprotocol.Grant, in InviteRequest) Invitation {
		t.Helper()
		out, err := f.Invite(ctx, testOrigin, actor, in)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	claim := func(in Invitation, kind string) remoteprotocol.Grant {
		t.Helper()
		code, err := remoteprotocol.ParsePairingCode(in.Secret)
		if err != nil {
			t.Fatal(err)
		}
		e := remoteprotocol.Enrollment{MachineID: f.request.RemoteID, OfferID: in.ID, Origin: testOrigin, Kind: kind, Name: "device"}
		copy(e.PublicKey[:], in.ID)
		out, err := f.ClaimInvite(ctx, e, code, [32]byte{})
		if err != nil {
			t.Fatal(err)
		}
		return out.Grant
	}
	full := func(actor *remoteprotocol.Grant, in InviteRequest) {
		t.Helper()
		_, err := f.Invite(ctx, testOrigin, actor, in)
		var refused *remoteprotocol.Error
		if !errors.As(err, &refused) || refused.Code != MemberLimit {
			t.Fatal("the limit did not hold", err)
		}
	}
	person := invite(nil, InviteRequest{Name: "Pat"})
	other := invite(nil, InviteRequest{Name: "Sam"})
	g, sam := claim(person, "browser"), claim(other, "browser")
	robot := InviteRequest{Name: "Robot", Owner: person.Member}

	used := invite(&g, robot)
	claim(used, "cli")
	for range AgentsPerMember - 1 {
		invite(&g, robot)
	}
	full(&g, robot)
	invite(&sam, InviteRequest{Name: "Robot", Owner: other.Member})
	invite(nil, robot) // the local owner is not limited
	f.exec("UPDATE invites SET expires_at_ms=0 WHERE used_at_ms IS NULL AND created_by='" + g.ClientID + "'")
	agents := "SELECT count(*) FROM network_members JOIN members USING(remote_id,member_id) WHERE owner_member_id='" + person.Member + "'"
	invite(&g, robot)
	f.check(agents, 3) // the used one, the local owner's and the new one

	for range OpenInvitesPerMember {
		invite(&g, InviteRequest{Self: true})
	}
	full(&g, InviteRequest{Self: true})
	for range 2 * OpenInvitesPerMember {
		invite(&g, InviteRequest{Self: true, Rotate: true})
	}
	f.check("SELECT count(*) FROM invites WHERE replace_id IS NOT NULL", 1)
	f.exec("UPDATE invites SET expires_at_ms=0 WHERE used_at_ms IS NULL")
	invite(&g, InviteRequest{Self: true})
	f.check("SELECT count(*) FROM invites WHERE used_at_ms IS NULL AND created_by='"+g.ClientID+"'", 1)
}

// Without the last machine a person paired on this computer is revoked. A
// person invited to the network entry stays, with the agents they own, until
// the person is revoked.
func TestTheLastMachineEndsOnlyAPersonPairedHere(t *testing.T) {
	ctx := t.Context()
	f := household(t)
	if err := f.BindOrigin(ctx, testOrigin, false); err != nil {
		t.Fatal(err)
	}
	join := func(actor *remoteprotocol.Grant, in InviteRequest) (string, remoteprotocol.Grant) {
		t.Helper()
		inv, err := f.Invite(ctx, testOrigin, actor, in)
		if err != nil {
			t.Fatal(err)
		}
		code, err := remoteprotocol.ParsePairingCode(inv.Secret)
		if err != nil {
			t.Fatal(err)
		}
		offer, err := f.Offer(ctx, testOrigin, code)
		if err != nil {
			t.Fatal(err)
		}
		e := remoteprotocol.Enrollment{MachineID: f.request.RemoteID, OfferID: inv.ID, Origin: testOrigin, Kind: offer.Kind, Name: "device"}
		copy(e.PublicKey[:], inv.ID)
		claim, err := f.ClaimInvite(ctx, e, code, [32]byte{})
		if err != nil {
			t.Fatal(err)
		}
		return inv.Member, claim.Grant
	}
	remove := func(client string) {
		t.Helper()
		target, err := f.ResolveMachine(ctx, client)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.TerminalMachine(ctx, target, "remove", "", ""); err != nil {
			t.Fatal(err)
		}
		if g, ok, err := f.Grant(ctx, client); err != nil || !ok || !g.Disabled {
			t.Fatalf("the removed machine = %+v, %v, %v", g, ok, err)
		}
	}
	revoked := func(member string) bool {
		t.Helper()
		m, err := f.ResolveMember(ctx, member)
		if err != nil {
			t.Fatal(err)
		}
		return m.RevokedAtMs != nil
	}

	here := f.a.ClientID // the person of a pairing has the ID of its first machine
	if revoked(here) {
		t.Fatal("revoked before the removal")
	}
	remove(here)
	if !revoked(here) {
		t.Error("a person paired here stays without a machine")
	}

	person, phone := join(nil, InviteRequest{Name: "Pat", Role: "owner"})
	agent, robot := join(&phone, InviteRequest{Name: "Robot", Owner: person})
	remove(phone.ClientID)
	if revoked(person) || revoked(agent) {
		t.Error("the last machine of an invited person ended the person or their agent")
	}
	if _, err := f.Principal(ctx, robot); err != nil {
		t.Errorf("the agent has no access any more: %v", err)
	}
	m, err := f.ResolveMember(ctx, person)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.TerminalMember(ctx, m.Target(), "revoke", "", false); err != nil {
		t.Fatal(err)
	}
	if !revoked(person) || !revoked(agent) {
		t.Error("a revoked person, or their agent, stays")
	}
	if _, err := f.Principal(ctx, robot); err == nil {
		t.Error("the agent of a revoked person has access")
	}
}
