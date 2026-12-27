package page

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// typist is an open tab on a page of blocks, with the page store on.
type typist struct {
	*fixture
	t      *testing.T
	number uint64
	sub    *pageowner.Sub
	text   string // of the first block, as the last edit of space.db left it
}

const typedPage, firstBlock = 7, 11

func newTypist(t *testing.T) *typist {
	t.Helper()
	return typistOn(t, setup(t))
}

func typistOn(t *testing.T, space *fixture) *typist {
	t.Helper()
	return typistWith(t, space, Object{})
}

// typistWith has the tab open on a page that was made with blocks.
func typistWith(t *testing.T, space *fixture, blocks Object) *typist {
	t.Helper()
	f := &typist{fixture: space, t: t, text: "Start."}
	if f.Pages == nil {
		f.startPages(t)
	}
	check(t, f.Create(t.Context(), id(typedPage), f.local, Object{"html": "", "meta": Object{"title": "Typed", "pageType": "blocks"}, "blocks": blocks}))
	v, err := f.Read(t.Context(), id(typedPage))
	check(t, err)
	_, err = f.batch(v, Object{"op": "insert", "id": id(firstBlock), "type": "paragraph", "text": f.text})
	check(t, err)
	f.join()
	return f
}

func (f *typist) join() {
	f.t.Helper()
	_, err := f.Read(f.t.Context(), id(typedPage))
	check(f.t, err)
	p, err := f.Pages.Open(f.t.Context(), id(typedPage), time.Now())
	check(f.t, err)
	check(f.t, p.Admit(f.t.Context(), id(2)))
	f.number = 0
	f.sub, _, err = p.Join(f.t.Context(), id(2), "", colabmodel.NewGeneratedID(), true, 0, uint64(time.Now().UnixMilli()))
	check(f.t, err)
}

// typed puts text at the start of the first block, from an open tab.
func (f *typist) typed(text string) {
	f.t.Helper()
	check(f.t, f.tryTyped(text))
}

func (f *typist) tryTyped(text string) error {
	f.t.Helper()
	p, err := f.Pages.Open(f.t.Context(), id(typedPage), time.Now())
	check(f.t, err)
	_, revision := p.View()
	_, err = p.Change(f.t.Context(), f.sub, colabschema.PageChange{Number: f.number + 1, Base: revision, Ops: []colabschema.PageOp{{ID: id(firstBlock), Text: colabschema.Delta{{Insert: text}}}}},
		Object{"writerId": id(2), "timeMs": json.Number(number(uint64(time.Now().UnixMilli())))})
	if err == nil {
		f.number++
		f.text = text + f.text
	}
	return err
}

func blockText(t *testing.T, v *View) string {
	t.Helper()
	return str(object(object(object(v.Content["blocks"])[id(firstBlock)])["text"])["s"])
}

// stored is the first block in space.db, without asking the page store.
func (f *typist) stored() string {
	f.t.Helper()
	v, err := f.readStored(f.t.Context(), id(typedPage))
	check(f.t, err)
	return blockText(f.t, v)
}

func (f *fixture) format(t *testing.T) (version int) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(f.root, "colab", "space.db")+"?mode=ro&_pragma=busy_timeout(5000)")
	check(t, err)
	defer db.Close()
	check(t, db.QueryRow("PRAGMA user_version").Scan(&version))
	return version
}

func (f *typist) edit(v *View, text string) ([]byte, error) {
	f.t.Helper()
	return f.batch(v, Object{"op": "text", "id": id(firstBlock), "set": text, "base": blockText(f.t, v)})
}

// batch is a block edit that goes to space.db, as a command's.
func (f *typist) batch(v *View, op Object) ([]byte, error) {
	f.t.Helper()
	p, err := f.PrepareContent(f.t.Context(), v, f.local, colabmodel.NewGeneratedID(), colabdecoder.ContentEdit{Structured: Object{"kind": "blocks", "action": "block.batch",
		"body":        Object{"ops": []any{op}},
		"attribution": Object{"writerId": f.local.ID, "timeMs": json.Number("1")}}})
	check(f.t, err)
	raw, _, err := f.Commit(f.t.Context(), p)
	return raw, err
}

func TestTypedTextIsWrittenBackBeforeAnyoneReadsThePage(t *testing.T) {
	f := newTypist(t)
	f.typed("One. ")
	if f.stored() != "Start." || f.format(t) != colabstore.SchemaVersion+1 {
		t.Fatal("space.db does not say that newer text exists")
	}
	f.typed("Two. ")
	v, err := f.Read(t.Context(), id(typedPage))
	check(t, err)
	if got := blockText(t, v); got != f.text || f.stored() != f.text || f.format(t) != colabstore.SchemaVersion {
		t.Fatal(got, f.stored(), f.format(t))
	}
	// Nothing is left to do, and the next letter starts over.
	if due := f.Pages.Due(time.Now(), 0, 0); len(due) > 0 {
		t.Fatal("written back, and still due", due)
	}
	f.typed("Three. ")
	if f.format(t) != colabstore.SchemaVersion+1 {
		t.Fatal("the second time was not marked")
	}
}

// A command asks for it while the serve's own timer is at it (#8368).
func TestTwoWriteBacksAtOnceBothSucceed(t *testing.T) {
	f := newTypist(t)
	for round := range 4 {
		f.typed(string(rune('a' + round)))
		errs := make(chan error, 4)
		for range cap(errs) {
			go func() { errs <- f.WriteBack(t.Context(), id(typedPage)) }()
		}
		for range cap(errs) {
			if err := <-errs; err != nil {
				t.Error(err)
			}
		}
		if f.stored() != f.text {
			t.Fatal(f.stored(), f.text)
		}
	}
}

func TestNobodyElseWritesAPageThatIsNotWrittenBack(t *testing.T) {
	f := newTypist(t)
	before, err := f.Read(t.Context(), id(typedPage))
	check(t, err)
	f.typed("Typed. ")
	raw, err := f.edit(before, "Overwritten.")
	check(t, err)
	var out colabstore.Outcome
	check(t, json.Unmarshal(raw, &out))
	if out.Status != "rejected" || out.Code != "COLAB_STALE_BASE" || f.stored() != "Start." {
		t.Fatal(out, f.stored())
	}
	// Archiving would end every later write. Comments go on.
	if _, err = f.Transition(t.Context(), before, colabmodel.NewGeneratedID(), "page.archive", Object{}, nil); !errors.Is(err, colabstore.ErrConflict) {
		t.Fatal(err)
	}
	// After a fresh read the same edit works, and the typed text is in it.
	v, err := f.Read(t.Context(), id(typedPage))
	check(t, err)
	if _, err = f.edit(v, f.text+" More."); err != nil || f.stored() != "Typed. Start. More." {
		t.Fatal(err, f.stored())
	}
}

// An edit of space.db that the page store has not seen comes first.
func TestAChangeWaitsForWhatSpaceHasAlready(t *testing.T) {
	f := newTypist(t)
	v, err := f.readStored(t.Context(), id(typedPage))
	check(t, err)
	_, err = f.edit(v, "Start. From a command.")
	check(t, err)
	f.typed("Typed. ")
	v, err = f.Read(t.Context(), id(typedPage))
	check(t, err)
	if got := blockText(t, v); got != "Typed. Start. From a command." {
		t.Fatal(got)
	}
}

// A serve can end between any two steps. The next one finishes the work, once.
func TestANewServeWritesBackWhatACrashLeft(t *testing.T) {
	t.Run("after the mark", func(t *testing.T) {
		f := newTypist(t)
		v, err := f.Read(t.Context(), id(typedPage))
		check(t, err)
		content, err := v.ContentRevision()
		check(t, err)
		check(t, f.MarkUnwritten(t.Context(), id(typedPage), content))
		f.startPages(t)
		if f.stored() != "Start." || f.format(t) != colabstore.SchemaVersion {
			t.Fatal(f.stored(), f.format(t))
		}
	})
	t.Run("after the change", func(t *testing.T) {
		f := newTypist(t)
		f.typed("One. ")
		f.typed("Two. ")
		f.startPages(t)
		if f.stored() != f.text || f.format(t) != colabstore.SchemaVersion {
			t.Fatal(f.stored(), f.format(t))
		}
		f.join()
		f.typed("Three. ")
		check(t, f.WriteBack(t.Context(), id(typedPage)))
		if f.stored() != f.text {
			t.Fatal(f.stored())
		}
	})
	t.Run("after a write-back that was not the last", func(t *testing.T) {
		f := newTypist(t)
		f.typed("One. ")
		newest, revision, err := f.Pages.Unwritten(t.Context(), id(typedPage), time.Now())
		check(t, err)
		v, err := f.readStored(t.Context(), id(typedPage))
		check(t, err)
		f.typed("Two. ")
		p, err := f.PrepareContent(t.Context(), v, f.local, colabmodel.NewGeneratedID(), colabdecoder.ContentEdit{Structured: Object{"kind": "content", "action": "page.write-back", "body": Object{"html": newest.HTML, "meta": newest.Meta, "blocks": newest.Blocks}}})
		check(t, err)
		check(t, f.Pages.WriteBack(id(typedPage), revision, func(last bool) (string, error) {
			if last {
				t.Error("newer text exists")
			}
			_, content, err := f.Store.PublishWriteBack(t.Context(), f.Key, p.base, p.job, p.packet, last)
			return content, err
		}))
		if f.stored() != "One. Start." || f.format(t) != colabstore.SchemaVersion+1 {
			t.Fatal(f.stored(), f.format(t))
		}
		f.startPages(t)
		if f.stored() != f.text || f.format(t) != colabstore.SchemaVersion {
			t.Fatal(f.stored(), f.format(t))
		}
	})
}

// Typing goes on while a page is written back, and comments land in between.
func TestAWriteBackWaitsForNobody(t *testing.T) {
	f := newTypist(t)
	done := make(chan error)
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				done <- nil
				return
			default:
				if err := f.WriteBack(t.Context(), id(typedPage)); err != nil {
					done <- err
					return
				}
			}
		}
	}()
	for range 60 {
		f.typed("x")
	}
	close(stop)
	check(t, <-done)
	check(t, f.WriteBack(t.Context(), id(typedPage)))
	if f.stored() != f.text || f.format(t) != colabstore.SchemaVersion {
		t.Fatal(f.stored(), f.format(t))
	}
}

// change is one change of the tab, which the page confirms.
func (f *typist) change(ops ...colabschema.PageOp) {
	f.t.Helper()
	p, err := f.Pages.Open(f.t.Context(), id(typedPage), time.Now())
	check(f.t, err)
	_, revision := p.View()
	f.number++
	_, err = p.Change(f.t.Context(), f.sub, colabschema.PageChange{Number: f.number, Base: revision, Ops: ops}, Object{"writerId": id(2), "timeMs": json.Number("1")})
	check(f.t, err)
}

// Many changes between two write-backs, or one alone, can be more than one
// signed update holds.
func TestAnyAmountOfTextIsWrittenBack(t *testing.T) {
	inserts := func(from, count int) (edit colabschema.PageOp) {
		var ops []any
		for n := range count {
			ops = append(ops, Object{"op": "insert", "id": id(from + n), "type": "paragraph", "text": strings.Repeat("w", 64_000)})
		}
		return colabschema.PageOp{Edit: Object{"kind": "blocks", "action": "block.batch", "body": Object{"ops": ops}}}
	}
	for name, write := range map[string]func(*typist){
		"one change": func(f *typist) { f.change(inserts(100, 15)) },
		"many changes, up to a full page": func(f *typist) {
			for n := range 64 {
				f.change(inserts(100+n, 1))
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTypist(t)
			write(f)
			p, err := f.Pages.Open(t.Context(), id(typedPage), time.Now())
			check(t, err)
			typed, _ := p.View()
			check(t, f.WriteBack(t.Context(), id(typedPage)))
			v, err := f.readStored(t.Context(), id(typedPage))
			check(t, err)
			stored, err := pageowner.PageState(v.Content)
			check(t, err)
			if !reflect.DeepEqual(stored.Blocks, typed.Blocks) {
				t.Fatal("space.db has other blocks than the page", len(stored.Blocks), len(typed.Blocks))
			}
			f.typed("More. ") // and it goes on
			check(t, f.WriteBack(t.Context(), id(typedPage)))
		})
	}
}

// A page takes marks until it is full, and all that it took is written back.
func TestAPageFullOfMarksIsWrittenBack(t *testing.T) {
	f := newTypist(t)
	p, err := f.Pages.Open(t.Context(), id(typedPage), time.Now())
	check(t, err)
	var refused *colabschema.BlockRefused
	blocks := 0
	for ; refused == nil && blocks < 20; blocks++ {
		_, revision := p.View()
		insert := Object{"op": "insert", "id": id(100 + blocks), "type": "paragraph", "markdown": true, "text": strings.Repeat("**a**b", 5000)}
		_, err = p.Change(t.Context(), f.sub, colabschema.PageChange{Number: f.number + 1, Base: revision, Ops: []colabschema.PageOp{
			{Edit: Object{"kind": "blocks", "action": "block.batch", "body": Object{"ops": []any{insert}}}},
		}}, Object{"writerId": id(2), "timeMs": json.Number("1")})
		if err == nil {
			f.number++
		} else if !errors.As(err, &refused) {
			t.Fatal(err)
		}
	}
	if refused == nil || !strings.Contains(refused.Reason, "each mark") || blocks < 4 {
		t.Fatal(blocks, refused)
	}
	for _, more := range []string{"", "More. "} {
		if more != "" {
			f.typed(more)
		}
		typed, _ := p.View()
		check(t, f.WriteBack(t.Context(), id(typedPage)))
		v, err := f.readStored(t.Context(), id(typedPage))
		check(t, err)
		stored, err := pageowner.PageState(v.Content)
		check(t, err)
		if !reflect.DeepEqual(stored.Blocks, typed.Blocks) {
			t.Fatal("space.db has other blocks than the page", len(stored.Blocks), len(typed.Blocks))
		}
	}
}

// A page from before the limit can hold more marks than that. It opens, exports
// and takes what makes it smaller, until it can be typed into again.
func TestAPageWithTooManyMarksCanShrink(t *testing.T) {
	var runs []colabschema.TextRun
	for range 5000 {
		runs = append(runs, colabschema.TextRun{Text: "a", Marks: map[string]*string{"bold": nil}}, colabschema.TextRun{Text: "b"})
	}
	text, ok := colabschema.RichTextValue(runs)
	if !ok {
		t.Fatal("no text")
	}
	blocks := Object{}
	for n := range 6 {
		blocks[id(100+n)] = Object{"type": "paragraph", "parent": "root", "pos": string(rune('a'+n)) + "V", "props": Object{}, "text": text}
	}
	// No page gets this many marks at once any more, so making it may take longer.
	space := setup(t)
	check(t, space.Decoder.SetDeadline(time.Minute))
	f := typistWith(t, space, blocks)
	check(t, space.Decoder.SetDeadline(colabdecoder.Deadline))
	v, err := f.Read(t.Context(), id(typedPage))
	check(t, err)
	bundle, err := v.Export(10, ExportAssets{RenderBlocks: RenderBlocksHTML})
	check(t, err)
	if n := strings.Count(string(bundle.File("page.html")), "<strong>"); n != 30_000 || len(object(v.Content["blocks"])) != 7 {
		t.Fatal(n, len(object(v.Content["blocks"])))
	}
	var refused *colabschema.BlockRefused
	if err = f.tryTyped("x"); !errors.As(err, &refused) || !strings.Contains(refused.Reason, "remove formatting or split the page") {
		t.Fatal(err)
	}
	f.change(colabschema.PageOp{ID: id(100), Format: &colabschema.TextFormat{From: 0, To: 10_000, Mark: "bold", Value: false}})
	f.change(colabschema.PageOp{Edit: Object{"kind": "blocks", "action": "block.batch", "body": Object{"ops": []any{Object{"op": "delete", "id": id(101)}}}}})
	f.typed("More. ")
	check(t, f.WriteBack(t.Context(), id(typedPage)))
	if f.stored() != "More. Start." {
		t.Fatal(f.stored())
	}
}

// A page that can keep no more changes is shortened instead of staying behind.
func TestAFullPageIsStillWrittenBack(t *testing.T) {
	f := newTypist(t)
	limit := (&View{}).tally("").UpdateLimit
	for range limit + 5 {
		f.typed("x")
		check(t, f.WriteBack(t.Context(), id(typedPage)))
	}
	if f.stored() != f.text {
		t.Fatal(len(f.stored()), len(f.text))
	}
}
