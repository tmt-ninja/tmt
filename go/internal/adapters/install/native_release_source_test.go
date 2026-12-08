package install

import (
	"fmt"
	"strings"
	"testing"
)

// A release receipt written before the organization transfers still reads:
// native official_repository, held by native's upgrade_tests.rs :410-414
// (legacy receipts upgrade) and artifact_tests.rs :1000-1016 (retained and
// foreign names). One rule serves the CLI and the extension receipt readers.
func TestReleaseSourceAcceptsHistoricalRepositoryNames(t *testing.T) {
	digest := strings.Repeat("a", 64)
	source := func(repository string) []byte {
		return fmt.Appendf(nil, `{"kind":"github-release","repository":%q,"release_id":7,"manifest_sha256":%q}`, repository, digest)
	}
	for _, retained := range []string{"tmt-ninja/tmt", "pj-tmt/tmt", "wkh237/tmt"} {
		got, valid := decodeNativeReleaseSource(source(retained))
		if !valid || got.Repository != retained || got.ReleaseID != 7 {
			t.Errorf("%s: %+v, %t", retained, got, valid)
		}
		if extension, valid := decodeExtensionSource(source(retained)); !valid || extension == nil || extension.Repository != retained {
			t.Errorf("extension reader, %s: %+v, %t", retained, extension, valid)
		}
	}
	for _, foreign := range []string{"wkh237/tmux-team", "attacker/tmt", "wkh237/tmux-team-fork", "WKH237/TMUX-TEAM", "WKH237/TMT", ""} {
		if _, valid := decodeNativeReleaseSource(source(foreign)); valid {
			t.Errorf("foreign repository %q was accepted", foreign)
		}
	}
	for name, raw := range map[string]string{
		"another kind":    `{"kind":"github-actions","repository":"tmt-ninja/tmt","release_id":7,"manifest_sha256":"` + digest + `"}`,
		"no release id":   `{"kind":"github-release","repository":"tmt-ninja/tmt","release_id":0,"manifest_sha256":"` + digest + `"}`,
		"short digest":    `{"kind":"github-release","repository":"tmt-ninja/tmt","release_id":7,"manifest_sha256":"aa"}`,
		"unknown member":  `{"kind":"github-release","repository":"tmt-ninja/tmt","release_id":7,"manifest_sha256":"` + digest + `","x":1}`,
		"repository null": `{"kind":"github-release","repository":null,"release_id":7,"manifest_sha256":"` + digest + `"}`,
	} {
		if _, valid := decodeNativeReleaseSource([]byte(raw)); valid {
			t.Errorf("%s was accepted", name)
		}
	}
}
