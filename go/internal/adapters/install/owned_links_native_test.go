package install

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/home"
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

// A symlinked component in the home's path does not make owned links drift,
// on either side: the one caller of native owned_drift, inspect_local_drift
// (skill_installation/drift.rs :14-16), resolves the root first
// (`let global = files::resolved(global)?`), so the expected coordinate
// (owned.rs :895, `source(&assets, ...)`) and the link's resolved source
// (:307, `files::resolved(&source)?`) are both resolved. Go's
// InspectLocalDrift resolves its root the same way before ownedSkillDrift.
func TestOwnedDriftThroughASymlinkedHomeIsNotDriftAsNative(t *testing.T) {
	base, global, _, source, digest := ownedStoreFixture(t)
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(global, alias); err != nil {
		t.Fatal(err)
	}
	userHome := filepath.Join(base, "user")
	directory := filepath.Join(userHome, ".claude", "skills")
	if err := os.MkdirAll(directory, 0755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(directory, "demo")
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
	getenv := func(string) string { return "" }
	for name, root := range map[string]string{"real path": global, "through the symlink": alias} {
		drift, err := InspectLocalDrift(home.Root{Dir: root}, userHome, base, getenv)
		if err != nil || slices.Contains(drift, target) {
			t.Errorf("%s: drift = %v (%v)", name, drift, err)
		}
	}
	// The inner function alone, given an unresolved root, would call the
	// link drift; no caller does that on either side.
	if drift, err := ownedSkillDrift(alias, []string{directory}); err != nil || !reflect.DeepEqual(drift, []string{target}) {
		t.Errorf("unresolved root: drift = %v (%v)", drift, err)
	}
	// The entry does look at this target: an edited store is drift there.
	if err := os.WriteFile(filepath.Join(source, "SKILL.md"), []byte("edited"), 0644); err != nil {
		t.Fatal(err)
	}
	if drift, err := InspectLocalDrift(home.Root{Dir: alias}, userHome, base, getenv); err != nil || !slices.Contains(drift, target) {
		t.Errorf("edited store through the symlink: drift = %v (%v)", drift, err)
	}
}
