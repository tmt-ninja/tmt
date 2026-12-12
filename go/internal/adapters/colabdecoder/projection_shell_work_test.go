package colabdecoder

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestStructuredMetadataMatchesNativeAndBrowserVectors(t *testing.T) {
	for _, schema := range []struct {
		file     string
		validate func(any) bool
	}{
		{"shell-v1.json", validShellMetadata},
		{"work-v2.json", validWorkMetadata},
	} {
		t.Run(schema.file, func(t *testing.T) {
			path := filepath.Join("../../../../extensions/tmt-colab/contracts/vectors", schema.file)
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var vectors struct {
				Cases []struct {
					Name     string
					Action   string
					Document any
					Valid    bool
				}
			}
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			if err := decoder.Decode(&vectors); err != nil {
				t.Fatal(err)
			}
			documents := 0
			for _, row := range vectors.Cases {
				if row.Action != "" {
					continue
				}
				documents++
				t.Run(row.Name, func(t *testing.T) {
					if got := schema.validate(row.Document); got != row.Valid {
						t.Fatalf("metadata admission = %t; want %t", got, row.Valid)
					}
				})
			}
			if documents == 0 {
				t.Fatal("missing native document admission vectors")
			}
		})
	}
}
