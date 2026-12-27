package serve

import (
	"crypto/ed25519"
	"encoding/json"
	"regexp"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func TestSummaryDetailsAnswerBlockAndHTMLPages(t *testing.T) {
	f := start(t)
	f.register(t, 2)
	f.create(t)
	read := func(path string, want int) map[string]any {
		t.Helper()
		var out map[string]any
		must(t, json.Unmarshal(f.request(t, "GET", path, nil, device(t, 2), want), &out))
		return out
	}
	// An HTML page with nothing waiting answers ready with no passages.
	if got := read("/api/pages/"+id(1)+"/summary-details", 200); got["state"] != "ready" || len(got["needs"].([]any)) != 0 || got["summary"].(map[string]any)["needsYou"] != float64(0) {
		t.Fatal(got)
	}
	seed := [32]byte{2}
	sign := ed25519.NewKeyFromSeed(seed[:])
	raw := wire(t, object{"pageId": newPageID(f.Space(), id(80)), "title": "Blocks"})
	now := uint64(time.Now().UnixMilli())
	r := colabmodel.ManagementRequest{Space: f.Space(), Page: colabmodel.SpaceScopePage, OperationID: id(80), Operation: "page.new", Payload: raw, SenderDevice: id(2), IssuedAt: now, ExpiresAt: now + 60_000}
	input, err := r.Encode()
	must(t, err)
	f.request(t, "POST", BrowserManagementPath, wire(t, object{"request": encode(input), "payload": encode(raw), "signature": encode(ed25519.Sign(sign, input))}), device(t, 2), 200)
	blocks := newPageID(f.Space(), id(80))
	for _, path := range []string{"/summary-details", "/summary-details/answer-bindings"} {
		got := read("/api/pages/"+blocks+path, 200)
		summary, _ := got["summary"].(map[string]any)
		if got["state"] != "ready" || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(got["fingerprint"].(string)) || summary["needsYou"] != float64(0) || summary["waiting"] != false || got["answerBindings"] != nil {
			t.Fatal(path, got)
		}
	}
	read("/api/pages/"+id(9)+"/summary-details", 403)
}
