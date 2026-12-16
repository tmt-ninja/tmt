package page

import (
	"encoding/json"
	"os"
	"testing"
)

func TestBlocksHTMLMatchesTheSharedVectors(t *testing.T) {
	raw, err := os.ReadFile("../../../../../extensions/tmt-colab/contracts/vectors/blocks-html-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Cases []struct {
			Name   string
			Blocks json.RawMessage
			HTML   string
		}
	}
	if err := json.Unmarshal(raw, &vectors); err != nil || len(vectors.Cases) == 0 {
		t.Fatal("vectors", err)
	}
	for _, c := range vectors.Cases {
		got, err := RenderBlocksHTML(c.Blocks)
		if err != nil || string(got) != c.HTML {
			t.Errorf("%s: %v\n got: %q\nwant: %q", c.Name, err, got, c.HTML)
		}
	}
}
