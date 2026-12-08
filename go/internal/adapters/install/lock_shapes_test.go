package install

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Native tmt-adapters file_lock.rs exclusive (:25-29): a lock another
// process holds is refused with the errno text, which differs by platform as
// nix prints it. Native setup/publication.rs remove_lock (:213-224) takes the
// setup lock before it unlinks it.
func TestHeldLocksSayTheCauseAndTheSetupLockIsRemovedHeldAsNative(t *testing.T) {
	want := "Cannot acquire publication lock; another installer may be running: EAGAIN: Try again"
	if runtime.GOOS == "darwin" {
		want = "Cannot acquire publication lock; another installer may be running: EAGAIN: Resource temporarily unavailable"
	}
	hold := func(path string) *os.File {
		t.Helper()
		file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { file.Close() })
		if held, err := sys.TryLockExclusive(file); err != nil || !held {
			t.Fatalf("hold %s = %v, %v", path, held, err)
		}
		return file
	}

	root := t.TempDir()
	directory, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer directory.Close()
	hold(filepath.Join(root, "install.lock"))
	if lock, err := openNativeInstallLock(directory); err == nil || err.Error() != want {
		if lock != nil {
			lock.Close()
		}
		t.Errorf("held install.lock (native_install mod.rs :330)\n   got %v\n  want %s", err, want)
	}

	settings := filepath.Join(t.TempDir(), "settings.json")
	lockPath := filepath.Join(filepath.Dir(settings), ".tmt-setup.lock")
	if err := removeSetupLock(settings); err != nil {
		t.Errorf("no lock to remove = %v", err)
	}
	held := hold(lockPath)
	if err := removeSetupLock(settings); err == nil || err.Error() != want {
		t.Errorf("remove_lock under a running publication\n   got %v\n  want %s", err, want)
	}
	if _, err := os.Lstat(lockPath); err != nil {
		t.Errorf("the held lock was unlinked: %v", err)
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	if err := removeSetupLock(settings); err != nil {
		t.Errorf("remove a free lock = %v", err)
	}
	if _, err := os.Lstat(lockPath); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the free lock stays: %v", err)
	}
	if err := os.Mkdir(lockPath, 0700); err != nil {
		t.Fatal(err)
	}
	if err := removeSetupLock(settings); err == nil {
		t.Error("a directory at the lock path was accepted")
	}
}
