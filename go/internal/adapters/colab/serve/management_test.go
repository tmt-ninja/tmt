package serve

import (
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func TestBrowserManagementRequiresTheDeviceSignatureAndAnswersTheHead(t *testing.T) {
	f := start(t)
	f.register(t, 2)
	f.create(t)
	seed := [32]byte{2}
	sign := ed25519.NewKeyFromSeed(seed[:])
	envelope := func(op string, payload object, key ed25519.PrivateKey, issued uint64, operation ...string) []byte {
		t.Helper()
		c, err := f.Catalog(t.Context())
		must(t, err)
		raw := wire(t, payload)
		r := colabmodel.ManagementRequest{Space: f.Space(), Page: id(1), ExpectedRevision: c.Revision, OperationID: op, Operation: "page.share", Payload: raw, SenderDevice: id(2), IssuedAt: issued, ExpiresAt: issued + 60_000}
		// Display-only operations name no revision.
		if len(operation) == 1 {
			r.Operation, r.ExpectedRevision = operation[0], ""
		}
		input, err := r.Encode()
		must(t, err)
		return wire(t, object{"request": encode(input), "payload": encode(raw), "signature": encode(ed25519.Sign(key, input))})
	}
	now := uint64(time.Now().UnixMilli())
	share := object{"pageId": id(1), "mode": "link"}
	code := func(raw []byte) string {
		var v struct{ Code string }
		must(t, json.Unmarshal(raw, &v))
		return v.Code
	}
	other := ed25519.NewKeyFromSeed(make([]byte, 32))
	if got := code(f.request(t, "POST", BrowserManagementPath, envelope(id(60), share, other, now), device(t, 2), 403)); got != "DENIED" {
		t.Fatal(got)
	}
	if got := code(f.request(t, "POST", BrowserManagementPath, envelope(id(61), share, sign, now-120_000), device(t, 2), 403)); got != "EXPIRED" {
		t.Fatal(got)
	}
	body := envelope(id(62), share, sign, now)
	first := f.request(t, "POST", BrowserManagementPath, body, device(t, 2), 200)
	var ack map[string]any
	must(t, json.Unmarshal(first, &ack))
	head, _ := ack["membershipHead"].(map[string]any)
	if len(ack) != 2 || ack["operationId"] != id(62) || len(head) != 2 || head["revision"] == nil || head["statementHash"] == nil {
		t.Fatalf("%s", first)
	}
	c, err := f.Catalog(t.Context())
	must(t, err)
	if c.Pages[0].Sharing != "link" {
		t.Fatal("share did not apply", c.Pages[0])
	}
	// Display-only: projects and a pin change the owner's list and answer the head.
	projects := object{"pages": []any{object{"pageId": id(1), "projects": []any{"Design"}}}}
	for _, req := range []struct {
		op      string
		payload object
	}{{"page.projects", projects}, {"page.pin", object{"pageId": id(1), "pinned": true}}} {
		var got map[string]any
		must(t, json.Unmarshal(f.request(t, "POST", BrowserManagementPath, envelope(id(63), req.payload, sign, now, req.op), device(t, 2), 200), &got))
		if got["operationId"] != id(63) || got["membershipHead"] == nil {
			t.Fatal(req.op, got)
		}
	}
	c, err = f.Catalog(t.Context())
	must(t, err)
	if len(c.Pages[0].Projects) != 1 || c.Pages[0].Projects[0] != "Design" || len(c.Projects) != 1 {
		t.Fatal("projects did not apply", c.Pages[0], c.Projects)
	}
	raw, _ := json.Marshal(c.Pages[0])
	if !strings.Contains(string(raw), `"pinned":true`) && !strings.Contains(string(raw), `"pin"`) {
		t.Fatalf("pin did not apply: %s", raw)
	}
	bad := object{"pages": []any{object{"pageId": id(1), "projects": []any{" bad"}}}}
	if got := code(f.request(t, "POST", BrowserManagementPath, envelope(id(64), bad, sign, now, "page.projects"), device(t, 2), 400)); got != "INVALID" {
		t.Fatal(got)
	}
	// Another device's context cannot carry this device's request.
	f.register(t, 3)
	f.request(t, "POST", BrowserManagementPath, body, device(t, 3), 403)
}
