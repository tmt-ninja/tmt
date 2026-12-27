package serve

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSyncNegotiatesBatchMintsOnlyWhenOffered(t *testing.T) {
	f := start(t)
	f.register(t, 2)
	f.create(t)
	if got := f.dial(t, 2).Subprotocol(); got != protocol {
		t.Fatal("plain socket negotiated", got)
	}
	if got := f.dial(t, 2, mintBatchProtocol).Subprotocol(); got != mintBatchProtocol {
		t.Fatal("batch socket negotiated", got)
	}
}

func TestMintSelectorsTakesOneToSixteenSelectors(t *testing.T) {
	selector := `{"kind":"document-current"}`
	batch := func(n int) []byte {
		return []byte(`{"method":"httpreadbatch","selectors":[` + strings.TrimSuffix(strings.Repeat(selector+",", n), ",") + `]}`)
	}
	if got, isBatch, err := mintSelectors(batch(2)); !isBatch || err != nil || len(got) != 2 || !json.Valid(got[1]) {
		t.Fatal("two selectors", got, isBatch, err)
	}
	for _, raw := range [][]byte{batch(0), batch(17), []byte(`{"method":"httpreadbatch","selectors":[` + selector + `],"extra":1}`)} {
		if _, isBatch, err := mintSelectors(raw); !isBatch || err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	if _, isBatch, _ := mintSelectors([]byte(`{"method":"httpread","selector":` + selector + `}`)); isBatch {
		t.Fatal("a single read is not a batch")
	}
}
