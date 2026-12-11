package skills

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestInstallPublishesPrivateGuidesAndRefusesChanges(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "go-home")
	root := home.Root{Dir: dir}
	generation, err := Install(root)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(generation) != filepath.Join(dir, "skill-assets") {
		t.Fatalf("generation outside managed store: %s", generation)
	}
	for _, name := range names {
		entry := filepath.Join(generation, name, "SKILL.md")
		bytes, err := os.ReadFile(entry)
		if err != nil || !strings.Contains(string(bytes), "`"+flavor.Binary+" ") {
			t.Fatalf("read %s: expected isolated CLI guidance (%v)", entry, err)
		}
		info, err := os.Stat(entry)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("managed guide is not private: %v, %v", info, err)
		}
	}
	if again, err := Install(root); err != nil || again != generation {
		t.Fatalf("second Install = %q, %v", again, err)
	}
	extra := filepath.Join(generation, "tmt", "EXTRA.md")
	if err := os.WriteFile(extra, []byte("user addition"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(root); err == nil {
		t.Fatal("accepted unexpected provider-readable file")
	}
	if _, err := os.Stat(extra); err != nil {
		t.Fatalf("modified generation was changed: %v", err)
	}
}

func TestInstallRefusesSymlinkedStore(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root.Dir, "skill-assets")); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(root); err == nil {
		t.Fatal("accepted a symlinked skill store")
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatalf("wrote outside tmt-go home: %v, %v", entries, err)
	}
}

func TestInstallOwnershipRequiresUnchangedFormerBundle(t *testing.T) {
	layout := []string{"tmux-team", "tmt-inbox", "tmt-office", "tmt-prop-create", "tmt-avatar-create"}
	root := home.Root{Dir: t.TempDir()}
	for length := 1; length <= len(layout); length++ {
		var framed []byte
		for _, name := range layout[:length] {
			body := []byte(name + " guidance\n")
			if length != 1 {
				framed = binary.BigEndian.AppendUint64(framed, uint64(len(body)))
			}
			framed = append(framed, body...)
		}
		version := filepath.Join(root.Dir, "skill-assets", fmt.Sprintf("%x", sha256.Sum256(framed)))
		source := filepath.Join(version, "tmux-team")
		if OwnsSource(root, source) {
			t.Fatal("missing former source supplied ownership")
		}
		for _, name := range layout[:length] {
			dir := filepath.Join(version, name)
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(name+" guidance\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if !OwnsSource(root, source) {
			t.Fatalf("valid former bundle of %d skills refused", length)
		}
		peer := filepath.Join(version, layout[length-1], "SKILL.md")
		if err := os.WriteFile(peer, []byte("edited\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if OwnsSource(root, source) {
			t.Fatal("modified bundle supplied ownership")
		}
	}
}
