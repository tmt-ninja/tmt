package install

import (
	"strings"
	"testing"
)

// Native tmt-adapters native_install/artifact.rs metadata (:189-225) reads
// the manifest as a JSON value: a member that is missing or of another kind
// is null, and the check on that member refuses with its own sentence.
func TestManifestMembersRefuseWithTheirOwnSentenceAsNative(t *testing.T) {
	const name, target = "tmt-ops-t.tar.gz", "t"
	digest := strings.Repeat("a", 64)
	entry := func(members string) string { return `{"artifacts":{"` + name + `":{` + members + `}},` }
	good := `"kind":"executable-zip","name":"` + name + `","target_triples":["t"],"checksums":{"sha256":"` + digest + `"}`
	release := `"releases":[{"app_name":"tmt-ops","app_version":"1.2.3","artifacts":["` + name + `"]}]}`
	const mismatch, checksum = "Native archive metadata or target does not match.", "Native archive requires a SHA-256 checksum."
	for _, row := range []struct{ line, body, want string }{
		{":190-197, the manifest is not an object", `[]`, mismatch},
		{":190-197, artifacts is not an object", `{"artifacts":[],` + release, mismatch},
		{":190-197, no entry of that name", `{"artifacts":{},` + release, mismatch},
		{":190-197, the entry is not an object", `{"artifacts":{"` + name + `":7},` + release, mismatch},
		{":190-197, kind", entry(strings.Replace(good, "executable-zip", "installer", 1)) + release, mismatch},
		{":190-197, two targets", entry(strings.Replace(good, `["t"]`, `["t","u"]`, 1)) + release, mismatch},
		{":190-197, a target that is not text", entry(strings.Replace(good, `["t"]`, `[7]`, 1)) + release, mismatch},
		{":198-201, checksums is not an object", entry(strings.Replace(good, `{"sha256":"`+digest+`"}`, `"x"`, 1)) + release, checksum},
		{":198-201, no checksums", entry(`"kind":"executable-zip","name":"`+name+`","target_triples":["t"]`) + release, checksum},
		{":198-201, sha256 is not a digest", entry(strings.Replace(good, digest, "abc", 1)) + release, checksum},
		{":202-204", entry(good) + `"releases":{}}`, "Native manifest releases are missing."},
		{":205-216, no release names it", entry(good) + `"releases":[7,{"artifacts":"x"}]}`, "Native archive must belong to exactly one TMT release."},
		{":205-216, another package", entry(good) + strings.Replace(release, "tmt-ops", "tmt-cli", 1), "Native archive must belong to exactly one TMT release."},
		{":217-219", entry(good) + strings.Replace(release, `"1.2.3"`, `7`, 1), "Native release version is missing."},
		{":220-221", entry(good) + strings.Replace(release, "1.2.3", "1.2", 1), "Native release version is invalid."},
		// Go only (PORTING): native passes serde_json's own error on.
		{"not JSON", `{"artifacts":`, "Invalid native release manifest."},
	} {
		_, _, _, err := localNativeArchiveMetadata([]byte(row.body), "tmt-ops", name, target)
		if err == nil || err.Error() != row.want {
			t.Errorf("artifact.rs %s\n   got %v\n  want %s", row.line, err, row.want)
		}
	}
	version, sum, assets, err := localNativeArchiveMetadata([]byte(entry(good+`,"assets":[{"path":"LICENSE"}],"name":"`+name+`"`)+release), "tmt-ops", name, target)
	if err != nil || version != "1.2.3" || sum != digest || string(assets) != `[{"path":"LICENSE"}]` {
		t.Errorf("a valid manifest = %q, %q, %s (%v)", version, sum, assets, err)
	}
}
