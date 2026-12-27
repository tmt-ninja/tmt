package colabschema

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

const vectors = "../../../extensions/tmt-colab/contracts/vectors/"

// readVector decodes a shared vector keeping each number's literal, as the
// native arbitrary-precision JSON does.
func readVector(t *testing.T, name string, into any) {
	t.Helper()
	raw, err := os.ReadFile(vectors + name)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(into); err != nil {
		t.Fatal(err)
	}
}

func TestBlocksMatchTheSharedVectors(t *testing.T) {
	var corpus struct {
		Valid, Invalid []struct {
			Name   string
			Blocks any
		}
	}
	readVector(t, "blocks-v1.json", &corpus)
	if len(corpus.Valid) == 0 || len(corpus.Invalid) == 0 {
		t.Fatal("missing blocks vectors")
	}
	for _, row := range corpus.Valid {
		if err := ValidateBlocks(row.Blocks); err != nil {
			t.Errorf("valid %q refused", row.Name)
		}
	}
	for _, row := range corpus.Invalid {
		if err := ValidateBlocks(row.Blocks); err == nil {
			t.Errorf("invalid %q admitted", row.Name)
		}
	}
}

func TestQuestionMetadataMatchesTheSharedVectors(t *testing.T) {
	var corpus struct {
		Cases []struct {
			Name, Kind string
			Value      any
			Valid      bool
		}
	}
	readVector(t, "question-metadata-v1.json", &corpus)
	if len(corpus.Cases) == 0 {
		t.Fatal("missing question metadata vectors")
	}
	for _, row := range corpus.Cases {
		var got bool
		switch row.Kind {
		case "creator":
			got = validCreator(row.Value)
		case "questions":
			got = validQuestions(row.Value)
		default:
			t.Fatalf("unknown kind %q", row.Kind)
		}
		if got != row.Valid {
			t.Errorf("%s %q: valid = %t; want %t", row.Kind, row.Name, got, row.Valid)
		}
	}
}
