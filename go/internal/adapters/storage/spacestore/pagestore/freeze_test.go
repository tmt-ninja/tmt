package pagestore

import (
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
)

// A change is before the freeze and in the frozen revision, or it is refused.
func TestAFreezeWaitsForTheChangeUnderWay(t *testing.T) {
	const page, guest = "10000000-0000-4000-8000-000000000001", "30000000-0000-4000-8000-000000000001"
	ctx, f := t.Context(), storeFixture(t)
	f.Invite("")
	s := f.Store.(*Store)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := s.Stage(ctx, page, "receipt")
	check(err)
	fresh, err := s.Fresh(page)
	check(err)
	check(s.Publish(ctx, fresh, 1, map[string][]byte{"meta": []byte("{}")}, [][32]byte{{1}}, []pagerecord.Address{{ID: guest, Page: page, Edit: true, Kind: pagerecord.BrowserAddress, Made: 1}}, "receipt"))
	p, err := s.Load(ctx, page)
	check(err)

	type end struct {
		revision uint64
		err      error
	}
	some, done := make(chan struct{}), make(chan end, 1)
	go func() {
		stored := p.Revision
		for n := stored + 1; ; n++ {
			err := s.Save(ctx, p, []*pagerecord.Step{{Change: pagerecord.Change{Revision: n, At: 1}, Guest: guest, Parts: map[string][]byte{"meta": []byte(`{"title":"More"}`)}}})
			if err != nil {
				done <- end{stored, err}
				return
			}
			if p.Revision = n; n == 20 {
				close(some)
			}
			stored = n
		}
	}()
	select {
	case <-some:
	case last := <-done:
		t.Fatal("the writer stopped early", last)
	}
	frozen, err := s.Freeze(ctx, page)
	check(err)
	last := <-done
	if !errors.Is(last.err, pagerecord.ErrFrozen) || last.revision != frozen {
		t.Fatal("frozen at", frozen, "the last change stored is", last)
	}
	after, err := s.Load(ctx, page)
	check(err)
	if after.Revision != frozen {
		t.Fatal(after.Revision, frozen)
	}
}
