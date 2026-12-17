package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

// A release index that cannot be authenticated is refused under its own code
// in the upgrade and extension envelopes (#8009), never as a generic failure.
func TestUnauthenticatedReleaseIndexKeepsItsRefusalCode(t *testing.T) {
	for _, code := range []string{release.CodeReleaseSignatureInvalid, release.CodeReleaseKeyUntrusted, release.CodeReleaseIndexRollback} {
		err := fmt.Errorf("acquire: %w", &release.IndexAuthenticationError{Code: code, Subject: "tmt alpha"})
		body, _ := json.Marshal(failedUpgrade(err).JSON())
		if !strings.Contains(string(body), `"code":"`+code+`"`) || strings.Contains(string(body), `"cause":`) {
			t.Fatalf("upgrade envelope: %s", body)
		}
		if failure := describeExtensionUpgradeApplyError("ops", err); failure.Code != code || !strings.Contains(failure.Message, "could not be authenticated") {
			t.Fatalf("extension upgrade row: %+v", failure)
		}
	}
	if code := releaseFailureCode("EXTENSION_INSTALL_FAILED", errors.New("Release index requires SHA-256.")); code != "EXTENSION_INSTALL_FAILED" {
		t.Fatalf("an ordinary failure changed its code to %s", code)
	}
}
