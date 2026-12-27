package pagestore

import (
	"bytes"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
)

const (
	editing, viewing = "50000000-0000-4000-8000-000000000001", "50000000-0000-4000-8000-000000000002"
	agents           = "50000000-0000-4000-8000-000000000003"
)

func secretOf(n byte) [32]byte { return [32]byte{n} }

// sharing is a share service's store with two pages, and three addresses of the first.
func sharing(t testing.TB) (string, *Store) {
	t.Helper()
	root := newRoot(t)
	s := openAt(t, root)
	must(t, s.Create(t.Context(), page, now, parts("a"), nil))
	must(t, s.Create(t.Context(), otherPage, now, parts("b"), nil))
	must(t, s.AllowAddresses(t.Context()))
	must(t, s.MakeAddresses(t.Context(), [][32]byte{secretOf(1), secretOf(2), secretOf(3)}, threeAddresses()))
	return root, s
}

func threeAddresses() []pagerecord.Address {
	return []pagerecord.Address{{ID: editing, Page: page, Edit: true, Kind: pagerecord.BrowserAddress, Made: now},
		{ID: viewing, Page: page, Kind: pagerecord.BrowserAddress, Made: now},
		{ID: agents, Page: page, Edit: true, Kind: pagerecord.MCPAddress, Name: "Robin Secretname", Made: now}}
}

func throughAddress(p *pagerecord.Page, id string, number uint64) []*pagerecord.Step {
	steps := typed(p, id, number)
	steps[0].From.Device = id
	return steps
}

func TestOnlyAShareServiceHasAddresses(t *testing.T) {
	root := newRoot(t)
	s := openAt(t, root)
	must(t, s.Create(t.Context(), page, now, parts("a"), nil))
	want(t, s.MakeAddresses(t.Context(), [][32]byte{secretOf(1)}, threeAddresses()[:1]), pagerecord.ErrDenied)
	_, err := s.EndAddresses(t.Context(), editing, "", now)
	want(t, err, pagerecord.ErrDenied)
	_, err = s.FindAddress(t.Context(), page, secretOf(1), pagerecord.BrowserAddress)
	want(t, err, pagerecord.ErrDenied)
	var tables, version int
	must(t, s.db.QueryRowContext(t.Context(), "SELECT (SELECT count(*) FROM sqlite_schema WHERE name IN ('addresses','gone','threads','comments','standing')), user_version FROM pragma_user_version").Scan(&tables, &version))
	if tables != 0 || version != schemaVersion {
		t.Fatal("a normal store changed", tables, version)
	}
	must(t, s.AllowAddresses(t.Context()))
	must(t, s.db.QueryRowContext(t.Context(), "PRAGMA user_version").Scan(&version))
	if version != schemaVersion {
		t.Fatal("the table changed the store's version", version)
	}
}

func TestAnAddressIsFoundByItsSecretAndKind(t *testing.T) {
	root, s := sharing(t)
	got, err := s.FindAddress(t.Context(), page, secretOf(3), pagerecord.MCPAddress)
	must(t, err)
	if got != threeAddresses()[2] {
		t.Fatalf("%+v", got)
	}
	_, err = s.FindAddress(t.Context(), page, secretOf(3), pagerecord.BrowserAddress)
	want(t, err, pagerecord.ErrDenied)
	_, err = s.FindAddress(t.Context(), page, secretOf(4), pagerecord.BrowserAddress)
	want(t, err, pagerecord.ErrDenied)
	_, err = s.FindAddress(t.Context(), otherPage, secretOf(1), pagerecord.BrowserAddress)
	want(t, err, pagerecord.ErrDenied)
	if bytes.Contains(files(t, root), []byte("Secretname")) {
		t.Fatal("the name can be read on the disk")
	}
}

func TestMakingAnAddressAgainChangesNothing(t *testing.T) {
	_, s := sharing(t)
	all := threeAddresses()
	_, err := s.EndAddresses(t.Context(), editing, "", now)
	must(t, err)
	must(t, s.MakeAddresses(t.Context(), [][32]byte{secretOf(1)}, all[:1])) // a late repeat
	_, err = s.FindAddress(t.Context(), page, secretOf(1), pagerecord.BrowserAddress)
	want(t, err, pagerecord.ErrDenied)

	fresh := pagerecord.Address{ID: phone, Page: page, Edit: true, Kind: pagerecord.BrowserAddress, Made: now}
	elsewhere, viewer, renamed := all[0], all[0], all[2]
	elsewhere.Page, viewer.Edit, renamed.Name = otherPage, false, "Kim"
	for _, c := range []struct {
		hash byte
		a    pagerecord.Address
	}{{9, all[0]}, {1, elsewhere}, {1, viewer}, {3, renamed}, {1, fresh}} {
		// The one before it goes with it.
		want(t, s.MakeAddresses(t.Context(), [][32]byte{secretOf(8), secretOf(c.hash)}, []pagerecord.Address{{ID: laptop, Page: page, Kind: pagerecord.BrowserAddress, Made: now}, c.a}), pagerecord.ErrAddressTaken)
	}
	want(t, s.MakeAddresses(t.Context(), [][32]byte{secretOf(8)}, []pagerecord.Address{{ID: laptop, Page: phone, Kind: pagerecord.BrowserAddress, Made: now}}), pagerecord.ErrNoPage)
	list, err := s.Addresses(t.Context())
	must(t, err)
	if len(list) != 3 {
		t.Fatalf("%+v", list)
	}
}

func TestTheAddressIsCheckedWithEveryChange(t *testing.T) {
	root, s := sharing(t)
	p := load(t, s, page)
	want(t, s.Know(t.Context(), p, tab, viewing, viewing, now), pagerecord.ErrDenied)
	want(t, s.Know(t.Context(), p, tab, phone, editing, now), pagerecord.ErrDenied) // the device is the address
	want(t, s.Know(t.Context(), p, tab, editing, "", now), pagerecord.ErrDenied)
	want(t, s.Know(t.Context(), load(t, s, otherPage), tab, editing, editing, now), pagerecord.ErrDenied)
	must(t, s.Know(t.Context(), p, tab, editing, editing, now))
	must(t, s.Save(t.Context(), p, throughAddress(p, editing, 1)))
	for _, other := range []string{viewing, agents, ""} {
		want(t, s.Save(t.Context(), p, throughAddress(p, other, 2)), pagerecord.ErrDenied)
	}
	// A writer that got in while it could edit does not outlive that.
	must(t, s.Know(t.Context(), p, secondTab, agents, agents, now))

	ended, err := s.EndAddresses(t.Context(), editing, "", now+1)
	must(t, err)
	if len(ended) != 1 || ended[0] != editing {
		t.Fatal(ended)
	}
	want(t, s.Save(t.Context(), p, throughAddress(p, editing, 2)), pagerecord.ErrDenied)
	again, err := s.EndAddresses(t.Context(), editing, "", now+2)
	must(t, err)
	if len(again) != 0 {
		t.Fatal(again)
	}
	must(t, s.Close())
	s = openAt(t, root)
	p = load(t, s, page)
	want(t, s.Save(t.Context(), p, throughAddress(p, editing, 2)), pagerecord.ErrDenied)
	_, err = s.FindAddress(t.Context(), page, secretOf(1), pagerecord.BrowserAddress)
	want(t, err, pagerecord.ErrDenied)
	if a, err := s.OpenAddress(t.Context(), agents); err != nil || a.Ended != 0 {
		t.Fatal(a, err)
	}
}

func TestEveryAddressOfAPageEndsAtOnceAndGoesWithIt(t *testing.T) {
	_, s := sharing(t)
	must(t, s.MakeAddresses(t.Context(), [][32]byte{secretOf(5)}, []pagerecord.Address{{ID: laptop, Page: otherPage, Kind: pagerecord.BrowserAddress, Made: now}}))
	if ended, err := s.EndAddresses(t.Context(), laptop, page, now); err != nil || len(ended) != 0 {
		t.Fatal("an address of another page ended", ended, err)
	}
	ended, err := s.EndAddresses(t.Context(), "", page, now)
	must(t, err)
	if len(ended) != 3 {
		t.Fatal(ended)
	}
	_, err = s.OpenAddress(t.Context(), laptop)
	must(t, err)
	must(t, s.Delete(t.Context(), page))
	list, err := s.Addresses(t.Context())
	must(t, err)
	if len(list) != 1 || list[0].ID != laptop {
		t.Fatalf("%+v", list)
	}
}

// Where a page is hosted, stored rows are what a day has a number of.
func TestEachChangeOfASharedPageStoresFewRows(t *testing.T) {
	ctx, s := t.Context(), openAt(t, newRoot(t))
	must(t, s.AllowAddresses(ctx))
	rows := func(name string, most int, change func() error) {
		t.Helper()
		count := func() (n int) {
			must(t, s.db.QueryRowContext(ctx, "SELECT total_changes()").Scan(&n))
			return n
		}
		before := count()
		must(t, change())
		stored := count() - before
		if stored < 1 || stored > most {
			t.Errorf("%s stored %d rows, not 1 to %d", name, stored, most)
		}
	}
	address := threeAddresses()[0]
	fresh, err := s.Fresh(page)
	must(t, err)
	address.Page = page
	rows("a page that will come", 1, func() error {
		_, err := s.Stage(ctx, page, "receipt")
		return err
	})
	rows("a page with an address", 5, func() error {
		return s.Publish(ctx, fresh, now, parts("One"), [][32]byte{secretOf(1)}, []pagerecord.Address{address}, "receipt")
	})
	p := load(t, s, page)
	step := func(changed map[string][]byte) func() error {
		return func() error {
			return s.Save(ctx, p, []*pagerecord.Step{{Change: pagerecord.Change{Revision: p.Revision + 1, At: now}, Guest: address.ID, Parts: changed}})
		}
	}
	rows("typed text", 4, step(parts("Two")))
	rows("a file in the page's list", 2, step(map[string][]byte{"meta": []byte(`{"title":"Two"}`)}))
	const writer, first, second = "20000000-0000-4000-8000-000000000001", "30000000-0000-4000-8000-000000000001", "30000000-0000-4000-8000-000000000002"
	say := func(id string, g pagerecord.GuestComment) func() error {
		return func() error {
			threads, err := s.Threads(ctx, p)
			must(t, err)
			placed, err := g.Place(threads, func(string) bool { return true }, writer, [2]string{id, id})
			must(t, err)
			return s.Say(ctx, p, pagerecord.Said{Guest: address.ID, Writer: writer, Name: "Sam", At: now, Placed: placed})
		}
	}
	rows("a comment on a block", 2, say(first, pagerecord.GuestComment{Block: "block-0", Body: "Why?"}))
	rows("an answer", 1, say(second, pagerecord.GuestComment{Thread: &pagerecord.Reference{Writer: writer, Id: first}, Body: "So."}))
	// The second row notes that the old text has to be overwritten.
	rows("a changed comment", 2, say(first, pagerecord.GuestComment{Message: first, Revision: "1", Body: "How?"}))
}
