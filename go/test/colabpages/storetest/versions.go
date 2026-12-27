package storetest

import (
	"cmp"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
)

// The versions that stay are always the newest that fit, whatever happened to
// the store in between: a restart, another owner, a save that failed after it
// wrote, and an expiry.
func checkTheOldestVersionsGoFirst(t *testing.T, f Fixture) {
	type row struct {
		id       string
		revision uint64
		at       uint64
		size     int
	}
	ctx, s := t.Context(), f.Store
	must(t, s.Create(ctx, page, now, parts("One"), nil))
	p := load(t, s, page)
	random := rand.New(rand.NewPCG(3, 4))
	text := strings.Repeat("v", 60<<10)
	var all []row // the newest first
	fits := func() {
		slices.SortFunc(all, func(a, b row) int {
			return cmp.Or(cmp.Compare(b.at, a.at), cmp.Compare(b.revision, a.revision), cmp.Compare(a.id, b.id))
		})
		held := 0
		for i, r := range all {
			if held += r.size; held > pagerecord.VersionBytes {
				all = all[:i]
				return
			}
		}
	}
	step := func(at uint64) (*pagerecord.Step, []row) {
		out, rows := &pagerecord.Step{Change: pagerecord.Change{Revision: p.Revision + 1, At: at}}, []row{}
		for _, id := range []string{"a", "b", "c"}[:1+random.IntN(3)] {
			value := []byte(text[:1+random.IntN(len(text))])
			out.Versions = append(out.Versions, pagerecord.Version{ID: id, Value: value})
			rows = append(rows, row{id, p.Revision + 1, at, len(value)})
		}
		return out, rows
	}
	check := func(n int) {
		t.Helper()
		stored, err := s.AllVersions(ctx, p, now)
		must(t, err)
		var got, want []string
		for _, v := range stored {
			got = append(got, uuid(int(v.Revision))+v.ID)
		}
		for _, r := range all {
			want = append(want, uuid(int(r.revision))+r.id)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("change %d: %d versions, want %d", n, len(got), len(want))
		}
	}
	for n := range 700 {
		at := now + uint64(n)*1000 - uint64(random.IntN(5000)) // a clock may go back
		switch {
		case n%150 == 149:
			s = f.Reopen()
			p = load(t, s, page)
		case n%90 == 89:
			p = load(t, s, page)
		case n%70 == 69:
			// The first of the two is written, and then all of it fails.
			first, _ := step(at)
			second := &pagerecord.Step{Change: pagerecord.Change{Revision: p.Revision + 5, At: at}}
			want(t, s.Save(ctx, p, []*pagerecord.Step{first, second}), pagerecord.ErrNotOwner)
			check(n)
		case n == 400 || n == 600:
			before := now + uint64(n-60)*1000
			must(t, s.Expire(ctx, before+pagerecord.KeptFor))
			all = slices.DeleteFunc(all, func(r row) bool { return r.at < before })
		}
		next, rows := step(at)
		must(t, s.Save(ctx, p, []*pagerecord.Step{next}))
		all = append(all, rows...)
		fits()
		if n%20 == 0 || n > 395 && n < 420 {
			check(n)
		}
	}
	check(700)
}
