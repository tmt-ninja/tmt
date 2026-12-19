package serve

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/colabpages"
)

func backupOf(t *testing.T, root, to string) (*BackupReport, error) {
	t.Helper()
	exe, err := os.Executable()
	must(t, err)
	return Backup(t.Context(), root, exe, remoteCore(t, remoteCopies), to)
}

const remoteCopies = `printf list > "$5"; chmod 600 "$5"; printf '{"path":"%s","bytes":4,"objects":3,"schemaVersion":1}' "$5"`

// remoteCore stands in for tmt, whose Remote copies the attachment list.
func remoteCore(t *testing.T, does string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	core := filepath.Join(dir, "tmt")
	must(t, clitest.LinkScript(core, "#!/bin/sh\n[ \"$1 $2 $3 $4\" = 'remote backup objects --output' ] || exit 1\n"+does+"\n"))
	return core
}

// listed names the files below a folder, all of them private.
func listed(t *testing.T, folder string) (names []string) {
	t.Helper()
	must(t, filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if info.Mode().Perm() != 0o700 {
				t.Errorf("%s has mode %v", path, info.Mode())
			}
			return nil
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v", path, info.Mode())
		}
		names = append(names, strings.TrimPrefix(path, folder+"/"))
		return nil
	}))
	return names
}

// A machine that has nothing but the backup and the key opens every page, with
// what was typed up to the backup and not yet written back then.
func TestABackupOpensOnAnEmptyMachine(t *testing.T) {
	f := typedFixture(t)
	blob := filepath.Join("colab", "objects", "blobs", "aa", "bb")
	must(t, errors.Join(os.MkdirAll(filepath.Dir(filepath.Join(f.root, blob)), 0o700), os.WriteFile(filepath.Join(f.root, blob), []byte("sealed"), 0o600)))
	tab := f.openTab(t, f.dial(t, 4), id(4))
	tab.join(colabmodel.NewGeneratedID(), true)
	tab.send(typing("Typed. "))
	tab.changed()

	to := filepath.Join(t.TempDir(), "saved")
	report, err := backupOf(t, f.root, to)
	must(t, err)
	// Who types goes on, and that is not in the backup.
	tab.send(typing("Later. "))
	tab.changed()
	files := []string{blob, "colab/owner.key", "colab/pages.db", "colab/space.db", "remote/objects.db"}
	if got := listed(t, to); !slices.Equal(got, files) || report.Files != len(files) || report.Pages != 1 || report.Attachments != 3 || report.Space != f.Space() {
		t.Fatalf("%v %+v", got, report)
	}
	if formatOf(t, to) != colabstore.SchemaVersion || formatOf(t, f.root) != colabstore.SchemaVersion+1 {
		t.Fatal("the backup needs the page store to be read, or the original changed")
	}
	original, err := os.ReadFile(report.KeyFile)
	must(t, err)

	empty, err := os.MkdirTemp("/tmp", "cs-")
	must(t, err)
	t.Cleanup(func() { must(t, colabpages.RemoveAll(empty)) })
	must(t, os.Rename(filepath.Join(to, "colab"), filepath.Join(empty, "colab")))
	must(t, os.Mkdir(empty+".keys", 0o700))
	must(t, os.WriteFile(filepath.Join(empty+".keys", filepath.Base(report.KeyFile)), original, 0o600))
	exe, err := os.Executable()
	must(t, err)
	next := serveAt(t, empty, exe, "")
	v, err := next.owner.Read(t.Context(), id(1))
	must(t, err)
	if text := v.Content["blocks"].(object)[id(typedBlock)].(object)["text"].(object)["s"]; text != "Typed. Start." {
		t.Fatal(text)
	}
	if next.owner.Pages == nil {
		t.Fatal("the page store of the backup did not open")
	}
}

// Nobody waits for a backup, and each one is whole, whatever happens meanwhile.
func TestBackupsWhilePeopleWork(t *testing.T) {
	f := typedFixture(t)
	tab := f.openTab(t, f.dial(t, 4), id(4))
	tab.join(colabmodel.NewGeneratedID(), true)
	folder := t.TempDir()
	done := make(chan error, 1)
	exe, err := os.Executable()
	must(t, err)
	go func() {
		var err error
		for n := range 4 {
			_, e := Backup(t.Context(), f.root, exe, "/nonexistent", filepath.Join(folder, string(rune('a'+n))))
			err = errors.Join(err, e)
		}
		done <- err
	}()
	typed := 0
	for running := true; running; typed++ {
		select {
		case err := <-done:
			must(t, err)
			running = false
		default:
			tab.send(typing("x"))
			tab.changed()
			if typed%7 == 3 {
				f.command(t, object{"op": "insert", "id": colabmodel.NewGeneratedID(), "type": "paragraph", "text": "From a command."})
				tab.changed()
			}
		}
	}
	if left, err := os.ReadDir(folder); err != nil || len(left) != 4 {
		t.Fatal(left, err)
	}
	t.Logf("%d changes meanwhile", typed)
}

func TestABackupWithoutAServe(t *testing.T) {
	f := start(t)
	f.create(t)
	f.halt(t)
	to := filepath.Join(t.TempDir(), "saved")
	report, err := backupOf(t, f.root, to)
	must(t, err)
	if len(listed(t, to)) != report.Files || report.Pages != 1 {
		t.Fatalf("%v %+v", listed(t, to), report)
	}
}

// What cannot be a whole backup leaves nothing behind.
func TestNoHalfBackupIsLeft(t *testing.T) {
	f := typedFixture(t)
	folder := t.TempDir()
	mine := filepath.Join(folder, "mine")
	must(t, errors.Join(os.Mkdir(mine, 0o700), os.WriteFile(filepath.Join(mine, "note"), nil, 0o600)))
	key := f.root + ".keys/" + f.Space() + ".key"
	for _, c := range []struct{ name, to, want string }{
		{"an existing folder", mine, "exists already"},
		{"in the data folder", filepath.Join(f.root, "saved"), "in the data folder"},
		{"without the key", filepath.Join(folder, "saved"), "would not be complete"},
		{"the rest of another", filepath.Join(folder, "saved"), "did not finish"},
	} {
		switch c.name {
		case "without the key":
			must(t, os.Rename(key, key+".away"))
		case "the rest of another":
			must(t, os.Rename(key+".away", key))
			must(t, os.Mkdir(c.to+".partial", 0o700))
		}
		if _, err := backupOf(t, f.root, c.to); !errors.Is(err, ErrBackup) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
		if _, err := os.Stat(filepath.Join(c.to, "colab")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// Attachments without their list, or a Remote that does not know the command.
	must(t, os.MkdirAll(filepath.Join(f.root, "colab", "objects", "blobs"), 0o700))
	for _, does := range []string{"exit 2", "printf '{}'", `printf '{"objects":1}'`, `: > "$5"; printf '{"objects":1}'`} {
		exe, err := os.Executable()
		must(t, err)
		if _, err := Backup(t.Context(), f.root, exe, remoteCore(t, does), filepath.Join(folder, "other")); !errors.Is(err, ErrBackup) || !strings.Contains(err.Error(), "tmt remote backup objects") {
			t.Errorf("%s: %v", does, err)
		}
	}
	if left, err := os.ReadDir(folder); err != nil || len(left) != 2 {
		t.Fatal(left, err)
	}
	if _, err := os.Stat(filepath.Join(f.root, "colab", pagestore.DatabaseName)); err != nil {
		t.Fatal(err)
	}
}
