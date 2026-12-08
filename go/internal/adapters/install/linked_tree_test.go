package install

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Native tmt-adapters native_install/receipt.rs verify_identity (:506-510 for
// the skills tree, :518-521 for the hosted one) looks at a recorded tree's
// root without following it, and verify_tree (:47-63) at what is below: a
// link or a file where a recorded directory was is "Installed release
// inventory has changed.". repair.rs required (:41-75) then offers no repair,
// because safe_layout (:91-122) admits only real files and directories.
func TestALinkedRecordedTreeIsAChangedInventoryAsNative(t *testing.T) {
	const binary, id = "tmt-ops", "0b0b0b0b-0b0b-4b0b-8b0b-0b0b0b0b0b0b"
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	release := filepath.Join(prefix, "lib", binary, "releases", id)
	elsewhere := filepath.Join(prefix, "elsewhere")
	for _, dir := range []string{filepath.Join(prefix, "bin"), release, filepath.Join(elsewhere, "demo")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{filepath.Join(release, "receipt.json"), filepath.Join(elsewhere, "demo", "SKILL.md")} {
		if err := os.WriteFile(file, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	tree := map[string]map[string]bool{
		"": {"receipt.json": true, "skills": true}, "skills": {"demo": true}, "skills/demo": {"SKILL.md": true},
	}
	verify := func() error {
		t.Helper()
		directory, err := os.Open(release)
		if err != nil {
			t.Fatal(err)
		}
		defer directory.Close()
		return verifyExtensionInventory(directory, release, "", tree, map[string]string{"skills/demo/SKILL.md": "00"}, binary)
	}
	place := func(path string, make func(string) error) {
		t.Helper()
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		if err := make(path); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target string) func(string) error {
		return func(path string) error { return os.Symlink(target, path) }
	}
	file := func(path string) error { return os.WriteFile(path, []byte("x"), 0600) }
	skills := filepath.Join(release, "skills")
	for _, row := range []struct {
		line, name string
		arrange    func()
	}{
		{":506-510", "the tree's root is a link", func() { place(skills, link(elsewhere)) }},
		{":506-510", "the tree's root is a file", func() { place(skills, file) }},
		{":47-63", "a directory below the root is a link", func() {
			place(skills, func(path string) error { return os.Mkdir(path, 0700) })
			place(filepath.Join(skills, "demo"), link(filepath.Join(elsewhere, "demo")))
		}},
	} {
		row.arrange()
		err := verify()
		if !errors.Is(err, errExtensionInventoryChanged) {
			t.Errorf("receipt.rs %s, %s\n   got %v\n  want %v", row.line, row.name, err, errExtensionInventoryChanged)
		}
		var damage *extensionReceiptDamage
		if !errors.As(extensionDamage(err, true), &damage) || damage.detail != "Installed release inventory has changed." {
			t.Errorf("%s: damage = %v", row.name, extensionDamage(err, true))
		}
		// The repair is offered only for a layout of real files and
		// directories: with a link inside, neither side offers it; a plain
		// file where the tree was is damage both sides repair.
		if safe := extensionRepairLayoutSafe(prefix, binary, id); safe != (row.name == "the tree's root is a file") {
			t.Errorf("%s: repair layout safe = %v", row.name, safe)
		}
	}
}
