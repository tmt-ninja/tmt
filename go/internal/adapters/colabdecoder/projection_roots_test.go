package colabdecoder

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
)

func TestProjectionRootsMatchNativeVerdicts(t *testing.T) {
	raw, err := os.ReadFile("testdata/projection-roots-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Cases []struct {
			Name      string
			Namespace string
			Inventory rootInventory
			Meta      map[string]any
			Rejected  bool
		}
		Archive struct {
			File, SHA256, MergeOnly string
		}
	}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors.Cases) == 0 {
		t.Fatal("missing native projection root verdicts")
	}
	for _, row := range vectors.Cases {
		t.Run(row.Name, func(t *testing.T) {
			got := admitProjectionRoots(row.Namespace, row.Inventory, row.Meta)
			if row.Rejected && !errors.Is(got, ErrRejected) || !row.Rejected && got != nil {
				t.Fatalf("admission = %v; want rejected=%t", got, row.Rejected)
			}
		})
	}
	// This pins the inputs and native merge verdict. The decoder interop
	// row must separately apply these bytes and read the real root inventory.
	t.Run("archived oracle provenance", func(t *testing.T) {
		update, err := os.ReadFile(vectors.Archive.File)
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(update)); got != vectors.Archive.SHA256 {
			t.Fatalf("archived input hash = %s; want %s", got, vectors.Archive.SHA256)
		}
		if got := base64.RawURLEncoding.EncodeToString(update); got != vectors.Archive.MergeOnly {
			t.Fatalf("archived input bytes differ from the native merge-only oracle: %s", got)
		}
	})
}
