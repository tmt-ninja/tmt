package cli

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// Native writes the config file with serde_json::to_vec_pretty and a newline
// (tmt-adapters config/document.rs :366-368): a name's ampersand and angle
// brackets are written as the characters.
func TestConfigFileKeepsSerdeEscapesInUserName(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv(flavor.EnvHome, filepath.Join(user, "go"))
	workspace := filepath.Join(user, "workspace")
	if err := os.Mkdir(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(workspace)
	var stdout, stderr bytes.Buffer
	args := []string{"config", "set", "user.name", "R&D <x>", "--global", "--json"}
	if status := personApplication().run(context.Background(), args, &stdout, &stderr); status != 0 {
		t.Fatalf("exit %d, stdout %q, stderr %q", status, &stdout, &stderr)
	}
	found := false
	_ = filepath.WalkDir(user, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		data, _ := os.ReadFile(path)
		if bytes.Contains(data, []byte(`"name"`)) {
			found = true
			if !bytes.Contains(data, []byte(`"name": "R&D <x>"`)) {
				t.Errorf("%s holds %q", path, data)
			}
		}
		return nil
	})
	if !found {
		t.Fatal("no config file holds the name")
	}
}

// A document nested through a MarshalJSON method keeps serde's escapes too:
// native builds `ls --detected --json` as one serde_json value.
func TestDiscoverySourceKeepsSerdeEscapes(t *testing.T) {
	socket := "/tmp/a&b/<s>"
	var out bytes.Buffer
	err := output.EncodeJSON(&out, discoveryReport{Version: 1,
		Sources: []discoverySource{{Host: "h&h", Socket: &socket, Status: "ok"}}, Candidates: []discoveryRow{}}, "")
	want := `{"version":1,"observedAtMs":0,"sources":[{"host":"h&h","socket":"/tmp/a&b/<s>","status":"ok","reason":null}],` +
		`"candidates":[],"truncated":false}` + "\n"
	if err != nil || out.String() != want {
		t.Fatalf("%q (%v), want %q", out.String(), err, want)
	}
}

// The row of a failed phase is a member of `upgrade --json`.
func TestFailedUpgradeRowKeepsSerdeEscapes(t *testing.T) {
	row := string(extensionUpgradePhaseFailure("colab", errors.New("read <stdin> & stop.")))
	if !strings.Contains(row, "read <stdin> & stop.") || strings.Contains(row, `\u00`) {
		t.Fatalf("%s", row)
	}
}

// A progress line is refused over 1024 bytes (native_progress.rs child
// sender). A version of 300 ampersands is a line of under 400 bytes as serde
// writes it and of over 1800 with each written as six.
func TestProgressLineBoundCountsSerdeBytes(t *testing.T) {
	var out bytes.Buffer
	sender := &extensionProgressSender{output: &out, product: "colab"}
	sender.send(extensionProgressEvent{Kind: "selected", Version: strings.Repeat("&", 300)})
	if sender.disabled || !strings.Contains(out.String(), strings.Repeat("&", 300)) {
		t.Fatalf("disabled=%t line of %d bytes", sender.disabled, out.Len())
	}
}
