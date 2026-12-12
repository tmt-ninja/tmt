package api

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// Native api_command fault for an unwritable root: Failure::storage_access
// carries Codex's sandbox refusal as reason and fix; without it the generic
// explanation is unchanged.
func TestStorageNotWritableFaultCarriesTheCodexSandboxRefusal(t *testing.T) {
	plain, err := encodeFault(storageNotWritable("/private/root"))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"error":{"code":"STORAGE_NOT_WRITABLE","message":"TMT cannot write its data directory /private/root. An agent sandbox may be blocking it: allow that directory or use the provider's escalation for the next authorized command. No API operation was performed."}}`; string(plain.Body) != want {
		t.Fatalf("plain = %s", plain.Body)
	}
	t.Setenv("CODEX_SANDBOX", "seatbelt")
	refused, err := encodeFault(storageNotWritable("/private/root"))
	if err != nil {
		t.Fatal(err)
	}
	body := string(refused.Body)
	if !strings.HasPrefix(body, `{"error":{"code":"STORAGE_NOT_WRITABLE","message":"This Codex sandbox blocks writes to TMT data at /private/root, so `+flavor.Binary+` api did not run. No API operation was performed.","reason":"codex-sandbox","fix":"Approve running it outside the sandbox when Codex asks;`) ||
		!strings.HasSuffix(body, `this command is not available in this Codex."}}`) || refused.Status != 1 {
		t.Fatalf("refused = %s (status %d)", body, refused.Status)
	}
}
