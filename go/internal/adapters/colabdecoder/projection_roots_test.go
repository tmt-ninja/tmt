package colabdecoder

import (
	"encoding/json"
	"errors"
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
}
