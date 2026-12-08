package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Native file_lock.rs exclusive (:24-29) maps EVERY failure of the flock
// call into "Cannot acquire publication lock; another installer may be
// running: {error}", a held lock being only one of them. Go passed any
// other failure on bare from the setup, record, uninstall and installation
// locks. A closed descriptor is the failure a unit can make without a
// second process.
func TestEveryFailedPublicationLockSaysNativesSentence(t *testing.T) {
	lock, err := os.OpenFile(filepath.Join(t.TempDir(), "x.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	const sentence = "Cannot acquire publication lock; another installer may be running: "
	err = takePublicationLock(lock)
	if err == nil || !strings.HasPrefix(err.Error(), sentence) || err.Error() == publicationLockHeld() {
		t.Fatalf("failed lock = %v; want %q and the cause, not a held lock", err, sentence)
	}

	// One owner: no other file of the package takes a lock itself.
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("package files: %v, %v", files, err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || name == "publication_lock.go" {
			continue
		}
		body, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), "sys.TryLockExclusive(") {
			t.Errorf("%s takes a lock without native's sentence for its failures", name)
		}
	}
}
