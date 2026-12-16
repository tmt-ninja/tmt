package colabdecoder

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/reearth/ygo/crdt"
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
	owner, err := NewOwner(newChildFixture(t, "").program)
	if err != nil {
		t.Fatal(err)
	}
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
	if len(v.Cases) != 54 {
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
				reply, err := owner.contentCall("baseline", req, nil)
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
