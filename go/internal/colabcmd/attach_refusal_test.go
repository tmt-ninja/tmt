package colabcmd

import (
	"errors"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/extserve"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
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

// Asking again for an upload that is not there cannot help, so the command does not say to.
func TestAResumeOfNoUploadNamesTheList(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Files", "--no-open")["pageId"].(string)
	socket := filepath.Join(c.root, "colab", "door.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(socket, 0600); err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != serve.AttachPath {
			t.Error(r.URL.Path)
		}
		w.WriteHeader(404)
		io.WriteString(w, `{"code":"COLAB_STATE_MISSING"}`)
	})}
	go server.Serve(l)
	t.Cleanup(func() { server.Close() })
	args := []string{"attachment", "attach", id, "--resume", "gone"}
	err = c.local(t.Context(), args)
	code, text := c.refusal(args, err)
	if code != "COLAB_STATE_MISSING" || !strings.Contains(text, `no unfinished upload "gone"`) || !strings.Contains(text, "tmt colab attachment pending") || !strings.Contains(text, "attach "+id+" FILE") {
		t.Fatal(code, text)
	}
}
