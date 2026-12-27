package colabdecoder

import (
	"bytes"

	"encoding/base64"
	"encoding/json"
	"github.com/reearth/ygo/crdt"
	"os"
	"strings"
	"testing"
)

// TestNativeDecoderRows runs each frame the native child answered through
// the Go child's decode command: the same verdict, byte-identical merged
// bytes and the same projection. testdata/native-rows-v1.json records the
// native outcomes; see its source line.
type nativeRow struct {
	Name, Frame, Merged string
	OK                  bool
	Projection          json.RawMessage
}

func readNativeRows(t *testing.T) []nativeRow {
	t.Helper()
	raw, err := os.ReadFile("testdata/native-rows-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct{ Rows []nativeRow }
	if err := json.Unmarshal(raw, &corpus); err != nil {
		t.Fatal(err)
	}
	if len(corpus.Rows) == 0 {
		t.Fatal("missing native rows")
	}
	return corpus.Rows
}

func nativeRows(t *testing.T) map[string]nativeRow {
	rows := make(map[string]nativeRow)
	for _, row := range readNativeRows(t) {
		rows[row.Name] = row
	}
	return rows
}

func stringsReader(text string) *strings.Reader { return strings.NewReader(text) }

func base64URL(raw []byte) string { return base64.RawURLEncoding.EncodeToString(raw) }

func TestNativeDecoderRows(t *testing.T) {
	for _, row := range readNativeRows(t) {
		t.Run(row.Name, func(t *testing.T) {
			request, err := readRequest(strings.NewReader(row.Frame))
			if err != nil {
				t.Fatalf("frame refused: %v", err)
			}
			reply, err := execute(request, false)
			if !row.OK {
				if err == nil {
					t.Fatalf("native refused this frame; Go replied %s", reply)
				}
				return
			}
			if err != nil {
				t.Fatalf("native admitted this frame; Go refused: %v", err)
			}
			got, err := decodeProjectionJSON(reply)
			if err != nil {
				t.Fatal(err)
			}
			fields := got.(map[string]any)
			native, _ := base64.RawURLEncoding.DecodeString(row.Merged)
			mine, _ := base64.RawURLEncoding.DecodeString(fields["merged"].(string))
			if request.Records != nil {
				// A native edit is written by a random client: its effect is
				// compared, on the document it was prepared against.
				if a, b := editedProjection(t, request, mine), editedProjection(t, request, native); !bytes.Equal(a, b) {
					t.Errorf("edits differ:\n go     %s\n native %s", a, b)
				}
			} else if !bytes.Equal(mine, native) && !sameUpdate(t, mine, native) {
				t.Errorf("merged bytes differ:\n go     %x\n native %x", mine, native)
			}
			want, err := decodeProjectionJSON(row.Projection)
			if err != nil {
				t.Fatal(err)
			}
			if a, b := appendJSON(nil, fields["projection"]), appendJSON(nil, want); !bytes.Equal(a, b) {
				t.Errorf("projection differs:\n go     %s\n native %s", a, b)
			}
		})
	}
}

// sameUpdate accepts only what the native encoder leaves to hash order: the
// keys of an Any map and the clients of a delete set. Both sides are written
// in the canonical order and must then be byte-identical.
func sameUpdate(t *testing.T, mine, native []byte) bool {
	t.Helper()
	ordered, err := crdt.MergeUpdatesV1(native)
	if err != nil {
		t.Fatalf("native update does not decode: %v", err)
	}
	canonical, err := canonicalUpdate(ordered)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(mine, canonical) {
		return false
	}
	t.Logf("native bytes differ only in hash order")
	return true
}

// editedProjection applies a prepared own edit to the document it was
// prepared against and projects the result.
func editedProjection(t *testing.T, request Request, edit []byte) []byte {
	t.Helper()
	doc := crdt.New(crdt.WithGC(false))
	declare(doc, "own")
	for _, update := range append(append([][]byte{request.Baseline}, request.Updates...), edit) {
		if len(update) != 0 {
			if err := crdt.ApplyUpdateV1(doc, update, nil); err != nil {
				t.Fatalf("edit does not apply: %v", err)
			}
		}
	}
	projection, err := project(doc, "own")
	if err != nil {
		t.Fatalf("edited document is refused: %v", err)
	}
	return appendJSON(nil, projection)
}
