package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// The ordinary publish keeps native's command links (publication.rs
// check_links :234-259 and ensure_links :262-284): a foreign command file
// refuses before activation; afterwards a missing link is created and one
// that names the former installation is retargeted.
func TestOrdinaryPublishRepairsCommandLinksAsNative(t *testing.T) {
	if !flavor.NativeCompatible || flavor.Trial {
		t.Skip("only the merged build that can upgrade repairs native's two command links")
	}
	managed, former := nativeManagedLinkTarget(), nativeFormerLinkTarget()
	for _, row := range []struct {
		name    string
		links   map[string]string // name -> link target; "" is a regular file
		refused string
	}{
		{name: "both present", links: map[string]string{flavor.Binary: managed, "tmux-team": managed}},
		{name: "second link deleted", links: map[string]string{flavor.Binary: managed}},
		{name: "both deleted", links: map[string]string{}},
		{name: "second link names the former installation", links: map[string]string{flavor.Binary: managed, "tmux-team": former}},
		{name: "both name the former installation", links: map[string]string{flavor.Binary: former, "tmux-team": former}},
		{name: "foreign command file", links: map[string]string{flavor.Binary: managed, "tmux-team": ""}, refused: "tmux-team"},
		{name: "foreign link", links: map[string]string{flavor.Binary: managed, "tmux-team": "/usr/bin/true"}, refused: "tmux-team"},
	} {
		t.Run(row.name, func(t *testing.T) {
			prefix, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			bin := filepath.Join(prefix, "bin")
			if err := os.Mkdir(bin, 0700); err != nil {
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
			confirmed := 0
			check, finalize := nativePublishLinks(prefix, func() error { confirmed++; return nil })
			err = check()
			if row.refused != "" {
				want := "Refusing to replace " + filepath.Join(bin, row.refused) +
					". Remove it using its original package manager or choose another prefix."
				if err == nil || err.Error() != want || confirmed != 1 {
					t.Fatalf("check = %v (confirmed %d), want %q", err, confirmed, want)
				}
				// Refused before activation: nothing in bin moved.
				for name, target := range row.links {
					if got, _ := os.Readlink(filepath.Join(bin, name)); got != target && target != "" {
						t.Fatalf("%s changed to %q", name, got)
					}
				}
				if body, err := os.ReadFile(filepath.Join(bin, row.refused)); row.links[row.refused] == "" &&
					(err != nil || string(body) != "someone else's command") {
					t.Fatalf("the foreign file changed: %q, %v", body, err)
				}
				return
			}
			if err != nil || confirmed != 1 {
				t.Fatalf("check = %v (confirmed %d)", err, confirmed)
			}
			if err := finalize(); err != nil {
				t.Fatal(err)
			}
			entries, err := os.ReadDir(bin)
			if err != nil || len(entries) != 2 {
				t.Fatalf("bin holds %v (%v), want the two command links and no temporary name", entries, err)
			}
			for _, name := range []string{flavor.Binary, "tmux-team"} {
				if got, err := os.Readlink(filepath.Join(bin, name)); err != nil || got != managed {
					t.Fatalf("%s -> %q (%v), want %q", name, got, err, managed)
				}
			}
			if err := finalize(); err != nil {
				t.Fatalf("a second repair is not a no-op: %v", err)
			}
		})
	}
	if !strings.HasPrefix(managed, "..") || managed == former {
		t.Fatalf("fixture targets: %q and %q", managed, former)
	}
}

// Native data_exists follows a link (uninstall_command.rs :222).
func TestUninstallDataNoteFollowsALinkToADirectory(t *testing.T) {
	world := t.TempDir()
	real, link, dangling, file := filepath.Join(world, "real"), filepath.Join(world, "link"), filepath.Join(world, "dangling"), filepath.Join(world, "file")
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(world, "absent"), dangling); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{real: true, link: true, dangling: false, file: false, filepath.Join(world, "none"): false} {
		if got := nativeDataDirectoryExists(path); got != want {
			t.Errorf("%s: exists = %t, want %t", filepath.Base(path), got, want)
		}
	}
}
