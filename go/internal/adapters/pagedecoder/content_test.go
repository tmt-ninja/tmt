package colabdecoder

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reearth/ygo/crdt"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

func TestContentBaselineAndEdit(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	owner, err := NewOwner(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.SetDeadline(time.Minute); err != nil {
		t.Fatal(err)
	}
	initial := object{"html": "first", "meta": object{"title": "Page", "originalAuthor": "creator", "publisherAgent": "creator"}}
	baseline, err := owner.Baseline(initial, nil)
	if err != nil {
		t.Fatal(err)
	}
	batch := Batch{Namespace: "content", Baseline: baseline}
	latest := "latest-agent"
	for _, edit := range []ContentEdit{{Source: strings.Repeat("😀a", 60000), PublisherAgent: &latest}, {Source: "latest"}, {Source: "latest"}} {
		updates, next, err := owner.PrepareContent(batch, initial, edit, nil)
		if err != nil {
			t.Fatal(err)
		}
		if (len(updates) == 0) != reflect.DeepEqual(initial, next) {
			t.Fatal("wrong noop")
		}
		batch.Updates = append(batch.Updates, updates...)
		reply, err := owner.Decode(batch, nil)
		if err != nil || !reflect.DeepEqual(reply.Projection, next) || asObject(next["meta"])["originalAuthor"] != "creator" {
			t.Fatal("replay", err)
		}
		initial = next
	}
	if has(asObject(initial["meta"]), "publisherAgent") {
		t.Fatal("publisher retained")
	}
}

func TestContentHistoryRebuildKeepsPendingForeignStructsAndDeleteSetsMergeOnly(t *testing.T) {
	rows := nativeRows(t)
	source, err := readRequest(stringsReader(rows["source: decode baseline and three updates"].Frame))
	if err != nil {
		t.Fatal(err)
	}
	owner := contentOwner(t, newChildFixture(t, ""))
	for _, row := range []struct{ name, html string }{{"source: rebuild keeps pending structs raw", "ello! world"}, {"delete-only: rebuild keeps the delete set raw", "ello"}} {
		req, err := readRequest(stringsReader(rows[row.name].Frame))
		if err != nil {
			t.Fatal(err)
		}
		rebuilt, err := owner.RebuildContent(req.Updates, nil)
		if err != nil {
			t.Fatal(err)
		}
		assertGone(t, rebuilt.ChildPID)
		merged, err := owner.Merge("content", req.Updates, nil)
		if err != nil || rebuilt.Projection != pendingProjection || base64URL(rebuilt.Merged) != rows[row.name].Merged || !reflect.DeepEqual(rebuilt.Merged, merged) {
			t.Fatalf("%s: %v", row.name, err)
		}
		decoded, err := owner.Decode(Batch{Namespace: "content", Baseline: source.Baseline, Updates: [][]byte{merged}}, nil)
		if err != nil || asObject(decoded.Projection)["html"] != row.html {
			t.Fatalf("%s: %v %v", row.name, decoded.Projection, err)
		}
		assertGone(t, decoded.ChildPID)
	}
}

func TestBlocksPageMetadata(t *testing.T) {
	var v struct {
		Cases []struct {
			Name, HTML, BlocksRoot string
			Meta                   object
			Valid                  bool
		}
	}
	file, err := os.Open("../../../../extensions/tmt-colab/contracts/vectors/blocks-page-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.UseNumber()
	if err = decoder.Decode(&v); err != nil {
		t.Fatal(err)
	}
	if len(v.Cases) != 68 {
		t.Fatal(len(v.Cases))
	}
	for _, r := range v.Cases {
		d := crdt.New(crdt.WithGC(false))
		declare(d, "content")
		d.Transact(func(tx *crdt.Transaction) {
			if r.HTML != "" {
				tx.GetText("html").Insert(tx, 0, r.HTML, nil)
			}
			meta := tx.GetMap("meta")
			meta.Set(tx, "title", "Page")
			for k, val := range r.Meta {
				value, ok := anyFromJSON(val)
				if !ok {
					t.Fatal(r.Name)
				}
				meta.Set(tx, k, value)
			}
			if r.BlocksRoot != "" {
				blocks := tx.GetMap("blocks")
				blocks.Set(tx, "entry", "live")
				if r.BlocksRoot == "emptied" {
					blocks.Delete(tx, "entry")
				}
			}
		})
		_, err := execute(Request{Namespace: "content", Baseline: crdt.EncodeStateAsUpdateV1(d, nil)}, false)
		if (err == nil) != r.Valid {
			t.Errorf("%s: %v", r.Name, err)
		}
	}
}

func TestBaselineKnownAnswersAndConcurrentReplay(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("../../../../extensions/tmt-colab/contracts/vectors", "baseline-v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rows []object
	if err := json.Unmarshal(raw, &rows); err != nil || len(rows) != 8 {
		t.Fatalf("baseline vectors %d: %v", len(rows), err)
	}
	f := newChildFixture(t, "")
	owner, err := NewOwner(f.program)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.SetDeadline(time.Minute); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		t.Run(row["title"].(string), func(t *testing.T) {
			source := row["source"].(string)
			meta := object{"title": row["title"]}
			for _, field := range []string{"publisherAgent", "originalAuthor", "creationRecipient", "layout", "layoutReason"} {
				if value, ok := row[field]; ok {
					meta[field] = value
				}
			}
			verify := func(update, commitment any, want bool) {
				t.Helper()
				action := object{"mode": "verify", "update": update, "commitment": commitment}
				req := object{"version": 1, "source": "", "source_digest": row["sourceDigest"], "title": row["title"], "action": action}
				f.forget(t)
				reply, err := owner.contentCall("baseline", marshaled(t, req), nil)
				assertBaselineReaped(t, f)
				if !want {
					if err != ErrRejected || reply != nil {
						t.Fatalf("wrong commitment returned result: %v", err)
					}
					return
				}
				if err != nil || reply["update"] != update || reply["commitment"] != commitment || reply["source_digest"] != row["sourceDigest"] {
					t.Fatalf("baseline verification: %v", err)
				}
			}
			verify(row["update"], row["commitment"], true)
			if alternate, ok := row["alternateUpdate"]; ok {
				verify(row["update"], row["alternateCommitment"], false)
				verify(alternate, row["alternateCommitment"], true)
			}
			view := object{"html": source, "meta": meta}
			f.forget(t)
			baseline, err := owner.Baseline(view, nil)
			if err != nil {
				t.Fatal(err)
			}
			assertBaselineReaped(t, f)
			_, actual, err := contentDoc([][]byte{baseline})
			if err != nil || !reflect.DeepEqual(actual, view) {
				t.Fatalf("baseline projection %v: %v", actual, err)
			}
			checkConcurrentBaseline(t, baseline, source)
		})
	}
}

func checkConcurrentBaseline(t *testing.T, baseline []byte, source string) {
	t.Helper()
	apply := func(d *crdt.Doc, update []byte) {
		t.Helper()
		if err := crdt.ApplyUpdateV1(d, update, nil); err != nil {
			t.Fatal(err)
		}
	}
	edit := func(id crdt.ClientID, text string) (*crdt.Doc, []byte) {
		d := crdt.New(crdt.WithClientID(id))
		apply(d, baseline)
		before := d.StateVector()
		d.Transact(func(tx *crdt.Transaction) { tx.GetText("html").Insert(tx, 0, text, nil) })
		return d, crdt.EncodeStateAsUpdateV1(d, before)
	}
	a, first := edit(41, "A")
	b, second := edit(42, "B")
	apply(a, second)
	apply(b, first)
	for _, doc := range []*crdt.Doc{a, b} {
		apply(doc, baseline)
		if got := doc.GetText("html").ToString(); got != "AB"+source {
			t.Fatalf("concurrent replay = %q", got)
		}
	}
	if !maps.Equal(a.StateVector(), b.StateVector()) {
		t.Fatal("replicas did not converge")
	}
}

func TestPrivateBaselineChildReturnsNoBytesOnInvalidFrames(t *testing.T) {
	f := newChildFixture(t, "")
	run := func(t *testing.T, raw []byte, valid bool) {
		f.forget(t)
		t.Helper()
		out, failure := invoke.Run(invoke.Request{Program: f.program, Args: []string{"__decoder", "baseline"}, Input: raw,
			Deadline: time.Now().Add(time.Minute), MaxStreamBytes: MaxFrameBytes, Launch: invoke.LaunchOptions{Environment: invoke.Environment{Kind: invoke.ClearAllowlist}}}, nil)
		if failure != nil {
			t.Fatal(failure)
		}
		assertBaselineReaped(t, f)
		if out.Status.Success() != valid {
			t.Fatalf("wanted success %t, got %v", valid, out.Status)
		}
		if valid {
			reply, err := parseFrame(out.Stdout)
			if err != nil || reply["input_hash"] != sum64(raw) {
				t.Fatalf("control reply: %v", err)
			}
		} else if len(out.Stdout) != 0 || !bytes.Contains(out.Stderr, []byte("decoder rejected")) {
			t.Fatalf("expected rejection without output, got %d bytes, %q", len(out.Stdout), out.Stderr)
		}
	}
	valid := object{"version": 1, "title": "title", "source": "ZXhhY3Q", "source_digest": sum64([]byte("exact")), "action": object{"mode": "produce"}}
	control, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	run(t, control, true)
	for field, value := range (object{"source_digest": sum64(nil), "version": 2, "source": "ZXhhY3Q=", "extra": true, "action": object{"mode": "produce", "extra": true}}) {
		t.Run(field, func(t *testing.T) {
			mutated := maps.Clone(valid)
			mutated[field] = value
			raw, err := json.Marshal(mutated)
			if err != nil {
				t.Fatal(err)
			}
			run(t, raw, false)
		})
	}
	run(t, append([]byte(`{"version":1,`), control[1:]...), false)
}

func assertBaselineReaped(t *testing.T, f childFixture) {
	t.Helper()
	pid := f.recordedPID(t)
	if pid <= 0 {
		t.Fatal("baseline child did not record its PID")
	}
	assertGone(t, pid)
}

func TestRebuildRejectsTheSamePageWithEarlierClientClocks(t *testing.T) {
	var inputs, earlier [][]byte
	for _, html := range []string{"first", "changed", "first"} {
		d, base, err := contentDoc(inputs)
		if err != nil {
			t.Fatal(err)
		}
		updates, err := changeContent(d, inputs, base, object{"html": html, "meta": object{"title": "Page"}}, updateBytes-1024)
		if err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, updates...)
		if earlier == nil {
			earlier = inputs
		}
	}
	before, oldPage, err := contentDoc(earlier)
	if err != nil {
		t.Fatal(err)
	}
	now, page, err := contentDoc(inputs)
	if err != nil || !reflect.DeepEqual(oldPage, page) || maps.Equal(before.StateVector(), now.StateVector()) {
		t.Fatal("fixture needs equal projections and different clocks", err)
	}
	if _, err := rebuildContent(before, earlier); err != nil {
		t.Fatal("the earlier checkpoint must be valid on its own", err)
	}
	if _, err := rebuildContent(now, earlier); err != ErrRejected {
		t.Fatal("accepted an earlier clock", err)
	}
}

func TestRebuildReplacedContent(t *testing.T) {
	var inputs [][]byte
	for i := 0; i < 2; i++ {
		d, base, err := contentDoc(inputs)
		if err != nil {
			t.Fatal(err)
		}
		next := object{"html": "<p>test</p>" + strings.Repeat(string(rune('a'+i)), 450000), "meta": object{"title": "Page"}}
		updates, err := changeContent(d, inputs, base, next, updateBytes-1024)
		if err != nil {
			t.Fatal("change", i, err)
		}
		inputs = append(inputs, updates...)
		d, _, err = contentDoc(inputs)
		if err != nil {
			t.Fatal(err)
		}
		if len(updates) < 2 {
			t.Fatal("fixture needs chunked updates")
		}
		encoded, err := rebuildContent(d, inputs)
		if err != nil {
			t.Fatal(err)
		}
		replay, after, err := contentDoc([][]byte{encoded})
		if err != nil || !reflect.DeepEqual(after, next) || !maps.Equal(replay.StateVector(), d.StateVector()) {
			t.Fatal("rebuilt page or clocks changed", err)
		}
		again, err := rebuildContent(replay, [][]byte{encoded})
		if err != nil || !bytes.Equal(again, encoded) {
			t.Fatal("checkpoint was not stable", err)
		}
	}
}

// The initial writer releases both forms. Neither may rely on the other to
// reconstruct the page, and both must put later edits at the same clocks.
func TestBaselineAndInitialChunksReplayTheSameBlocks(t *testing.T) {
	source := []byte(strings.Repeat("old", 800))
	blocks := object{"00000000-0000-4000-8000-000000000001": object{
		"type": "paragraph", "parent": "root", "pos": "a1", "props": object{},
		"text": object{"s": strings.Repeat("🎈abc", 500), "marks": []any{}},
	}}
	want := object{"html": string(source), "meta": object{"title": "Page", "pageType": "blocks"}, "blocks": blocks}
	frame := marshaled(t, object{
		"version": 1, "title": "Page", "source": url64.EncodeToString(source), "source_digest": sum64(source),
		"action": object{"mode": "produce", "blocks": blocks, "chunk_bytes": 1024},
	})
	var out bytes.Buffer
	if err := contentCommand("baseline", bytes.NewReader(frame), &out, false); err != nil {
		t.Fatal(err)
	}
	reply, err := parseFrame(out.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	chunks, err := decodedList(reply["chunks"], 200, MaxStateBytes)
	if err != nil || len(chunks) < 2 {
		t.Fatal("expected several chunks", err)
	}
	update, err := decodedList([]any{reply["update"]}, 1, MaxStateBytes)
	if err != nil {
		t.Fatal(err)
	}
	fromChunks, a, err := contentDoc(chunks)
	if err != nil || !reflect.DeepEqual(a, want) {
		t.Fatal("chunk replay", err)
	}
	fromUpdate, b, err := contentDoc(update)
	if err != nil || !reflect.DeepEqual(b, want) || !maps.Equal(fromChunks.StateVector(), fromUpdate.StateVector()) {
		t.Fatal("baseline replay or clocks", err)
	}
}

// A converted page holds its old source beside its blocks. The largest one
// still makes one baseline, within the production deadline and memory limit,
// from updates that each keep the single-update cap.
func TestBaselineOfTheLargestBlockPage(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	owner, err := NewOwner(exe)
	if err != nil {
		t.Fatal(err)
	}
	blocks := object{}
	add := func(kind, parent string, props object) (string, object) {
		n := len(blocks) + 1
		key := fmt.Sprintf("00000000-0000-4000-8000-%012x", n)
		b := object{"type": kind, "parent": parent, "pos": fmt.Sprintf("a%04d1", n), "props": props}
		blocks[key] = b
		return key, b
	}
	num := func(n int) json.Number { return json.Number(fmt.Sprint(n)) }
	// Dense marks cost far more as updates than their text does.
	var marks []any
	for i := range 400 {
		marks = append(marks, object{"mark": "bold", "from": num(i * 2), "to": num(i*2 + 1)})
	}
	_, dense := add("paragraph", "root", object{})
	dense["text"] = object{"s": strings.Repeat("ab", 400), "marks": marks}
	// One row can hold as much text as a whole update, with the cells of
	// removed columns.
	var columns []any
	cells := object{}
	for i := range 64 {
		column := fmt.Sprintf("c%d", i)
		if i < 32 {
			columns = append(columns, object{"id": column, "name": column})
		}
		cells[column] = object{"s": strings.Repeat("c", 4096), "marks": []any{}}
	}
	table, _ := add("table", "root", object{"columns": columns})
	_, row := add("row", table, object{})
	row["cells"] = cells
	for size := 400 << 10; size < 4<<20-70<<10; size += 64 << 10 {
		_, b := add("paragraph", "root", object{})
		b["text"] = object{"s": strings.Repeat("🎈abc", 9000), "marks": []any{}}
	}
	view := object{"html": strings.Repeat("<p>old</p>", 209000), "meta": object{"title": "Page", "pageType": "blocks"}, "blocks": blocks}
	start := time.Now()
	baseline, err := owner.Baseline(view, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d blocks, %d byte baseline in %v of %v", len(blocks), len(baseline), time.Since(start), Deadline)
	decoded, err := owner.Decode(Batch{Namespace: "content", Baseline: baseline}, nil)
	if err != nil || !reflect.DeepEqual(decoded.Projection, map[string]any(view)) {
		t.Fatal("the baseline is not the page", err)
	}
}

// The marks of one text alone can be more than one update holds.
func TestAWriteBackSplitsTheMarksOfOneText(t *testing.T) {
	block := func(text string, marks []any) object {
		return object{"type": "paragraph", "parent": "root", "pos": "V", "props": object{}, "text": object{"s": text, "marks": marks}}
	}
	const pairs = 7000
	text := strings.Repeat("ab", pairs)
	var marks []any
	for n := range pairs {
		marks = append(marks, object{"from": json.Number(strconv.Itoa(2 * n)), "to": json.Number(strconv.Itoa(2*n + 1)), "mark": "bold"})
	}
	id := "00000000-0000-4000-8000-000000000001"
	view := func(b object) object {
		return object{"html": "", "meta": object{"title": "Page", "pageType": "blocks"}, "blocks": object{id: b}}
	}
	d, empty, err := contentDoc(nil)
	if err != nil {
		t.Fatal(err)
	}
	before, next := view(block(text, []any{})), view(block(text, marks))
	inputs, err := changeContent(d, nil, empty, before, updateBytes-1024)
	if err != nil {
		t.Fatal(err)
	}
	updates, err := changeInSteps(d, inputs, before, next, updateBytes-1024) // it replays them
	if err != nil || len(updates) < 2 {
		t.Fatal(len(updates), err)
	}
	// Every update makes a reader walk the formatted text again. Even with
	// room for IDs and splits, 7,000 flag marks fit in five updates.
	if len(updates) > 5 {
		t.Fatalf("split 7,000 bold marks into %d updates", len(updates))
	}
	if d, _, err = contentDoc(inputs); err != nil {
		t.Fatal(err)
	}
	// An edit is one update while that may hold it, and several only above.
	if updates, err = changeContent(d, inputs, before, next, updateBytes-1024); err != nil || len(updates) < 2 {
		t.Fatal(len(updates), err)
	}
}

// A browser takes each update of a large change by itself and stops at a page
// that is not valid (#9118).
func TestThePageIsValidAfterEachUpdateOfALargeChange(t *testing.T) {
	random := rand.New(rand.NewPCG(9, 118))
	id := func(n int) string { return fmt.Sprintf("%08x-0000-4000-8000-000000000000", n*2654435761&0xffffffff) }
	some := func(n int, marks bool) object {
		text := object{"s": strings.Repeat("ab", n), "marks": []any{}}
		if marks {
			list := []any{}
			for at := 0; at < n; at += 3 {
				list = append(list, object{"from": json.Number(strconv.Itoa(2 * at)), "to": json.Number(strconv.Itoa(2*at + 1)), "mark": "bold"})
			}
			text["marks"] = list
		}
		return text
	}
	page := func(most int) object {
		blocks := object{}
		var topics, cards, tables []string
		for n := range 24 {
			if random.IntN(4) == 0 {
				continue
			}
			b := object{"type": "paragraph", "parent": "root", "pos": "V", "props": object{}}
			kind := random.IntN(6)
			if len(cards) > 0 && random.IntN(2) == 0 && kind > 0 {
				b["parent"] = cards[random.IntN(len(cards))]
			}
			if len(topics) > 0 && kind == 0 {
				b["parent"] = topics[random.IntN(len(topics))]
			}
			switch {
			case n < 3 && kind < 3: // on the page itself, whatever is in it
				b["type"], b["text"] = "topic", some(random.IntN(most), true)
				b["parent"] = "root"
				topics = append(topics, id(n))
			case n < 8 && kind == 0:
				b["type"] = "card"
				cards = append(cards, id(n))
			case n >= 8 && n < 12 && kind < 3: // a card never becomes a table
				b["type"], b["props"] = "table", object{"columns": []any{object{"id": "a", "name": "A"}, object{"id": "b", "name": "B"}}}
				tables = append(tables, id(n))
			case n >= 16 && len(tables) > 0:
				b["type"], b["parent"] = "row", tables[random.IntN(len(tables))]
				b["cells"] = object{"a": some(random.IntN(most), random.IntN(2) == 0), "b": some(random.IntN(most), false)}
			case kind == 5:
				b["type"], b["text"] = "code", some(random.IntN(most), false)
			default:
				b["text"] = some(random.IntN(most), random.IntN(2) == 0)
			}
			blocks[id(n)] = b
		}
		// What was a row cannot be anything else.
		for n := 16; n < 24; n++ {
			if b := asObject(blocks[id(n)]); b != nil && b["type"] != "row" {
				delete(blocks, id(n))
			}
		}
		return object{"html": "", "meta": object{"title": "Page", "pageType": "blocks"}, "blocks": blocks}
	}
	several := 0
	for run := range 60 {
		before, next := page(200), page(900)
		if colabschema.ValidateContent(before) != nil || colabschema.ValidateContent(next) != nil {
			t.Fatal("the test makes a page that is not valid", run)
		}
		d, empty, err := contentDoc(nil)
		if err != nil {
			t.Fatal(err)
		}
		inputs, err := changeContent(d, nil, empty, before, updateBytes-1024)
		if err != nil {
			t.Fatal(run, err)
		}
		updates, err := changeInSteps(d, inputs, before, next, 2048)
		if err != nil {
			t.Fatal(run, err)
		}
		if len(updates) > 2 {
			several++
		}
		for n, update := range updates {
			inputs = append(inputs, update)
			if _, view, err := contentDoc(inputs); err != nil || colabschema.ValidateContent(view) != nil {
				t.Fatalf("run %d: the page is not valid after update %d of %d: %v", run, n+1, len(updates), err)
			}
		}
	}
	if several < 40 {
		t.Fatal("too few changes in several updates", several)
	}
}

// Whatever was typed or marked, the text shows it, and what did not change is
// not written again.
func TestOnlyTheMarksThatChangeAreWritten(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	const alphabet = "ab🎈é"
	some := func(n int) (s string) {
		for range n {
			s += string([]rune(alphabet)[random.IntN(4)])
		}
		return s
	}
	names := []string{"bold", "italic", "link"}
	value := func(runs []colabschema.TextRun) object {
		v, ok := colabschema.RichTextValue(runs)
		if !ok {
			t.Fatal("bad runs", runs)
		}
		return v
	}
	d := crdt.New()
	text := d.GetText("text")
	var old object
	var runs []colabschema.TextRun
	for step := range 400 {
		// Replace a few runs by others, with other marks.
		from := random.IntN(len(runs) + 1)
		to := min(len(runs), from+random.IntN(3))
		var fresh []colabschema.TextRun
		for range random.IntN(4) {
			run := colabschema.TextRun{Text: some(1 + random.IntN(4)), Marks: map[string]*string{}}
			for _, name := range names {
				if random.IntN(2) == 0 {
					continue
				}
				run.Marks[name] = nil
				if name == "link" {
					to := fmt.Sprintf("https://example.com/%d", random.IntN(2))
					run.Marks[name] = &to
				}
			}
			fresh = append(fresh, run)
		}
		runs = slices.Replace(slices.Clone(runs), from, to, fresh...)
		next := value(runs)
		for _, op := range patchText(text, old, next) {
			if _, err := changeUpdate(d, op.apply); err != nil {
				t.Fatal(step, err)
			}
		}
		if got, ok := readText(text, true); !ok || !reflect.DeepEqual(got, next) {
			t.Fatal(step, "the text shows", got, "and not", next)
		}
		old = next
	}

	const pairs = 10_000
	var many []colabschema.TextRun
	for range pairs {
		many = append(many, colabschema.TextRun{Text: "a", Marks: map[string]*string{"bold": nil}}, colabschema.TextRun{Text: "b"})
	}
	d = crdt.New()
	text = d.GetText("text")
	before, next := value(many), value(append([]colabschema.TextRun{{Text: "x"}}, many...))
	for _, op := range patchText(text, nil, before) {
		if _, err := changeUpdate(d, op.apply); err != nil {
			t.Fatal(err)
		}
	}
	size := 0
	for _, op := range patchText(text, before, next) {
		raw, err := changeUpdate(d, op.apply)
		if err != nil {
			t.Fatal(err)
		}
		size += len(raw)
	}
	if got, ok := readText(text, true); !ok || !reflect.DeepEqual(got, next) || size > 200 {
		t.Fatal("one letter wrote", size, "bytes")
	}
}

func marshaled(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// A prepare frame names every byte it carries and the base it edits.
func TestPrepareFrameAdmitsOnlyItsOwnBytesAndBase(t *testing.T) {
	view := object{"html": "first", "meta": object{"title": "Page"}}
	d, before, err := contentDoc(nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := changeContent(d, nil, before, view, updateBytes-1024)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := viewDigest(view)
	if err != nil {
		t.Fatal(err)
	}
	header := func(change object) object {
		req := object{"version": 1, "source": "second", "base_digest": digest, "publisher_agent": nil}
		maps.Copy(req, change)
		return req
	}
	frame := func(batch Batch, change object) []byte {
		t.Helper()
		raw, err := prepareFrame(batch, header(change))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	batch := Batch{Namespace: "content", Updates: first}
	good := frame(batch, nil)
	reply, err := prepareCommand(good)
	if err != nil {
		t.Fatal(err)
	}
	want, err := viewDigest(object{"html": "second", "meta": object{"title": "Page"}})
	if err != nil || reply["projection_digest"] != want {
		t.Fatal("wrong result", reply, err)
	}
	other, err := viewDigest(object{"html": "other", "meta": object{"title": "Page"}})
	if err != nil {
		t.Fatal(err)
	}
	// The header is rewritten by hand, so its sizes can lie.
	lying := func(sizes ...any) []byte {
		raw := marshaled(t, header(object{"sizes": sizes}))
		out := append(binary.BigEndian.AppendUint32(nil, uint32(len(raw))), raw...)
		return append(out, first[0]...)
	}
	n := len(first[0])
	for name, raw := range map[string][]byte{
		"another base":        frame(batch, object{"base_digest": other}),
		"no base":             frame(batch, object{"base_digest": nil}),
		"unknown member":      frame(batch, object{"expected_base": view}),
		"damaged update":      frame(Batch{Namespace: "content", Updates: [][]byte{first[0][:n-1]}}, nil),
		"empty frame":         nil,
		"short length":        good[:3],
		"header past the end": append([]byte{0xff, 0xff, 0xff, 0xff}, good[4:]...),
		"trailing byte":       append(bytes.Clone(good), 0),
		"missing byte":        good[:len(good)-1],
		"unclaimed byte":      lying(0, n-1),
		"size past the end":   lying(0, n+1),
		"negative size":       lying(-1, n+1),
		"fraction size":       lying(0, float64(n)+0.5),
		"no sizes":            lying(),
	} {
		if reply, err := prepareCommand(raw); err == nil {
			t.Errorf("%s was admitted: %v", name, reply)
		}
	}
}
