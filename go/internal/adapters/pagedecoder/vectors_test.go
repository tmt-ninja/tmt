package pagedecoder

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// vectorFile is a committed file, where a missing member is a failure.
type vectorFile map[string]json.RawMessage

func readVectorFile(t *testing.T, name string) vectorFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("../../../../extensions/tmt-page/contracts/vectors", name))
	if err != nil {
		t.Fatal(err)
	}
	var v vectorFile
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func (v vectorFile) read(t *testing.T, field string, into any) {
	t.Helper()
	if v[field] == nil {
		t.Fatalf("no %s in the file", field)
	}
	if err := json.Unmarshal(v[field], into); err != nil {
		t.Fatal(field, err)
	}
}

func (v vectorFile) text(t *testing.T, field string) string {
	t.Helper()
	var text string
	if v.read(t, field, &text); text == "" {
		t.Fatalf("empty %s in the file", field)
	}
	return text
}

func (v vectorFile) update(t *testing.T, field string) []byte {
	t.Helper()
	return vectorUpdate(t, v.text(t, field))
}

func (v vectorFile) updates(t *testing.T, field string) [][]byte {
	t.Helper()
	var encoded []string
	if v.read(t, field, &encoded); len(encoded) == 0 {
		t.Fatalf("empty %s in the file", field)
	}
	updates := make([][]byte, len(encoded))
	for i, text := range encoded {
		updates[i] = vectorUpdate(t, text)
	}
	return updates
}

func (v vectorFile) projection(t *testing.T, field string) object {
	t.Helper()
	value, err := decodeProjectionJSON(v[field])
	if err != nil || len(asObject(value)) == 0 {
		t.Fatalf("no %s in the file: %v", field, err)
	}
	return asObject(value)
}

func vectorUpdate(t *testing.T, text string) []byte {
	t.Helper()
	raw, err := base64.RawURLEncoding.Strict().DecodeString(text)
	if err != nil || len(raw) == 0 {
		t.Fatalf("bad update in fixture: %v", err)
	}
	return raw
}

// assertRefused wants the child's own answer about the input. The owner reports
// any failed child as a refusal, so the same frame's child must say so itself.
func assertRefused(t *testing.T, owner *Owner, batch Batch) {
	t.Helper()
	if decoded, err := owner.Decode(batch, nil); !errors.Is(err, ErrRejected) {
		t.Fatalf("decoded %v, %v; want a refusal", decoded.Projection, err)
	}
	output, failure := runChild(owner.program, wireBatch(batch, false, false), time.Minute)
	if failure != nil {
		t.Fatal(failure)
	}
	if output.Status.Success() || len(output.Stdout) != 0 || !strings.Contains(string(output.Stderr), "decoder rejected") {
		t.Fatalf("child ended with %v, %d bytes, %q", output.Status, len(output.Stdout), output.Stderr)
	}
}

// The browser's fold reads the same updates (own-fold.test.ts).
func TestOwnUpdatesMatchCommittedVector(t *testing.T) {
	v := readVectorFile(t, "own-v1.json")
	owner := contentOwner(t, newChildFixture(t, ""))
	own := func(updates ...[]byte) Batch { return Batch{Namespace: "own", Updates: updates} }
	checkpoint, tail, state := v.update(t, "checkpoint"), v.update(t, "tail"), v.update(t, "stateEncoding")
	prefix, final := v.projection(t, "expectedPrefix"), v.projection(t, "expected")
	for _, c := range []struct {
		name  string
		batch Batch
		want  object
	}{
		{"checkpoint", own(checkpoint), prefix},
		{"checkpoint and tail", own(checkpoint, tail), final},
		{"updates", own(v.updates(t, "updates")...), prefix},
		{"stateEncoding", own(state), prefix},
		{"stateEncoding and tail", own(state, tail), final},
		{"tail before checkpoint", own(tail, checkpoint), final},
	} {
		t.Run(c.name, func(t *testing.T) {
			decoded, err := owner.Decode(c.batch, nil)
			if err != nil || !reflect.DeepEqual(decoded.Projection, any(c.want)) {
				t.Fatalf("projection %v, %v; want %v", decoded.Projection, err, c.want)
			}
		})
	}
	t.Run("tail alone", func(t *testing.T) { assertRefused(t, owner, own(tail)) })
	t.Run("bodyBoundary", func(t *testing.T) {
		if _, err := owner.Decode(own(v.update(t, "bodyBoundary")), nil); err != nil {
			t.Fatal(err)
		}
	})
	// The page's limit of 1,000 threads counts all writers. A batch is one.
	t.Run("threadBatch", func(t *testing.T) {
		decoded, err := owner.Decode(own(v.update(t, "threadBatch")), nil)
		if n := len(asObject(asObject(decoded.Projection)["threads"])); err != nil || n != 500 {
			t.Fatalf("%d threads, %v; want 500", n, err)
		}
	})
	var negative []struct{ Name, Update string }
	if v.read(t, "negative", &negative); len(negative) == 0 {
		t.Fatal("no negative updates")
	}
	for _, c := range negative {
		if c.Name == "" {
			t.Fatal("a negative case has no name")
		}
		t.Run("negative "+c.Name, func(t *testing.T) { assertRefused(t, owner, own(vectorUpdate(t, c.Update))) })
	}
}

// The browser's fold reads the same updates (e2e/fold.spec.ts).
func TestContentCheckpointMatchesCommittedVector(t *testing.T) {
	v := readVectorFile(t, "checkpoint-v1.json")
	owner := contentOwner(t, newChildFixture(t, ""))
	content := func(updates ...[]byte) Batch { return Batch{Namespace: "content", Updates: updates} }
	checkpoint, tail, title := v.update(t, "checkpoint"), v.update(t, "tail"), v.text(t, "title")
	before, after := v.text(t, "sourceAtPrefix"), v.text(t, "sourceAfterTail")
	original := append(v.updates(t, "contentUpdates"), tail)
	reads := func(t *testing.T, batch Batch, source string) {
		t.Helper()
		decoded, err := owner.Decode(batch, nil)
		page := asObject(decoded.Projection)
		if err != nil || page["html"] != source || asObject(page["meta"])["title"] != title {
			t.Fatalf("page %v, %v; want %q titled %q", page, err, source, title)
		}
	}
	for _, c := range []struct {
		name   string
		batch  Batch
		source string
	}{
		{"checkpoint", content(checkpoint), before},
		{"checkpoint and tail", content(checkpoint, tail), after},
		{"contentUpdates and tail", content(original...), after},
		{"tail before checkpoint", content(tail, checkpoint), after},
	} {
		t.Run(c.name, func(t *testing.T) { reads(t, c.batch, c.source) })
	}
	t.Run("merge of contentUpdates and tail", func(t *testing.T) {
		merged, err := owner.Merge("content", original, nil)
		if err != nil {
			t.Fatal(err)
		}
		reads(t, content(merged), after)
	})
	t.Run("tail alone", func(t *testing.T) { assertRefused(t, owner, content(tail)) })
	var negative []struct{ Name, Bytes string }
	if v.read(t, "negativeBodies", &negative); len(negative) == 0 {
		t.Fatal("no negative bodies")
	}
	for _, c := range negative {
		if c.Name == "" {
			t.Fatal("a negative case has no name")
		}
		t.Run("negative "+c.Name, func(t *testing.T) { assertRefused(t, owner, content(vectorUpdate(t, c.Bytes))) })
	}
}
