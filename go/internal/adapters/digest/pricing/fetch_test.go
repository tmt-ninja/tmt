package pricing

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestPricingTargetRefusesUnapprovedURLForms(t *testing.T) {
	for _, address := range []string{"", "off", "http://example.org", "http://localhost.evil", "http://localhost@evil.example",
		"https://user:secret@example.org", "https://example.org/has a space"} {
		if target, _ := pricingTarget(address, true); target != nil {
			t.Errorf("accepted %q", address)
		}
	}
	for _, address := range []string{"http://localhost:8080/", "http://127.0.0.1/", "http://[::1]/"} {
		if target, local := pricingTarget(address, true); target == nil || !local {
			t.Errorf("did not admit %q as loopback", address)
		}
	}
	if target, local := pricingTarget("", false); target == nil || target.String() != publicPricingURL || local {
		t.Fatalf("default pricing target = %v, local %v", target, local)
	}
}

func TestStatusPricingRefreshRemembersFailedAttemptsAndPreservesLastGoodTable(t *testing.T) {
	root := t.TempDir()
	var requests atomic.Int64
	var fail atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests.Add(1)
		if req.Method != http.MethodGet || req.Header.Get("User-Agent") != "tmt-digest/test" ||
			req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" {
			t.Errorf("unexpected pricing request: %s %#v", req.Method, req.Header)
		}
		if fail.Load() {
			http.Redirect(w, req, "/forbidden", http.StatusTemporaryRedirect)
			return
		}
		_, _ = w.Write(embedded)
	}))
	defer server.Close()
	t.Setenv("TMT_DIGEST_PRICING_URL", server.URL)
	fail.Store(true)
	if result := Refresh(t.Context(), root, "test", 1); result.origin != "built-in" {
		t.Fatalf("failed refresh = %+v", result)
	}
	if result := Refresh(t.Context(), root, "test", 30_000); result.origin != "built-in" || requests.Load() != 1 {
		t.Fatalf("failed attempt did not space requests: %+v, requests %d", result, requests.Load())
	}
	fail.Store(false)
	if result := Refresh(t.Context(), root, "test", 30_001); result.origin != "fetched" || *result.fetchedAtMs != 30_001 {
		t.Fatalf("accepted refresh = %+v", result)
	}
	cache := filepath.Join(root, "digest", "pricing", cachePath)
	before, err := os.ReadFile(cache)
	if err != nil {
		t.Fatal(err)
	}
	if result := ReadOnly(root); result.origin != "cached" || *result.fetchedAtMs != 30_001 || requests.Load() != 2 {
		t.Fatalf("read-only = %+v, requests %d", result, requests.Load())
	}
	if after, err := os.ReadFile(cache); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("read-only changed the cache: %v", err)
	}
	fail.Store(true)
	if result := Refresh(t.Context(), root, "test", 60_001); result.origin != "cached" || *result.fetchedAtMs != 30_001 ||
		requests.Load() != 3 {
		t.Fatalf("failed refresh did not preserve prices: %+v, requests %d", result, requests.Load())
	}
}
