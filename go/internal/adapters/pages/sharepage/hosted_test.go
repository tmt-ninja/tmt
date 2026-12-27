package sharepage

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestHostedBytes(t *testing.T) {
	meta := map[string]any{"title": "A & B", "pageType": "blocks"}
	raw, _ := json.Marshal(meta)
	meta["attachments"] = []any{"unused"}
	blocks := map[string]any{}
	for _, id := range []string{"a", "b", "c"} {
		b, _ := json.Marshal(blocks)
		got, err := HostedBytes(meta, blocks, 2)
		if err != nil || got != len(raw)+len(b)+4096 || meta["attachments"] == nil {
			t.Fatal(got, err)
		}
		blocks[id] = map[string]any{"text": strings.Repeat("<", 7)}
	}
}
