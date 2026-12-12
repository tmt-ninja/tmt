package colabdecoder

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/reearth/ygo/crdt"
)

func TestArchivedV1ProjectionRootsMatchNative(t *testing.T) {
	raw, err := os.ReadFile("testdata/archived-root-verdicts-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Cases []struct {
			File, SHA256, Projection, MergeOnly string
		}
	}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors.Cases) != 7 {
		t.Fatalf("archive has %d rows; want all seven binary fixtures", len(vectors.Cases))
	}
	for _, row := range vectors.Cases {
		t.Run(row.File, func(t *testing.T) {
			path := filepath.Join("../../../../extensions/tmt-colab/rust/tmt-colab/tests/fixtures/hostile", row.File)
			update, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := fmt.Sprintf("%x", sha256.Sum256(update)); got != row.SHA256 {
				t.Fatalf("input hash = %s; want %s", got, row.SHA256)
			}
			request := Request{Namespace: "content", Updates: [][]byte{update}}
			projected, err := applyProjectionUpdates(request)
			if row.Projection != "rejected" || !errors.Is(err, ErrRejected) || projected != nil {
				t.Fatalf("projection admitted=%t, error=%v; native verdict %s", projected != nil, err, row.Projection)
			}

			// Raw merge decodes the update without the projection root fence.
			decoded := crdt.New(crdt.WithGC(false))
			err = crdt.ApplyUpdateV1(decoded, update, nil)
			if row.MergeOnly == "" {
				if err == nil {
					t.Fatal("Go decoded an archive that native refused in merge-only mode")
				}
				return
			}
			if err != nil {
				t.Fatalf("raw merge input rejected: %v", err)
			}
			merged, err := crdt.MergeUpdatesV1(update)
			if err != nil {
				t.Fatal(err)
			}
			if got := base64.RawURLEncoding.EncodeToString(merged); got != row.MergeOnly {
				t.Fatalf("merge-only bytes = %s; want %s", got, row.MergeOnly)
			}
			var names []string
			err = scanV1Roots(crdt.EncodeStateAsUpdateV1(decoded, nil), func(name string) bool {
				names = append(names, name)
				return true
			})
			if err != nil || !reflect.DeepEqual(names, []string{"annotations"}) {
				t.Fatalf("integrated archived root names = %v, %v; want annotations", names, err)
			}
		})
	}
}

func TestScanV1RootsReadsOnlyExplicitRootParents(t *testing.T) {
	doc := crdt.New(crdt.WithGC(false))
	html := doc.GetText("html")
	meta := doc.GetMap("meta")
	doc.Transact(func(tx *crdt.Transaction) {
		html.Insert(tx, 0, "annotations", nil)
		meta.Set(tx, "title", "annotations")
	})
	doc.Transact(func(tx *crdt.Transaction) {
		// Overwriting the key refers to the previous item rather than
		// encoding a second explicit parent or key string.
		meta.Set(tx, "title", "changed")
	})
	update := crdt.EncodeStateAsUpdateV1(doc, nil)
	var names []string
	err := scanV1Roots(update, func(name string) bool {
		names = append(names, name)
		return true
	})
	if err != nil || !reflect.DeepEqual(names, []string{"html", "meta"}) {
		t.Fatalf("integrated roots = %v, %v; want html and meta", names, err)
	}
	if _, err := applyProjectionUpdates(Request{Namespace: "content", Updates: [][]byte{update}}); err != nil {
		t.Fatalf("known roots rejected: %v", err)
	}
}

func TestScanV1RootsRefusesUnknownContentReference(t *testing.T) {
	// One client, one struct, root parent "html", unknown item reference 31.
	state := []byte{1, 1, 1, 0, 31, 1, 4, 'h', 't', 'm', 'l', 0}
	if err := scanV1Roots(state, func(string) bool { return true }); !errors.Is(err, ErrRejected) {
		t.Fatalf("unknown content reference = %v; want rejection", err)
	}
}
