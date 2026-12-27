package storetest

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
)

// RunBeside checks what a store keeps besides the text of shared pages.
func RunBeside(t *testing.T, fresh func(*testing.T) Fixture) {
	t.Run("Comments", func(t *testing.T) { checkComments(t, fresh(t)) })
	t.Run("Publish", func(t *testing.T) { checkPublish(t, fresh(t)) })
	t.Run("Freeze", func(t *testing.T) { checkFreeze(t, fresh(t)) })
	t.Run("Stage", func(t *testing.T) { checkStage(t, fresh(t)) })
	t.Run("Retire", func(t *testing.T) { checkRetire(t, fresh(t)) })
	t.Run("Older", func(t *testing.T) {
		f := fresh(t)
		if f.Older == nil {
			return // this store refuses such a page, see its own test
		}
		checkOlder(t, f)
	})
	t.Run("CommentLimits", func(t *testing.T) { checkCommentLimits(t, fresh(t)) })
}

const alice, bob = "20000000-0000-4000-8000-000000000001", "20000000-0000-4000-8000-000000000002"

func uuid(n int) string { return fmt.Sprintf("30000000-0000-4000-8000-%012d", n) }

// talk places a comment by the rules and stores it, as a page's owner does.
type talk struct {
	t     *testing.T
	s     pageowner.Beside
	p     *pagerecord.Page
	guest string
}

func (c talk) place(writer string, n int, g pagerecord.GuestComment) pagerecord.Said {
	c.t.Helper()
	threads, err := c.s.Threads(c.t.Context(), c.p)
	must(c.t, err)
	placed, err := g.Place(threads, func(id string) bool { return id == "block-0" }, writer, [2]string{uuid(n), uuid(n)})
	must(c.t, err)
	return pagerecord.Said{Guest: c.guest, Writer: writer, Name: "Name of " + writer[34:], At: now + uint64(n), Placed: placed}
}

func (c talk) say(writer string, n int, g pagerecord.GuestComment) error {
	c.t.Helper()
	return c.s.Say(c.t.Context(), c.p, c.place(writer, n, g))
}

// shown is a page's comments in short.
func shown(ctx context.Context, t *testing.T, s pageowner.Beside, p *pagerecord.Page) (out []string) {
	t.Helper()
	threads, err := s.Threads(ctx, p)
	must(t, err)
	for _, th := range threads {
		at := th.Anchor.(pagerecord.BlockAnchor)
		line := at.Block
		if at.Quote != nil {
			line += "/" + at.Quote.Exact
		}
		for _, m := range th.Comments {
			line += fmt.Sprintf(" %s:%s.%s:%s:%v@%s", m.DeviceName[8:], m.Sequence, m.Revision, m.Body, m.Deleted, m.At[len(m.At)-2:])
		}
		out = append(out, line)
	}
	return out
}

func checkComments(t *testing.T, f Fixture) {
	ctx, s := t.Context(), f.Store.(pageowner.Beside)
	must(t, f.Create(ctx, page, now, parts("One"), nil))
	former := load(t, f, page)
	p := load(t, f, page)
	guest, _ := f.Invite(page)
	c := talk{t, s, p, guest}
	expect := func(want ...string) {
		t.Helper()
		if got := shown(ctx, t, s, p); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("got  %q\nwant %q", got, want)
		}
	}
	expect()
	must(t, c.say(alice, 11, pagerecord.GuestComment{Block: "block-0", Quote: &pagerecord.Quote{Exact: "One"}, Body: "Why?"}))
	thread := &pagerecord.Reference{Writer: alice, Id: uuid(11)}
	must(t, c.say(bob, 12, pagerecord.GuestComment{Thread: thread, Body: "Because."}))
	must(t, c.say(bob, 13, pagerecord.GuestComment{Block: "block-0", Body: "Another"}))
	expect("block-0/One 01:1.1:Why?:false@11 02:2.1:Because.:false@12", "block-0 02:1.1:Another:false@13")

	// Two that were placed at the same moment: the later one has to look again.
	first, second := c.place(alice, 14, pagerecord.GuestComment{Thread: thread, Body: "x"}), c.place(bob, 15, pagerecord.GuestComment{Thread: thread, Body: "y"})
	must(t, s.Say(ctx, p, first))
	want(t, s.Say(ctx, p, second), pagerecord.ErrStale)
	want(t, s.Say(ctx, p, first), pagerecord.ErrStale)

	change, late := c.place(bob, 16, pagerecord.GuestComment{Message: uuid(12), Revision: "1", Body: "So."}), c.place(bob, 17, pagerecord.GuestComment{Message: uuid(12), Revision: "1", Delete: true})
	theirs := change
	theirs.Writer = alice
	want(t, s.Say(ctx, p, theirs), pagerecord.ErrStale)
	must(t, s.Say(ctx, p, change))
	want(t, s.Say(ctx, p, late), pagerecord.ErrStale)
	must(t, c.say(alice, 18, pagerecord.GuestComment{Message: uuid(14), Revision: "1", Delete: true}))
	all := []string{"block-0/One 01:1.1:Why?:false@11 02:2.2:So.:false@16 01:3.2::true@18", "block-0 02:1.1:Another:false@13"}
	expect(all...)

	// An ID names one comment of the page, whoever writes it and also once deleted.
	for _, n := range []int{12, 14} {
		for _, writer := range []string{alice, bob} {
			want(t, c.say(writer, n, pagerecord.GuestComment{Thread: thread, Body: "again"}), pagerecord.ErrStale)
			want(t, c.say(writer, n, pagerecord.GuestComment{Block: "block-0", Body: "again"}), pagerecord.ErrStale)
		}
	}
	expect(all...)

	missing := c.place(alice, 19, pagerecord.GuestComment{Thread: thread, Body: "z"})
	missing.Thread.Id = uuid(99)
	want(t, s.Say(ctx, p, missing), pagerecord.ErrNoThread)
	_, err := s.Threads(ctx, former)
	want(t, err, pagerecord.ErrNotOwner)
	next := c.place(alice, 20, pagerecord.GuestComment{Block: "block-0", Body: strings.Repeat("d", 8<<10)})
	want(t, s.Say(ctx, former, next), pagerecord.ErrNotOwner)
	restore := f.Full()
	for n := 0; err == nil || !f.IsFull(err); n++ {
		if n == 100 {
			t.Fatal("the disk never filled", err)
		}
		next.Thread.Id, next.ID = uuid(100+n), uuid(100+n)
		err = s.Say(ctx, p, next)
	}
	restore()
	for _, th := range must2(s.Threads(ctx, p))(t) {
		if len(th.Comments) == 0 {
			t.Fatal("a thread without its first comment")
		}
	}

	// An end that comes first wins over a comment that waits.
	waiting := c.place(alice, 21, pagerecord.GuestComment{Thread: thread, Body: "too late"})
	for _, err := range f.End(guest, func() error { return s.Say(ctx, p, waiting) }) {
		want(t, err, pagerecord.ErrDenied)
	}
	must(t, f.Close())
	again := f.Reopen()
	s, p = again.(pageowner.Beside), load(t, again, page)
	if got := shown(ctx, t, s, p); len(got) < 2 || got[0] != all[0] || got[1] != all[1] {
		t.Fatalf("after opening again: %q", got)
	}
	must(t, again.Delete(ctx, page))
	must(t, again.Create(ctx, page, now, parts("One"), nil))
	p = load(t, again, page)
	expect()
}

func must2[T any](v T, err error) func(*testing.T) T {
	return func(t *testing.T) T { t.Helper(); must(t, err); return v }
}

func checkCommentLimits(t *testing.T, f Fixture) {
	ctx, s := t.Context(), f.Store.(pageowner.Beside)
	fill := func(id, body string, most int) {
		t.Helper()
		must(t, f.Create(ctx, id, now, parts("One"), nil))
		p := load(t, f, id)
		guest, _ := f.Invite(id)
		said := pagerecord.Said{Guest: guest, Writer: alice, Name: "A", At: now, Placed: pagerecord.Placed{Opens: &pagerecord.BlockAnchor{Block: "block-0"}, Thread: pagerecord.Reference{Writer: alice, Id: uuid(1)}, Revision: 1, Body: body}}
		for n := 1; n <= most+1; n++ {
			said.ID, said.Sequence = uuid(n), uint64(n)
			err := s.Say(ctx, p, said)
			if said.Opens = nil; n <= most {
				must(t, err)
			} else {
				want(t, err, pagerecord.ErrFull)
			}
		}
		if got := must2(s.Threads(ctx, p))(t); len(got) != 1 || len(got[0].Comments) != most {
			t.Fatal("the refused comment left something")
		}
		said.Body = strings.Repeat("x", pagerecord.CommentBytes+1)
		want(t, s.Say(ctx, p, said), pagerecord.ErrFull)
	}
	fill(page, "x", pagerecord.PageComments)
	must(t, f.Delete(ctx, page))
	fill(page, strings.Repeat("x", pagerecord.CommentBytes), pagerecord.CommentsText/pagerecord.CommentBytes)
}

func checkPublish(t *testing.T, f Fixture) {
	ctx, s := t.Context(), f.Store.(pageowner.Beside)
	guest, _ := f.Invite("")
	list := []pagerecord.Address{{ID: uuid(1), Page: page, Edit: true, Kind: pagerecord.BrowserAddress, Made: now}, {ID: uuid(2), Page: page, Kind: pagerecord.MCPAddress, Name: "Robin", Made: now}}
	hashes := [][32]byte{{1}, {2}}
	fresh := func() *pagerecord.Page {
		t.Helper()
		p, err := s.Fresh(page)
		must(t, err)
		return p
	}
	must2(s.Stage(ctx, page, "receipt"))(t)
	publish := func() error { return s.Publish(ctx, fresh(), now, parts("One"), hashes, list, "receipt") }
	want(t, s.Publish(ctx, fresh(), now, parts("One"), nil, nil, "receipt"), pagerecord.ErrDenied)
	absent(t, f)
	restore := f.Full()
	big := s.Publish(ctx, fresh(), now, parts(strings.Repeat("a", 128<<10)), hashes, list, "receipt")
	restore()
	if !f.IsFull(big) {
		t.Fatal("no capacity error", big)
	}
	absent(t, f)
	list[1].ID = list[0].ID // the second address is refused, so there is no page either
	want(t, publish(), pagerecord.ErrAddressTaken)
	absent(t, f)
	list[1].ID = uuid(2)
	made := fresh()
	must(t, s.Publish(ctx, made, now, parts("One"), hashes, list, "receipt"))
	want(t, publish(), pagerecord.ErrPageTaken)
	p := load(t, f, page)
	if !bytes.Equal(made.Hash([]byte("a")), p.Hash([]byte("a"))) {
		t.Fatal("the page has another key than its files")
	}
	file := func(guest string) error {
		return f.Save(ctx, p, []*pagerecord.Step{{Change: pagerecord.Change{Revision: p.Revision + 1, At: now}, Guest: guest, Parts: map[string][]byte{"meta": []byte(`{"title":"Two"}`)}}})
	}
	want(t, file(guest), pagerecord.ErrDenied)
	want(t, file(uuid(2)), pagerecord.ErrDenied) // it may only view
	must(t, file(uuid(1)))
	for _, err := range f.End(uuid(1), func() error { return file(uuid(1)) }) {
		want(t, err, pagerecord.ErrDenied)
	}
	if again := load(t, f, page); again.Revision != 2 {
		t.Fatal("a refused step was stored", again.Revision)
	}
	must(t, f.Delete(ctx, page))
	want(t, publish(), pagerecord.ErrPageTaken)
	absent(t, f)
}

// grants is where a share service looks up who may enter.
type grants interface {
	FindAddress(ctx context.Context, page string, hash [32]byte, kind string) (pagerecord.Address, error)
}

// RunPerson checks a store that knows people who sign in. It has a page whose only grant names a person. Whoever signs in as
// that person finds it, and nobody by presenting a secret.
func RunPerson(t *testing.T, f Fixture) {
	ctx, s, g := t.Context(), f.Store.(pageowner.Beside), f.Store.(grants)
	f.Invite("")
	grant := pagerecord.Address{ID: uuid(1), Page: page, Edit: true, Kind: pagerecord.PersonAddress, Name: "Robin", Made: now}
	hash := pagerecord.PersonHash("robin@example.com")
	must2(s.Stage(ctx, page, "receipt"))(t)
	made, err := s.Fresh(page)
	must(t, err)
	must(t, s.Publish(ctx, made, now, parts("One"), [][32]byte{hash}, []pagerecord.Address{grant}, "receipt"))

	got, err := g.FindAddress(ctx, page, hash, pagerecord.PersonAddress)
	must(t, err)
	if got != grant {
		t.Fatalf("got %+v, want %+v", got, grant)
	}
	for _, kind := range []string{pagerecord.BrowserAddress, pagerecord.MCPAddress} {
		_, err = g.FindAddress(ctx, page, hash, kind)
		want(t, err, pagerecord.ErrDenied)
	}
	_, err = g.FindAddress(ctx, page, pagerecord.PersonHash("kim@example.com"), pagerecord.PersonAddress)
	want(t, err, pagerecord.ErrDenied)

	p := load(t, f, page)
	c := talk{t, s, p, grant.ID}
	must(t, c.say(alice, 11, pagerecord.GuestComment{Block: "block-0", Body: "Signed in"}))
	waiting := c.place(alice, 12, pagerecord.GuestComment{Block: "block-0", Body: "too late"})
	for _, err := range f.End(grant.ID, func() error { return s.Say(ctx, p, waiting) }) {
		want(t, err, pagerecord.ErrDenied)
	}
	_, err = g.FindAddress(ctx, page, hash, pagerecord.PersonAddress)
	want(t, err, pagerecord.ErrDenied)
}

// maker stores more addresses, as the store of a share service does.
type maker interface {
	MakeAddresses(ctx context.Context, hashes [][32]byte, list []pagerecord.Address) error
}

func checkFreeze(t *testing.T, f Fixture) {
	ctx, s := t.Context(), f.Store.(pageowner.Beside)
	f.Invite("")
	stands := func(want pagerecord.State, revision uint64) {
		t.Helper()
		receipt := ""
		if revision > 0 {
			receipt = "receipt"
		}
		if at := must2(s.Standing(ctx, page))(t); at != (pagerecord.Standing{State: want, Revision: revision, Receipt: receipt}) {
			t.Fatalf("it stands %+v, want %s at %d", at, want, revision)
		}
	}
	stands(pagerecord.None, 0)
	_, err := s.Freeze(ctx, page)
	want(t, err, pagerecord.ErrNoPage)
	stands(pagerecord.None, 0)

	list := []pagerecord.Address{{ID: uuid(1), Page: page, Edit: true, Kind: pagerecord.BrowserAddress, Made: now}, {ID: uuid(2), Page: page, Kind: pagerecord.BrowserAddress, Made: now}}
	must2(s.Stage(ctx, page, "receipt"))(t)
	must(t, s.Publish(ctx, must2(s.Fresh(page))(t), now, parts("One"), [][32]byte{{1}, {2}}, list, "receipt"))
	p := load(t, f, page)
	must(t, f.Know(ctx, p, "early", uuid(1), uuid(1), now))
	write := func(writer, guest string, number uint64) error {
		return f.Save(ctx, p, []*pagerecord.Step{{Change: pagerecord.Change{Revision: p.Revision + 1, At: now, Value: []byte("{}")}, Writer: writer, Guest: guest, From: pagerecord.Writer{Device: guest, Number: number, Hash: []byte("h")}}})
	}
	file := func(guest string) error {
		return f.Save(ctx, p, []*pagerecord.Step{{Change: pagerecord.Change{Revision: p.Revision + 1, At: now}, Guest: guest, Parts: map[string][]byte{"meta": []byte(`{"title":"Two"}`)}}})
	}
	c := talk{t, s, p, uuid(1)}
	must(t, write("early", uuid(1), 1))
	must(t, c.say(alice, 11, pagerecord.GuestComment{Block: "block-0", Body: "Why?"}))
	stands(pagerecord.Live, 2)
	late := c.place(alice, 12, pagerecord.GuestComment{Block: "block-0", Body: "late"})

	for range 2 { // again changes nothing
		if at := must2(s.Freeze(ctx, page))(t); at != 2 {
			t.Fatal("frozen at", at)
		}
		stands(pagerecord.Frozen, 2)
	}
	want(t, write("early", uuid(1), 2), pagerecord.ErrFrozen)
	want(t, file(uuid(1)), pagerecord.ErrFrozen)
	want(t, s.Say(ctx, p, late), pagerecord.ErrFrozen)
	want(t, f.Know(ctx, p, "new", uuid(1), uuid(1), now), pagerecord.ErrFrozen)
	want(t, f.Store.(maker).MakeAddresses(ctx, [][32]byte{{3}}, []pagerecord.Address{{ID: uuid(3), Page: page, Edit: true, Kind: pagerecord.BrowserAddress, Made: now}}), pagerecord.ErrFrozen)
	want(t, file(uuid(2)), pagerecord.ErrDenied) // it may only view
	for _, err := range f.End(uuid(1), func() error { return file(uuid(1)) }) {
		want(t, err, pagerecord.ErrDenied) // an ended one hears no more than that
	}

	must(t, f.Close())
	again := f.Reopen()
	s = again.(pageowner.Beside)
	stands(pagerecord.Frozen, 2)
	p = load(t, again, page) // it is read all the same
	if got := shown(ctx, t, s, p); p.Revision != 2 || len(got) != 1 {
		t.Fatal(p.Revision, got)
	}
	for range 2 {
		must(t, again.Delete(ctx, page))
		stands(pagerecord.Retired, 0)
		_, err = s.Freeze(ctx, page)
		want(t, err, pagerecord.ErrNoPage)
	}
}

// A page is known before it comes, and only the request noted for it makes it.
func checkStage(t *testing.T, f Fixture) {
	ctx, s := t.Context(), f.Store.(pageowner.Beside)
	f.Invite("")
	list := []pagerecord.Address{{ID: uuid(1), Page: page, Edit: true, Kind: pagerecord.BrowserAddress, Made: now}}
	publish := func(receipt string) error {
		return s.Publish(ctx, must2(s.Fresh(page))(t), now, parts("One"), [][32]byte{{1}}, list, receipt)
	}
	want(t, publish("receipt"), pagerecord.ErrPageTaken) // not noted
	want(t, publish(""), pagerecord.ErrPageTaken)
	staged := pagerecord.Standing{State: pagerecord.Staged, Receipt: "receipt"}
	for range 2 {
		if at := must2(s.Stage(ctx, page, "receipt"))(t); at != staged {
			t.Fatal(at)
		}
		_, err := s.Stage(ctx, page, "another")
		want(t, err, pagerecord.ErrPageTaken)
		want(t, publish("another"), pagerecord.ErrPageTaken)
		_, err = s.Freeze(ctx, page)
		want(t, err, pagerecord.ErrNoPage)
		again := f.Reopen()
		s = again.(pageowner.Beside)
		if at := must2(s.Standing(ctx, page))(t); at != staged {
			t.Fatal(at)
		}
		absent(t, again)
	}
	must(t, publish("receipt"))
	if at := must2(s.Stage(ctx, page, "receipt"))(t); at.State != pagerecord.Live || at.Revision != 1 {
		t.Fatal(at)
	}
	want(t, publish("receipt"), pagerecord.ErrPageTaken)
}

// Retired is the end of an ID.
func checkRetire(t *testing.T, f Fixture) {
	ctx, s := t.Context(), f.Store.(pageowner.Beside)
	f.Invite("")
	must2(s.Stage(ctx, page, "receipt"))(t)
	must(t, f.Delete(ctx, page))
	_, err := s.Stage(ctx, page, "receipt")
	want(t, err, pagerecord.ErrPageTaken)
	if at := must2(s.Standing(ctx, page))(t); at.State != pagerecord.Retired {
		t.Fatal(at)
	}
	list := []pagerecord.Address{{ID: uuid(1), Page: page, Edit: true, Kind: pagerecord.BrowserAddress, Made: now}}
	want(t, s.Publish(ctx, must2(s.Fresh(page))(t), now, parts("One"), [][32]byte{{1}}, list, "receipt"), pagerecord.ErrPageTaken)
	absent(t, f)
}

// A page that was shared before a page had a state is live, and comes home.
func checkOlder(t *testing.T, f Fixture) {
	ctx, s := t.Context(), f.Store.(pageowner.Beside)
	f.Invite("")
	must2(s.Stage(ctx, page, "receipt"))(t)
	list := []pagerecord.Address{{ID: uuid(1), Page: page, Edit: true, Kind: pagerecord.BrowserAddress, Made: now}}
	must(t, s.Publish(ctx, must2(s.Fresh(page))(t), now, parts("One"), [][32]byte{{1}}, list, "receipt"))
	f.Older()
	p := load(t, f, page)
	change := func() error {
		return f.Save(ctx, p, []*pagerecord.Step{{Change: pagerecord.Change{Revision: p.Revision + 1, At: now}, Guest: uuid(1), Parts: map[string][]byte{"meta": []byte(`{"title":"Two"}`)}}})
	}
	must(t, change())
	if at := must2(s.Standing(ctx, page))(t); at != (pagerecord.Standing{State: pagerecord.Live, Revision: 2}) {
		t.Fatal(at)
	}
	_, err := s.Stage(ctx, page, "receipt")
	want(t, err, pagerecord.ErrPageTaken)
	for range 2 {
		if at := must2(s.Freeze(ctx, page))(t); at != 2 {
			t.Fatal("frozen at", at)
		}
	}
	p = load(t, f, page)
	want(t, change(), pagerecord.ErrFrozen)
	must(t, f.Delete(ctx, page))
	if at := must2(s.Standing(ctx, page))(t); at.State != pagerecord.Retired {
		t.Fatal(at)
	}
}
