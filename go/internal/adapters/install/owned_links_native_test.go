package install

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
)

// ownedStoreFixture is one owner's materialized skill in a private store,
// built by hand: nothing is installed.
func ownedStoreFixture(t *testing.T) (base, global, assets, source, digest string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	global = filepath.Join(base, "home")
	assets = filepath.Join(global, skillAssetDir)
	digest = ownedSkillDigest("demo", []SkillFile{{Path: "SKILL.md", Content: "x"}})
	source = filepath.Join(assets, "owners", "ops", digest, "demo")
	if err := os.MkdirAll(source, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "SKILL.md"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	return base, global, assets, source, digest
}

// Native owned_source (tmt-adapters skill_installation/owned.rs :226-262)
// compares RESOLVED paths: the parent of the owner directory with the
// store's owners directory, and the source with its canonical coordinate.
// A link whose text reaches the store through an alias keeps its owner.
func TestOwnedLinkThroughAnAliasKeepsItsOwnerAsNative(t *testing.T) {
	base, global, assets, source, digest := ownedStoreFixture(t)
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(global, alias); err != nil {
		t.Fatal(err)
	}
	owners := map[string]skills.OwnerRecord{"demo": {Owner: "ops", Digest: digest, Targets: []string{}}}
	elsewhere := filepath.Join(base, "elsewhere", "demo")
	for name, row := range map[string]struct {
		text string
		want string
	}{
		"direct":  {source, "ops"},
		"aliased": {filepath.Join(alias, skillAssetDir, "owners", "ops", digest, "demo"), "ops"},
		// The text's own coordinate is not the store's: resolving the whole
		// path to the store proves nothing (:232-235).
		"a link to the source from outside": {elsewhere, ""},
	} {
		directory := filepath.Join(base, "roots", name)
		if err := os.MkdirAll(directory, 0755); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(directory, "demo")
		if err := os.Symlink(row.text, target); err != nil {
			t.Fatal(err)
		}
		if row.text == elsewhere {
			if err := os.Mkdir(filepath.Dir(elsewhere), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(source, elsewhere); err != nil {
				t.Fatal(err)
			}
		}
		holder, exists, err := ownedTargetHolder(assets, target, owners)
		if err != nil || !exists || holder != row.want {
			t.Errorf("%s: holder = %q, exists %v (%v), want %q", name, holder, exists, err, row.want)
		}
	}
}

// Native owned_drift (:889-916) asks prior(), which verifies the digest: a
// target whose store source was edited or removed is drift, like one that
// points somewhere else.
func TestOwnedDriftVerifiesTheStoreAsNative(t *testing.T) {
	base, global, _, source, digest := ownedStoreFixture(t)
	root := filepath.Join(base, "skills")
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "demo")
	if err := os.Symlink(source, target); err != nil {
		t.Fatal(err)
	}
	body, err := skills.EncodeOwners(map[string]skills.OwnerRecord{"demo": {Owner: "ops", Digest: digest, Targets: []string{target}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(global, skills.OwnersFile), body, 0600); err != nil {
		t.Fatal(err)
	}
	drift := func() []string {
		t.Helper()
		found, err := ownedSkillDrift(global, []string{root, filepath.Join(base, "absent-root")})
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	if found := drift(); len(found) != 0 {
		t.Errorf("an intact owned skill drifts: %v", found)
	}
	if err := os.WriteFile(filepath.Join(source, "SKILL.md"), []byte("edited"), 0644); err != nil {
		t.Fatal(err)
	}
	if found := drift(); !reflect.DeepEqual(found, []string{target}) {
		t.Errorf("edited store source: drift = %v", found)
	}
	if err := os.RemoveAll(source); err != nil {
		t.Fatal(err)
	}
	if found := drift(); !reflect.DeepEqual(found, []string{target}) {
		t.Errorf("removed store source: drift = %v", found)
	}
	// The whole generation gone: the record supplies the claim (:250-258).
	if err := os.RemoveAll(filepath.Dir(source)); err != nil {
		t.Fatal(err)
	}
	if found := drift(); len(found) != 0 {
		t.Errorf("a missing generation drifts: %v", found)
	}
}
