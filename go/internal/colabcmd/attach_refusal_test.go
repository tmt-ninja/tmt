package colabcmd

import (
	"errors"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/extserve"
	"os"
	"path/filepath"
	"testing"
)

func TestAttachRefusesAMissingFileALinkAndADirectoryAsInvalidInput(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(file, []byte("notes"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(dir, "absent.txt"), link, dir} {
		if _, err := readAttachable(path); !errors.Is(err, errInputInvalid) {
			t.Fatal(path, err)
		}
	}
	if got, err := readAttachable(file); err != nil || string(got) != "notes" {
		t.Fatal(got, err)
	}
}

func TestALocalRequestWithNoServeIsUnavailable(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "colab"), 0700); err != nil {
		t.Fatal(err)
	}
	c := &command{root: root, start: func(serveOptions) (object, error) {
		return nil, extserve.NewStartupError("COLAB_ALREADY_SERVING", "Another serve holds the lock.")
	}}
	if err := c.post(t.Context(), "/local/none", map[string]any{}, nil); !errors.Is(err, serve.ErrNotServing) {
		t.Fatal(err)
	}
}
