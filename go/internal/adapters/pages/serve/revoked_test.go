package serve

import (
	"bytes"
	"net/http"
	"testing"
	"time"
)

// Remote ends a revoked device's sessions. The serve also refuses one itself,
// on every route a device can reach and whether or not it had registered.
func TestTheServeRefusesADeviceItKnowsIsRevoked(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	f.register(t, 5)
	list, err := f.Catalog(t.Context())
	must(t, err)

	// A held read that waits while its own device is revoked.
	type reply struct {
		status int
		body   []byte
	}
	held := make(chan reply, 1)
	req, err := http.NewRequestWithContext(t.Context(), "GET", "http://localhost/api/pages/after/"+list.Token, nil)
	must(t, err)
	req.Header = device(t, 4)
	go func() {
		res, err := f.client.Do(req)
		if err != nil {
			held <- reply{}
			return
		}
		defer res.Body.Close()
		var body bytes.Buffer
		_, _ = body.ReadFrom(res.Body)
		held <- reply{res.StatusCode, body.Bytes()}
	}()
	settle(func() int { return len(f.holds) }, func(n int) bool { return n == 1 })

	for _, n := range []int{4, 6} { // 6 never registered
		f.request(t, "GET", "/api/pages", nil, device(t, n), 200)
		f.request(t, "POST", "/.tmt/remote/device-events", wire(t, object{"type": "device.revoked", "deviceId": id(n), "grantRevision": 2}), http.Header{"Tmt-Device-Event": {"1"}}, 200)
	}
	select {
	case got := <-held:
		if got.status != 403 || bytes.Contains(got.body, []byte(id(1))) {
			t.Errorf("the held list answered its revoked device: %d %s", got.status, got.body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the held list did not answer")
	}
	refusal := f.request(t, "POST", "/api/storage", wire(t, object{"version": 1, "page": id(1), "dryRun": true}), device(t, 4), 403)
	for _, n := range []int{4, 6} {
		for _, path := range []string{"/api/pages", "/api/pages/after/" + list.Token, "/api/pages/" + id(1) + "/summary-details", "/api/pages/" + id(2) + "/summary-details", "/api/session", "/api/templates", "/api/serve-release"} {
			if got := f.request(t, "GET", path, nil, device(t, n), 403); !bytes.Equal(got, refusal) {
				t.Errorf("%s: %s", path, got)
			}
		}
		for _, page := range []string{id(1), id(2)} {
			if got := f.request(t, "POST", "/api/work-numbers", wire(t, object{"pageId": page, "blocks": []string{}}), device(t, n), 403); !bytes.Equal(got, refusal) {
				t.Errorf("work numbers of %s: %s", page, got)
			}
		}
	}
	// Any other device keeps its reads, registered or not.
	for _, n := range []int{5, 7} {
		f.request(t, "GET", "/api/session", nil, device(t, n), 200)
		f.request(t, "GET", "/api/pages", nil, device(t, n), 200)
	}
}
