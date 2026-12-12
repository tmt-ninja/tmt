package colabdecoder

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"testing"
)

func TestContentPageKindMatchesNativeVerdicts(t *testing.T) {
	raw, err := os.ReadFile("testdata/projection-page-kind-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Name     string
		HTML     string
		Meta     map[string]any
		Rejected bool
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		t.Fatal("missing native projection page-kind verdicts")
	}
	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			got := validateContentPageKind(row.HTML, row.Meta)
			if row.Rejected && !errors.Is(got, ErrRejected) || !row.Rejected && got != nil {
				t.Fatalf("page metadata admission = %v; want rejected=%t", got, row.Rejected)
			}
		})
	}
}
