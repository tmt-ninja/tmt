package release

import (
	"strings"
	"testing"
)

const shapesTarget = "aarch64-apple-darwin"

func shapesManifest(app, other, extra string) (body, name string) {
	name = app + "-" + shapesTarget + ".tar.gz"
	good := `"` + name + `":{"kind":"executable-zip","name":"` + name + `","target_triples":["` + shapesTarget +
		`"],"checksums":{"sha256":"` + strings.Repeat("a", 64) + `"}}`
	return `{"artifacts":{` + good + other + `},"releases":[{"app_name":"` + app + `","app_version":"1.2.3","artifacts":["` + name + `"]}` + extra + `]}`, name
}

// Native artifact.rs select (:136-174) reads the manifest as a JSON value and
// only compares: an artifact or a release whose member has another JSON type
// fails its comparison and is skipped. Only the selected entry and the
// releases that name it are checked (metadata :189-225). So a manifest that
// carries a later artifact shape beside the archive being installed is read.
func TestNativeManifestSkipsEntriesOfAnotherShape(t *testing.T) {
	for _, row := range []struct{ name, other, extra string }{
		{name: "an unknown member", other: `,"x":{"kind":"installer","future":{"a":1}}`},
		{name: "an entry with no members", other: `,"x":{}`},
		{name: "a numeric name", other: `,"x":{"kind":"installer","name":7}`},
		{name: "a numeric kind", other: `,"x":{"kind":3}`},
		{name: "target_triples as text", other: `,"x":{"kind":"installer","target_triples":"all"}`},
		{name: "checksums as text", other: `,"x":{"kind":"installer","checksums":"none"}`},
		{name: "sha256 as an object", other: `,"x":{"kind":"installer","checksums":{"sha256":{"v":1}}}`},
		{name: "an artifact that is not an object", other: `,"x":7`},
		{name: "a release naming a number", extra: `,{"app_name":"other","app_version":"1","artifacts":[7]}`},
		{name: "a release with a numeric version", extra: `,{"app_name":"other","app_version":7,"artifacts":[]}`},
		{name: "a release that is not an object", extra: `,7`},
		{name: "a release whose artifacts are text", extra: `,{"app_name":"other","artifacts":"all"}`},
	} {
		for _, app := range []string{"tmt-cli", "tmt-ops"} {
			t.Run(row.name+"/"+app, func(t *testing.T) {
				body, name := shapesManifest(app, row.other, row.extra)
				archive := nativeAsset{Name: name, SHA256: strings.Repeat("a", 64)}
				if err := checkNativeProductManifest([]byte(body), app, shapesTarget, "1.2.3", archive); err != nil {
					t.Errorf("checkNativeProductManifest = %v", err)
				}
				if app != "tmt-cli" {
					return
				}
				got, version, err := SelectNativeCLIArchive([]byte(body), shapesTarget)
				if err != nil || got != name || version != "1.2.3" {
					t.Errorf("SelectNativeCLIArchive = %q, %q, %v", got, version, err)
				}
			})
		}
	}
}

// The sentences of native select and metadata, in their order.
func TestNativeManifestRefusesWhatNativeRefuses(t *testing.T) {
	const app = "tmt-ops"
	good, name := shapesManifest(app, "", "")
	digest := strings.Repeat("a", 64)
	replace := func(old, new string) string {
		if !strings.Contains(good, old) {
			t.Fatalf("the manifest has no %q", old)
		}
		return strings.Replace(good, old, new, 1)
	}
	for _, row := range []struct{ line, body, want string }{
		{"select :143-145", strings.Repeat(" ", nativeManifestLimit+1), "Native manifest exceeds its bound."},
		{"Go only: native passes serde_json's error on", `{"artifacts":`, "Invalid native manifest JSON."},
		{"select :146-148, no releases", `{"artifacts":{}}`, "Native manifest releases are missing."},
		{"select :146-148, releases is not an array", `{"artifacts":{},"releases":{}}`, "Native manifest releases are missing."},
		{"select :146-148, the manifest is not an object", `[]`, "Native manifest releases are missing."},
		{"select :149-151, no artifacts", `{"releases":[]}`, "Native manifest artifacts are missing."},
		{"select :149-151, artifacts is not an object", `{"artifacts":[],"releases":[]}`, "Native manifest artifacts are missing."},
		{"select :165-169, nothing for the target", replace(`["`+shapesTarget+`"]`, `["other"]`), "Native manifest must select exactly one target archive."},
		{"select :165-169, two targets on the entry", replace(`["`+shapesTarget+`"]`, `["`+shapesTarget+`","other"]`), "Native manifest must select exactly one target archive."},
		{"select :165-169, another kind", replace("executable-zip", "installer"), "Native manifest must select exactly one target archive."},
		{"select :165-169, no release of the package names it", replace(`"app_name":"`+app+`"`, `"app_name":"tmt-cli"`), "Native manifest must select exactly one target archive."},
		{"metadata :192-197, the entry's name", replace(`"name":"`+name+`"`, `"name":"other"`), "Native archive metadata or target does not match."},
		{"metadata :198-201, checksums is text", replace(`{"sha256":"`+digest+`"}`, `"none"`), "Native archive requires a SHA-256 checksum."},
		{"metadata :198-201, not a digest", replace(digest, "abc"), "Native archive requires a SHA-256 checksum."},
		{"metadata :198-201, an upper-case digest", replace(digest, strings.Repeat("A", 64)), "Native archive requires a SHA-256 checksum."},
		{"metadata :213-216, two releases name it", replace(`"]}]}`, `"]},{"app_name":"other","artifacts":["`+name+`"]}]}`), "Native archive must belong to exactly one TMT release."},
		{"metadata :217-219, a numeric version", replace(`"1.2.3"`, `7`), "Native release version is missing."},
	} {
		_, err := selectNativeManifestArchive([]byte(row.body), app, shapesTarget)
		if err == nil || err.Error() != row.want {
			t.Errorf("artifact.rs %s\n   got %v\n  want %s", row.line, err, row.want)
		}
	}
	// Two archives for the target, both named by the package's release.
	two := strings.Replace(replace(`},"releases":[`, `,"second.tar.gz":{"kind":"executable-zip","target_triples":["`+shapesTarget+`"]}},"releases":[`),
		`"artifacts":["`+name+`"]`, `"artifacts":["`+name+`","second.tar.gz"]`, 1)
	if _, err := selectNativeManifestArchive([]byte(two), app, shapesTarget); err == nil || err.Error() != "Native manifest must select exactly one target archive." {
		t.Errorf("two selected archives = %v", err)
	}
	// An archive name native's archive_root refuses (:176-187).
	odd := strings.ReplaceAll(good, name, "-"+name)
	if _, err := selectNativeManifestArchive([]byte(odd), app, shapesTarget); err == nil || err.Error() != "Invalid native archive filename." {
		t.Errorf("an archive name starting with a hyphen = %v", err)
	}
	// Duplicate names resolve to the last, as serde_json's map.
	last := replace(`"kind":"executable-zip"`, `"kind":"installer","kind":"executable-zip"`)
	if selection, err := selectNativeManifestArchive([]byte(last), app, shapesTarget); err != nil || selection != (nativeManifestSelection{name: name, version: "1.2.3", sha256: digest}) {
		t.Errorf("a repeated member = %+v, %v", selection, err)
	}
	// The index and the manifest must agree (release.rs :147-150).
	archive := nativeAsset{Name: name, SHA256: digest}
	for _, row := range []struct {
		version string
		archive nativeAsset
	}{{"1.2.4", archive}, {"1.2.3", nativeAsset{Name: "other.tar.gz", SHA256: digest}}} {
		if err := checkNativeProductManifest([]byte(good), app, shapesTarget, row.version, row.archive); err == nil || err.Error() != "Release index and cargo-dist manifest disagree." {
			t.Errorf("index %s %s = %v", row.version, row.archive.Name, err)
		}
	}
}

// Native inventory_bytes (artifact.rs :236-247) reads only the selected
// artifact's assets: another artifact's assets of any shape are not looked at.
func TestNativeArchiveInventoryReadsOnlyTheSelectedArtifact(t *testing.T) {
	const name = "tmt-cli-" + shapesTarget + ".tar.gz"
	var assets []string
	for _, path := range nativeCLIInventory {
		assets = append(assets, `{"path":"`+path+`"}`)
	}
	good := `"` + name + `":{"assets":[` + strings.Join(assets, ",") + `]}`
	for _, other := range []string{
		``,
		`,"x":{"future":{"a":1}}`,
		`,"x":{"assets":"none"}`,
		`,"x":{"assets":[{"path":7}]}`,
		`,"x":{"assets":[7]}`,
		`,"x":7`,
	} {
		found, err := nativeArchiveInventory([]byte(`{"artifacts":{`+good+other+`}}`), name)
		if err != nil || len(found) != len(nativeCLIInventory) {
			t.Errorf("beside %q: %q, %v", other, found, err)
		}
	}
	for _, row := range []struct{ line, body, want string }{
		{":238-241, the manifest is not an object", `[]`, "Native archive asset inventory is missing."},
		{":238-241, no entry of that name", `{"artifacts":{}}`, "Native archive asset inventory is missing."},
		{":238-241, assets is text", `{"artifacts":{"` + name + `":{"assets":"none"}}}`, "Native archive asset inventory is missing."},
		{":242-246, an asset that is not an object", `{"artifacts":{"` + name + `":{"assets":[7]}}}`, "Invalid archive asset path."},
		{":242-246, a numeric path", `{"artifacts":{"` + name + `":{"assets":[{"path":7}]}}}`, "Invalid archive asset path."},
		{":242-246, an asset without a path", `{"artifacts":{"` + name + `":{"assets":[{}]}}}`, "Invalid archive asset path."},
		{":242-246, Path is not path", `{"artifacts":{"` + name + `":{"assets":[{"Path":"tmt"}]}}}`, "Invalid archive asset path."},
		{":283-287, no assets", `{"artifacts":{"` + name + `":{"assets":[]}}}`, "Unexpected native archive asset inventory."},
		{"Go only: native passes serde_json's error on", `{"artifacts":`, "Native archive asset inventory is missing."},
	} {
		if _, err := nativeArchiveInventory([]byte(row.body), name); err == nil || err.Error() != row.want {
			t.Errorf("artifact.rs %s\n   got %v\n  want %s", row.line, err, row.want)
		}
	}
}
