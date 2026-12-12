package colabdecoder

import (
	"encoding/json"
	"os"
	"testing"
)

func TestPageIconMatchesNativeAndBrowserVectors(t *testing.T) {
	raw, err := os.ReadFile("../../../../extensions/tmt-colab/contracts/vectors/page-icon-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Cases []struct {
			Name  string
			Icon  any
			Valid bool
		}
	}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors.Cases) == 0 {
		t.Fatal("missing native page icon vectors")
	}
	for _, row := range vectors.Cases {
		t.Run(row.Name, func(t *testing.T) {
			if got := validPageIcon(row.Icon); got != row.Valid {
				t.Fatalf("icon admission = %t; want %t", got, row.Valid)
			}
		})
	}
}
