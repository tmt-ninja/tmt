package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestOnlyOneRestoreRunsAtATime(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	if err := os.Mkdir(filepath.Join(root.Dir, "workspace"), 0700); err != nil {
		t.Fatal(err)
	}
	release, err := LockRestore(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LockRestore(root); !errors.Is(err, ErrRestoreRunning) {
		t.Fatalf("a second restore = %v", err)
	}
	release()
	release, err = LockRestore(root)
	if err != nil {
		t.Fatalf("a restore after the first one = %v", err)
	}
	release()
}
