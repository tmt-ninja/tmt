//go:build !wasm

package objectstore

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/sharepage"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
)

// sizeOf returns what the rows of blocks add up to.
func sizeOf(t *testing.T, s *Store) (size int) {
	t.Helper()
	if err := s.db.(*local).db.QueryRow("SELECT sum(size) FROM packs").Scan(&size); err != nil {
		t.Fatal(err)
	}
	return
}

// The largest page takes few rows, none of them large. A block that grows above
// the limit moves to a row of its own, and back when it shrinks.
func TestBlocksShareRowsOnTheLargestPage(t *testing.T) {
	ctx := t.Context()
	s := fixture(t).Store.(*Store)
	want := map[string][]byte{"meta": []byte(`{"title":"Sample"}`), "html": []byte(`""`)}
	id := func(i int) string { return fmt.Sprintf("10000000-0000-4000-8000-%012d", i) }
	value := func(n int) []byte {
		return []byte(`"` + strings.Repeat("ü", (n-2)/2) + strings.Repeat("x", n%2) + `"`)
	}
	const small = 1500
	for i := range 2048 {
		want[id(i)] = value(small)
	}
	const wide = 14
	for i := range wide {
		want[id(i)] = value(ownRow + i%2)
	}
	total := func() int {
		n := sharepage.HostedBraces(1) + len(want["meta"])
		for id, raw := range want {
			if id != "meta" && id != "html" {
				n += sharepage.HostedBlockBytes(id, raw)
			}
		}
		return n
	}
	want[id(wide)] = value(small + limit - total())
	if got := total(); got != limit {
		t.Fatal("the page is not the largest one:", got)
	}
	if err := s.Create(ctx, s.id, 1, want, nil); err != nil {
		t.Fatal(err)
	}
	var p *pagerecord.Page
	check := func() {
		t.Helper()
		var err error
		if p, err = s.Load(ctx, s.id); err != nil || !maps.EqualFunc(p.Parts, want, slices.Equal) {
			t.Fatal("the page is another one", err)
		}
		var rows, blocks, size, large, alone int
		q := "SELECT count(*),sum(blocks),(SELECT size FROM page),max(CASE WHEN id LIKE 'pack %' THEN length(CAST(value AS BLOB)) END),sum(id LIKE 'block %') FROM packs"
		if err = s.db.(*local).db.QueryRow(q).Scan(&rows, &blocks, &size, &large, &alone); err != nil {
			t.Fatal(err)
		}
		above := 0
		for _, raw := range want {
			if len(raw) > ownRow {
				above++
			}
		}
		if blocks != len(want)-2 || size != total() || alone != above || rows > 2+packs+above || large > 1<<20 {
			t.Fatal("rows, blocks, size, largest, alone:", rows, blocks, size, large, alone, "of", total(), above)
		}
	}
	save := func(parts map[string][]byte) error {
		return s.Save(ctx, p, []*pagerecord.Step{{Change: pagerecord.Change{Revision: p.Revision + 1}, Parts: parts}})
	}
	check()
	if err := save(map[string][]byte{id(5000): []byte("{}")}); err != ErrCapacity {
		t.Fatal("more than the largest page:", err)
	}
	check()
	for _, parts := range []map[string][]byte{
		{id(0): value(10), id(1): value(ownRow), id(wide): nil}, // smaller, and one goes
		{id(20): value(ownRow + 1), id(21): value(ownRow)},      // one byte apart
		{id(20): value(ownRow + 2)},                             // stays alone
		{id(20): nil, id(21): value(ownRow + 1), id(22): nil},   // each kind goes
		{id(21): value(20), id(6000): value(20), id(7000): nil}, // back, a new one, and none
	} {
		if err := save(parts); err != nil {
			t.Fatal(err)
		}
		for id, raw := range parts {
			if want[id] = raw; raw == nil {
				delete(want, id)
			}
		}
		check()
	}
}

func TestADamagedRowOfBlocksIsRefused(t *testing.T) {
	blocks := map[string][]byte{"a b": []byte("1 2 x"), "ü": []byte(`{"ü":"1"}`)}
	raw, got := pack(blocks), map[string][]byte{}
	if err := unpack(raw, got); err != nil || !maps.EqualFunc(got, blocks, bytes.Equal) {
		t.Fatal(got, err)
	}
	for i := 1; i < len(raw); i++ {
		if i == len(raw)-len(pack(map[string][]byte{"ü": blocks["ü"]})) {
			continue // there one block ends
		}
		if unpack(raw[:i], map[string][]byte{}) == nil {
			t.Error("a cut row was read:", raw[:i])
		}
	}
	for _, raw := range []string{"-1 2 ab", "1 -1 a", "x", "99999999999999999999 1 a", "3 3 ab"} {
		if unpack(raw, map[string][]byte{}) == nil {
			t.Error("read:", raw)
		}
	}
}

// Changes that are together too large go, also when the turn made several.
func TestKeptChangesStayBelowTheirSize(t *testing.T) {
	ctx := t.Context()
	s := fixture(t).Store.(*Store)
	if err := s.Create(ctx, s.id, 1, map[string][]byte{"meta": []byte("{}")}, nil); err != nil {
		t.Fatal(err)
	}
	p, err := s.Load(ctx, s.id)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		var steps []*pagerecord.Step
		for i := range 2 {
			steps = append(steps, &pagerecord.Step{KeepFrom: 1, Change: pagerecord.Change{Revision: p.Revision + uint64(i) + 1, At: 2, Value: bytes.Repeat([]byte("x"), keptBytes/4)}})
		}
		if err = s.Save(ctx, p, steps); err != nil {
			t.Fatal(err)
		}
	}
	if p, err = s.Load(ctx, s.id); err != nil || len(p.Changes) != 4 || p.Changes[0].Revision != 4 {
		t.Fatal(len(p.Changes), err)
	}
	// An owner who has already seen more than the page keeps says so.
	step := &pagerecord.Step{KeepFrom: 7, Change: pagerecord.Change{Revision: 8, At: 2, Value: []byte("{}")}}
	if err = s.Save(ctx, p, []*pagerecord.Step{step}); err != nil {
		t.Fatal(err)
	}
	if p, err = s.Load(ctx, s.id); err != nil || len(p.Changes) != 2 {
		t.Fatal(len(p.Changes), err)
	}
}

// A turn for one tab reads only that one, and cannot take another's place.
func TestATurnReadsOnlyItsWriter(t *testing.T) {
	ctx := t.Context()
	s := fixture(t).Store.(*Store)
	if err := s.Create(ctx, s.id, 1, map[string][]byte{"meta": []byte("{}")}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.(*local).db.Exec("INSERT INTO writers VALUES('first','device',3,1,'',1),('second','device',5,1,'',1)"); err != nil {
		t.Fatal(err)
	}
	for only, want := range map[string]int{"first": 1, "third": 0} {
		s.Only(only)
		p, err := s.Load(ctx, s.id)
		if err != nil || len(p.Writers) != want || want == 1 && p.Writers[only].Number != 3 {
			t.Fatal(only, p.Writers, err)
		}
		if again, err := s.Recount(ctx, p); err != nil || len(again) != want {
			t.Fatal(only, again, err)
		}
	}
}

// checkTrash compares what the page row says of the trash with the trash.
func checkTrash(t *testing.T, s *Store, blocks, held int) {
	t.Helper()
	const q = "SELECT trash_count,trash_bytes,trash_held,count(trash.id),coalesce(sum(trash.size),0),coalesce(sum(until=0),0) FROM page LEFT JOIN trash"
	var says, has [3]int
	if err := s.db.(*local).db.QueryRow(q).Scan(&says[0], &says[1], &says[2], &has[0], &has[1], &has[2]); err != nil {
		t.Fatal(err)
	}
	p, err := s.Load(t.Context(), s.id)
	if err != nil || says != has || has[0] != blocks || has[2] != held || p.Left != (pagerecord.Left{Blocks: has[0], Bytes: has[1], Held: held > 0}) {
		t.Fatal("the page row says", says, "the trash has", has, "want", blocks, held, p.Left, err)
	}
}

func TestThePageKnowsWhatItsTrashHolds(t *testing.T) {
	ctx := t.Context()
	s := fixture(t).Store.(*Store)
	gone := func(until uint64, value string) *pagerecord.Trashed {
		return &pagerecord.Trashed{HiddenBlock: pageschema.HiddenBlock{Until: until}, Value: []byte(value)}
	}
	if err := s.Create(ctx, s.id, 1, map[string][]byte{"meta": []byte("{}")}, map[string]*pagerecord.Trashed{"a": gone(0, "{}"), "b": gone(5, "{}")}); err != nil {
		t.Fatal(err)
	}
	checkTrash(t, s, 2, 1)
	for _, step := range []struct {
		trash        map[string]*pagerecord.Trashed
		blocks, held int
	}{
		{map[string]*pagerecord.Trashed{"c": gone(9, `{"ü":1}`), "never": nil}, 3, 1},
		{map[string]*pagerecord.Trashed{"a": gone(7, `{"longer":1}`), "b": gone(0, "{}")}, 3, 1},
		{map[string]*pagerecord.Trashed{"b": nil}, 2, 0},
	} {
		p, err := s.Load(ctx, s.id)
		if err != nil {
			t.Fatal(err)
		}
		change := pagerecord.Change{Revision: p.Revision + 1}
		if err = s.Save(ctx, p, []*pagerecord.Step{{Change: change, Trash: step.trash}}); err != nil {
			t.Fatal(err)
		}
		checkTrash(t, s, step.blocks, step.held)
		// A change that is refused leaves the sums alone.
		if p, err = s.Load(ctx, s.id); err != nil {
			t.Fatal(err)
		}
		change.Revision++
		refused := &pagerecord.Step{Change: change, Trash: map[string]*pagerecord.Trashed{"d": gone(9, "{}")}, Parts: map[string][]byte{"d": bytes.Repeat([]byte("x"), limit)}}
		if err = s.Save(ctx, p, []*pagerecord.Step{refused}); err != ErrCapacity {
			t.Fatal(err)
		}
		checkTrash(t, s, step.blocks, step.held)
	}
	if err := s.Expire(ctx, 8); err != nil {
		t.Fatal(err)
	}
	checkTrash(t, s, 1, 0)
	if err := s.Expire(ctx, 10); err != nil {
		t.Fatal(err)
	}
	checkTrash(t, s, 0, 0)
}
