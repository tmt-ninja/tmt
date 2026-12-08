package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// Native has ONE inspection of a current layout, and it checks every
// command link of the product (native_install/managed.rs inspect_layout
// :112-119, publication.rs check_links :234-260): an absent link, a link to
// the managed target and a link that still names the FORMER installation
// pass; anything else is refused. Go's ReadNativeInstallation looked at the
// tmt link alone and admitted only the managed target, so it refused the
// state native's own migration leaves and never saw a foreign tmux-team.
//
// The release here has no receipt: the link check comes before the receipt
// is read, so the row tells the two apart by which refusal answers. Every
// path is below t.TempDir and the reader writes nothing.
func TestInstallationReaderChecksBothCommandLinksAsNative(t *testing.T) {
	if !flavor.NativeCompatible {
		t.Skip("the merged build reads native's two command links")
	}
	const id = "11111111-1111-4111-8111-111111111111"
	managed, former := nativeManagedLinkTarget(), nativeFormerLinkTarget()
	for _, row := range []struct {
		name      string
		links     map[string]string // name -> link target; "" is a regular file
		refused   string
		linkedBin bool
	}{
		{name: "bin is a link to a directory", links: map[string]string{flavor.Binary: managed, "tmux-team": managed}, linkedBin: true},
		{name: "tmt names the former installation", links: map[string]string{flavor.Binary: former, "tmux-team": former}},
		{name: "both managed", links: map[string]string{flavor.Binary: managed, "tmux-team": managed}},
		{name: "both absent", links: map[string]string{}},
		{name: "foreign tmux-team file", links: map[string]string{flavor.Binary: managed, "tmux-team": ""}, refused: "tmux-team"},
		{name: "foreign tmux-team link", links: map[string]string{flavor.Binary: managed, "tmux-team": "/usr/bin/true"}, refused: "tmux-team"},
		{name: "foreign tmt link", links: map[string]string{flavor.Binary: "/usr/bin/true"}, refused: flavor.Binary},
	} {
		t.Run(row.name, func(t *testing.T) {
			prefix, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			bin, root := filepath.Join(prefix, "bin"), filepath.Join(prefix, "lib", flavor.Binary)
			release := filepath.Join(root, "releases", id)
			for _, dir := range []string{bin, release} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			executable := filepath.Join(release, flavor.Binary)
			if err := os.WriteFile(executable, []byte("not run"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join("releases", id), filepath.Join(root, "current")); err != nil {
				t.Fatal(err)
			}
			for name, target := range row.links {
				path := filepath.Join(bin, name)
				if target == "" {
					err = os.WriteFile(path, []byte("someone else's command"), 0755)
				} else {
					err = os.Symlink(target, path)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if row.linkedBin {
				real := filepath.Join(prefix, "bin-real")
				if err := os.Rename(bin, real); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(real, bin); err != nil {
					t.Fatal(err)
				}
			}
			_, err = ReadNativeInstallation(executable)
			if row.linkedBin {
				// A bin that is a link to a directory is not a managed
				// layout on either side (native publication.rs directory
				// :60-75 reads <prefix>/bin without following a link).
				if err != errNativeUpgradeUnmanaged {
					t.Fatalf("a linked bin = %v, want the unmanaged refusal", err)
				}
				return
			}
			if err == nil {
				t.Fatal("a release without a receipt was read")
			}
			refusing := strings.HasPrefix(err.Error(), "Refusing to replace ")
			if row.refused == "" {
				if refusing {
					t.Fatalf("the links were refused: %v", err)
				}
				return
			}
			want := "Refusing to replace " + filepath.Join(bin, row.refused) +
				". Remove it using its original package manager or choose another prefix."
			if err.Error() != want {
				t.Fatalf("reader = %v\n  want %s", err, want)
			}
		})
	}
}

// Native's uninstall plan sorts each command link itself: the managed
// target and the FORMER installation's are TMT's and removed, anything else
// is kept (native_install/remove.rs plan_current_product_removal :127-147).
// Go's plan first reads the installation, and that read refused a tmt link
// naming the former installation, so the whole plan stopped. The removal
// read admits it now; a foreign tmt link is still refused by this read and
// tmux-team is still the plan's own to sort.
func TestRemovalReaderAdmitsAFormerCommandLinkAsNative(t *testing.T) {
	if !flavor.NativeCompatible || flavor.Trial {
		t.Skip("only the merged build that owns the shared prefix knows the former target")
	}
	const id = "11111111-1111-4111-8111-111111111111"
	managed, former := nativeManagedLinkTarget(), nativeFormerLinkTarget()
	for _, row := range []struct {
		name    string
		links   map[string]string
		refused bool
	}{
		{name: "tmt names the former installation", links: map[string]string{flavor.Binary: former, "tmux-team": former}},
		{name: "tmt managed, a foreign tmux-team", links: map[string]string{flavor.Binary: managed, "tmux-team": "/usr/bin/true"}},
		{name: "a foreign tmt link", links: map[string]string{flavor.Binary: "/usr/bin/true"}, refused: true},
	} {
		t.Run(row.name, func(t *testing.T) {
			prefix, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			bin, root := filepath.Join(prefix, "bin"), filepath.Join(prefix, "lib", flavor.Binary)
			release := filepath.Join(root, "releases", id)
			for _, dir := range []string{bin, release} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			executable := filepath.Join(release, flavor.Binary)
			if err := os.WriteFile(executable, []byte("not run"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join("releases", id), filepath.Join(root, "current")); err != nil {
				t.Fatal(err)
			}
			for name, target := range row.links {
				if err := os.Symlink(target, filepath.Join(bin, name)); err != nil {
					t.Fatal(err)
				}
			}
			// No receipt: the link check answers first, the receipt after.
			_, err = readNativeInstallationForRemoval(executable)
			if err == nil {
				t.Fatal("a release without a receipt was read")
			}
			if refusing := strings.HasPrefix(err.Error(), "Refusing to replace "); refusing != row.refused {
				t.Fatalf("removal read = %v, refused %t", err, row.refused)
			}
		})
	}
}
