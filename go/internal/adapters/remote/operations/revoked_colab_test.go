package operations

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// The real Colab serve behind the real door: both refuse a removed device.
func TestARemovedDeviceReadsNothingFromColab(t *testing.T) {
	h := loopback(t, "browser", 0)
	h.extension.Close()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	colab, err := serve.Bind(t.Context(), h.root, exe, nil)
	if err != nil {
		t.Fatal(err)
	}
	ran := make(chan error, 1)
	go func() { ran <- colab.Run(context.Background(), "attached") }()
	t.Cleanup(func() {
		colab.Stop()
		select {
		case err := <-ran:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("the serve did not stop")
		}
	})
	const page = "00000000-0000-4000-8000-000000000001"
	marshal := func(v any) []byte {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	create := marshal(serve.Create{Page: page, Title: "Secret plan", Source: "<p>text</p>"})
	status, reply, err := serve.Post(t.Context(), h.root, serve.ManagementPath, marshal(serve.Management{Space: colab.Space(), Page: page, Revision: "1", ID: remoteprotocol.NewID(), Operation: "page.create", Payload: remoteprotocol.EncodeBase64URL(create)}))
	if err != nil || status != 200 {
		t.Fatal(status, string(reply), err)
	}

	tab := h.tab()
	admitted, ok := h.sessions.Context(t.Context(), &tab.cookie)
	if !ok {
		t.Fatal("no context")
	}
	owner := admitted.Context.HeaderValue()
	direct := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", colab.Path)
	}}}
	type read struct {
		method, path, body string
	}
	ask := func(client *http.Client, base, header, value string, r read) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), r.method, base+r.path, strings.NewReader(r.body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(header, value)
		if r.method == "POST" {
			req.Header.Set("Origin", h.origin)
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, string(bytes.TrimSpace(raw))
	}
	throughDoor := func(r read) (int, string) {
		return ask(h.client, h.origin+strings.TrimSuffix(mountPath, "/"), "Cookie", tab.cookie, r)
	}
	toServe := func(r read) (int, string) { return ask(direct, "http://localhost", "Tmt-Device-Context", owner, r) }
	reads := []read{
		{"GET", "/api/pages", ""},
		{"GET", "/api/pages/after/" + strings.Repeat("0", 64), ""},
		{"GET", "/api/pages/" + page + "/summary-details", ""},
		{"POST", "/api/work-numbers", `{"pageId":"` + page + `","blocks":[]}`},
	}
	for _, r := range reads {
		if code, body := throughDoor(r); code != 200 || !strings.Contains(body, page) {
			t.Fatalf("before, through the door: %s %d %s", r.path, code, body)
		}
		if code, body := toServe(r); code != 200 || !strings.Contains(body, page) {
			t.Fatalf("before, at the serve: %s %d %s", r.path, code, body)
		}
	}
	// What a route that requires registration answers this unregistered device.
	refusedCode, refusal := toServe(read{"POST", "/api/storage", `{"version":1,"page":"` + page + `","dryRun":true}`})
	if refusedCode != 403 {
		t.Fatal(refusedCode, refusal)
	}

	events, cancel := context.WithCancel(t.Context())
	defer cancel()
	revoked := make(chan struct{}, 8)
	delivering := make(chan struct{})
	go func() {
		defer close(delivering)
		h.ops.management.(*Devices).RunEvents(events, func(ctx context.Context, event map[string]any) bool {
			ok := h.mounts.DeviceEvent(ctx, event)
			if ok && event["type"] == "device.revoked" {
				revoked <- struct{}{}
			}
			return ok
		})
	}()
	h.terminal("remove")
	for _, r := range reads {
		if code, body := throughDoor(r); code == 200 || strings.Contains(body, page) || strings.Contains(body, "Secret") {
			t.Errorf("after, through the door: %s %d %s", r.path, code, body)
		}
	}
	select {
	case <-revoked:
	case <-time.After(4 * time.Second):
		t.Fatal("the serve was not told")
	}
	other := strings.Replace(page, "1", "2", 1)
	for _, r := range append(reads,
		read{"GET", "/api/pages/" + other + "/summary-details", ""},
		read{"POST", "/api/work-numbers", `{"pageId":"` + other + `","blocks":[]}`},
	) {
		if code, body := toServe(r); code != refusedCode || body != refusal {
			t.Errorf("after, at the serve: %s %d %s", r.path, code, body)
		}
	}
	cancel()
	<-delivering
}
