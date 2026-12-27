package pagestore

import (
	"bytes"
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
)

const (
	day            = 24 * 60 * 60 * 1000
	member, other  = "20000000-0000-4000-8000-000000000001", "20000000-0000-4000-8000-000000000002"
	phone, laptop  = "30000000-0000-4000-8000-000000000001", "30000000-0000-4000-8000-000000000002"
	tab, secondTab = "40000000-0000-4000-8000-000000000001", "40000000-0000-4000-8000-000000000002"
	otherPage      = "10000000-0000-4000-8000-000000000002"
)

func want(t testing.TB, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func invited(name string) Guest {
	return Guest{Member: member, Page: page, Name: name, Invite: "invite", Expires: now + day, Invited: now}
}

var device = GuestDevice{ID: phone, Key: [32]byte{1}, Revision: 3}

// hub is a store with two pages that may have a guest.
func hub(t testing.TB) (string, *Store) {
	t.Helper()
	root := newRoot(t)
	s := openAt(t, root)
	must(t, s.Create(t.Context(), page, now, parts("a"), nil))
	must(t, s.Create(t.Context(), otherPage, now, parts("b"), nil))
	must(t, s.AllowGuests(t.Context()))
	return root, s
}

func typed(p *pagerecord.Page, guest string, number uint64) []*pagerecord.Step {
	return []*pagerecord.Step{{Change: pagerecord.Change{Revision: p.Revision + 1, At: now}, Writer: tab, Guest: guest, From: pagerecord.Writer{Device: phone, Number: number, Hash: []byte{1}}, Parts: parts("typed")}}
}

func TestOnlyAHubHasGrants(t *testing.T) {
	s := openAt(t, newRoot(t))
	must(t, s.Create(t.Context(), page, now, parts("a"), nil))
	want(t, s.InviteGuest(t.Context(), invited("Sam")), pagerecord.ErrDenied)
	want(t, s.AdmitGuest(t.Context(), member, page, device, now), pagerecord.ErrDenied)
	list, err := s.Guests(t.Context())
	must(t, err)
	if len(list) != 0 {
		t.Fatal(list)
	}
}

func TestAGrantIsForOnePageAndOnePerson(t *testing.T) {
	root, s := hub(t)
	must(t, s.InviteGuest(t.Context(), invited("Sam Secretname")))
	again := invited("Kim")
	again.Member, again.Page = other, otherPage
	want(t, s.InviteGuest(t.Context(), again), ErrGuestTaken)
	want(t, s.AdmitGuest(t.Context(), other, page, device, now), pagerecord.ErrDenied)
	want(t, s.AdmitGuest(t.Context(), member, otherPage, device, now), pagerecord.ErrDenied)
	must(t, s.AdmitGuest(t.Context(), member, page, device, now))
	list, err := s.Guests(t.Context())
	must(t, err)
	if len(list) != 1 || list[0].Name != "Sam Secretname" || list[0].Joined != now {
		t.Fatalf("%+v", list)
	}
	if bytes.Contains(files(t, root), []byte("Secretname")) {
		t.Fatal("the name can be read on the disk")
	}
}

func TestAnInviteEnds(t *testing.T) {
	_, s := hub(t)
	must(t, s.InviteGuest(t.Context(), invited("Sam")))
	want(t, s.AdmitGuest(t.Context(), member, page, device, now+day+1), pagerecord.ErrDenied)
	must(t, s.AdmitGuest(t.Context(), member, page, device, now+day))
	must(t, s.AdmitGuest(t.Context(), member, page, device, now+9*day)) // whoever joined stays
}

func TestAGuestsDeviceKeepsItsKeyAndRevision(t *testing.T) {
	_, s := hub(t)
	must(t, s.InviteGuest(t.Context(), invited("Sam")))
	must(t, s.AdmitGuest(t.Context(), member, page, device, now))
	for _, wrong := range []GuestDevice{{phone, [32]byte{2}, 3}, {phone, [32]byte{1}, 2}} {
		want(t, s.AdmitGuest(t.Context(), member, page, wrong, now), pagerecord.ErrDenied)
	}
	must(t, s.AdmitGuest(t.Context(), member, page, GuestDevice{phone, [32]byte{1}, 4}, now))
	want(t, s.AdmitGuest(t.Context(), member, page, device, now), pagerecord.ErrDenied)
}

func TestTheGrantIsCheckedWithEveryChange(t *testing.T) {
	root, s := hub(t)
	p := load(t, s, page)
	want(t, s.Know(t.Context(), p, tab, phone, member, now), pagerecord.ErrDenied)
	must(t, s.InviteGuest(t.Context(), invited("Sam")))
	want(t, s.Know(t.Context(), p, tab, phone, member, now), pagerecord.ErrDenied) // not joined
	must(t, s.AdmitGuest(t.Context(), member, page, device, now))
	want(t, s.Know(t.Context(), p, tab, phone, "", now), pagerecord.ErrDenied) // not one of the owner's
	want(t, s.Know(t.Context(), p, tab, laptop, member, now), pagerecord.ErrDenied)
	must(t, s.Know(t.Context(), p, tab, phone, member, now))
	want(t, s.Save(t.Context(), p, typed(p, "", 1)), pagerecord.ErrDenied)
	want(t, s.Save(t.Context(), p, typed(p, other, 1)), pagerecord.ErrDenied)
	must(t, s.Save(t.Context(), p, typed(p, member, 1)))
	elsewhere := load(t, s, otherPage)
	want(t, s.Know(t.Context(), elsewhere, secondTab, phone, member, now), pagerecord.ErrDenied)

	want(t, s.RemoveGuest(t.Context(), otherPage, member, now), pagerecord.ErrDenied)
	must(t, s.RemoveGuest(t.Context(), page, member, now))
	want(t, s.Save(t.Context(), p, typed(p, member, 2)), pagerecord.ErrDenied)
	want(t, s.AdmitGuest(t.Context(), member, page, device, now), pagerecord.ErrDenied)
	must(t, s.Close())
	s = openAt(t, root)
	p = load(t, s, page)
	want(t, s.AdmitGuest(t.Context(), member, page, device, now), pagerecord.ErrDenied)
	want(t, s.Save(t.Context(), p, typed(p, member, 2)), pagerecord.ErrDenied)
	want(t, s.InviteGuest(t.Context(), invited("Sam")), ErrGuestTaken) // the same member never comes back
	next := invited("Sam")
	next.Member = other
	must(t, s.InviteGuest(t.Context(), next))
}

func TestARemovalWaitsForRemote(t *testing.T) {
	_, s := hub(t)
	must(t, s.InviteGuest(t.Context(), invited("Sam")))
	must(t, s.GuestRevoked(t.Context(), member, now)) // nothing to confirm yet
	must(t, s.Delete(t.Context(), page))              // ends the grant with its page
	list, err := s.Guests(t.Context())
	must(t, err)
	if len(list) != 1 || list[0].Removed == 0 || list[0].Revoked != 0 || list[0].Name != "" {
		t.Fatalf("%+v", list)
	}
	want(t, s.AdmitGuest(t.Context(), member, page, device, now), pagerecord.ErrDenied)
	must(t, s.GuestRevoked(t.Context(), member, now))
	if list, err = s.Guests(t.Context()); err != nil || list[0].Revoked != now {
		t.Fatalf("%+v %v", list, err)
	}
}

func TestACopyForgetsItsGuests(t *testing.T) {
	root, s := hub(t)
	must(t, s.InviteGuest(t.Context(), invited("Sam")))
	must(t, s.AdmitGuest(t.Context(), member, page, device, now))
	must(t, s.ForgetGuests(t.Context()))
	if bytes.Contains(files(t, root), []byte(member)) {
		t.Fatal("the member is still on the disk")
	}
	must(t, s.Close())
	s = openAt(t, root)
	must(t, s.AllowGuests(t.Context()))
	want(t, s.AdmitGuest(t.Context(), member, page, device, now), pagerecord.ErrDenied)
}

func TestGuestsStayThroughAChangeOfTheKey(t *testing.T) {
	_, s := hub(t)
	must(t, s.InviteGuest(t.Context(), invited("Sam")))
	must(t, s.ChangeKey(t.Context()))
	if list, err := s.Guests(t.Context()); err != nil || list[0].Name != "Sam" {
		t.Fatalf("%+v %v", list, err)
	}
}
