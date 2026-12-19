//go:build releaserehearsal

package release

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

// Run with: go test -tags releaserehearsal -ldflags "-X <package>.rehearsalIndexKey=<public key>".
// The public key is a rehearsal job's throwaway; no private key is involved.
func TestRehearsalBuildTrustsProductionPlusTheInjectedKey(t *testing.T) {
	injected, err := base64.RawURLEncoding.Strict().DecodeString(rehearsalIndexKey)
	if err != nil || len(injected) != 32 {
		t.Fatalf("the test needs -ldflags -X ...rehearsalIndexKey=<public key>: %v", err)
	}
	set := pinnedIndexKeys
	if len(set.keys) != len(productionIndexKeys.keys)+1 {
		t.Fatalf("pinned %d keys, want the production keys and one more", len(set.keys))
	}
	for _, production := range productionIndexKeys.keys {
		if _, trusted := set.lookup(indexKeyID(production.public)); !trusted {
			t.Errorf("production key %s is not trusted", indexKeyID(production.public))
		}
	}
	last := set.keys[len(set.keys)-1]
	if last.state != indexKeyStandby || string(last.public[:]) != string(injected) {
		t.Errorf("the injected key must be the one added, as standby, so it never signs: %+v", last)
	}
	if VersionLabel != " (rehearsal build)" {
		t.Errorf("--version says %q", VersionLabel)
	}
	err = (&IndexAuthenticationError{Code: CodeReleaseSignatureInvalid, Subject: "x", detail: "y"})
	if !strings.Contains(err.Error(), "(rehearsal build)") {
		t.Errorf("a refusal does not say it comes from a rehearsal build: %v", err)
	}
	var refusal *IndexAuthenticationError
	if !errors.As(err, &refusal) {
		t.Fatal("not a refusal")
	}
}
