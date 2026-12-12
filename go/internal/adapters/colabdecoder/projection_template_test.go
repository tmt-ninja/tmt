package colabdecoder

import (
	"encoding/json"
	"os"
	"testing"
)

func TestTemplateMarksMatchNativeAndBrowserVectors(t *testing.T) {
	data, err := os.ReadFile("../../../../extensions/tmt-colab/contracts/vectors/template-marks-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Cases []struct {
			Name  string
			Kind  string
			Value any
			Valid bool
		}
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors.Cases) == 0 {
		t.Fatal("missing native and browser template metadata vectors")
	}
	for _, row := range vectors.Cases {
		t.Run(row.Name, func(t *testing.T) {
			if got := validTemplateMetadata(row.Kind, row.Value); got != row.Valid {
				t.Fatalf("template admission = %t; want %t", got, row.Valid)
			}
		})
	}
}
