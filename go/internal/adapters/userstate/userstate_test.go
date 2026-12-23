package userstate

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

type note struct {
	Text string `json:"text"`
}

func world(t *testing.T) (root home.Root, dir string) {
	t.Helper()
	dir = t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_STATE_HOME", "")
	root = home.Root{Dir: filepath.Join(dir, "data")}
	if err := os.Mkdir(root.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	return root, dir
}

func wantText(t *testing.T, root home.Root, want string) {
	t.Helper()
	var got note
	if found, err := Read(root, "note", &got); err != nil || found != (want != "") || got.Text != want {
		t.Fatalf("record of %s = %v %q, %v; want %q", root.Dir, found, got.Text, err, want)
	}
}

func TestRecordsBelongToOneDataFolder(t *testing.T) {
	root, dir := world(t)
	other := home.Root{Dir: filepath.Join(dir, "other")}
	wantText(t, root, "")
	if _, err := os.Stat(filepath.Join(dir, ".local")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a read created the state folder")
	}
	for text, of := range map[string]home.Root{"one": root, "two": other} {
		if err := Write(of, "note", note{text}); err != nil {
			t.Fatal(err)
		}
	}
	link := home.Root{Dir: filepath.Join(dir, "link")}
	if err := os.Symlink(root.Dir, link.Dir); err != nil {
		t.Fatal(err)
	}
	wantText(t, link, "one")
	if err := Write(root, "note", note{"new"}); err != nil {
		t.Fatal(err)
	}
	wantText(t, root, "new")

	removed, err := Forget(root)
	if err != nil || filepath.Dir(removed) != filepath.Join(dir, ".local", "state", "tmt", "clock") {
		t.Fatalf("forget = %q, %v", removed, err)
	}
	wantText(t, root, "")
	wantText(t, other, "two")
	if removed, err := Forget(root); err != nil || removed != "" {
		t.Fatalf("forget twice = %q, %v", removed, err)
	}

	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "elsewhere"))
	wantText(t, other, "")
}

func TestNothingIsRecordedInTheDataFolder(t *testing.T) {
	root, dir := world(t)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(root.Dir, link); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{root.Dir, filepath.Join(root.Dir, "state"), filepath.Join(link, "state")} {
		t.Setenv("XDG_STATE_HOME", state)
		if err := Write(root, "note", note{"x"}); !errors.Is(err, errInside) {
			t.Errorf("write below %s = %v", state, err)
		}
		if _, err := Read(root, "note", &note{}); !errors.Is(err, errInside) {
			t.Errorf("read below %s = %v", state, err)
		}
		if removed, err := Forget(root); err != nil || removed != "" {
			t.Errorf("forget below %s = %q, %v", state, removed, err)
		}
	}
}

func TestARecordCountsOnlyWhenItIsPrivateAndWhole(t *testing.T) {
	root, dir := world(t)
	other := home.Root{Dir: filepath.Join(dir, "other")}
	file := map[string]string{}
	for _, of := range []home.Root{root, other} {
		if err := Write(of, "note", note{"text"}); err != nil {
			t.Fatal(err)
		}
		at, err := locate(of)
		if err != nil {
			t.Fatal(err)
		}
		file[of.Dir] = filepath.Join(at.parent, at.name, "note.json")
	}
	path := file[root.Dir]
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := os.ReadFile(file[other.Dir])
	if err != nil {
		t.Fatal(err)
	}
	refused := func(step string) {
		t.Helper()
		if found, err := Read(root, "note", &note{}); !errors.Is(err, ErrRecord) || found {
			t.Fatalf("%s = %v, %v", step, found, err)
		}
	}
	for step, body := range map[string][]byte{"text": []byte("x"), "empty": nil, "the record of another folder": foreign} {
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
		refused(step)
	}
	if err := errors.Join(os.WriteFile(path, good, 0600), os.Chmod(path, 0640)); err != nil {
		t.Fatal(err)
	}
	refused("a file that others can read")
	if err := errors.Join(os.Chmod(path, 0600), os.Chmod(filepath.Dir(path), 0755)); err != nil {
		t.Fatal(err)
	}
	refused("a folder that others can read")
	if err := errors.Join(os.Chmod(filepath.Dir(path), 0700), os.Rename(path, path+".x"), os.Symlink(path+".x", path)); err != nil {
		t.Fatal(err)
	}
	refused("a link")
	if err := Write(root, "note", note{"new"}); err != nil {
		t.Fatal(err)
	}
	wantText(t, root, "new")
}
