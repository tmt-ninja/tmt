package colabcmd

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/colabpages"
)

// runInstalled is tmt-colab as an installed release runs it. Its version is the
// VERSION file beside it, and it refuses its upgrade check while an "unready"
// file lies there, recording each check.
func runInstalled() int {
	exe, err := os.Executable()
	if err != nil {
		return 1
	}
	dir := filepath.Dir(exe)
	version, err := os.ReadFile(filepath.Join(dir, "VERSION"))
	if err != nil {
		return 1
	}
	Version = string(version)
	if slices.Contains(os.Args, "--upgrade-check") {
		checks, err := os.OpenFile(filepath.Join(dir, "checks"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if err != nil {
			return 1
		}
		_, err = checks.WriteString("checked\n")
		if checks.Close() != nil || err != nil {
			return 1
		}
		if _, err = os.Stat(filepath.Join(dir, "unready")); err == nil {
			return 1
		}
	}
	page := &fstest.MapFile{Data: []byte("<head></head>")}
	app := fstest.MapFS{"app/index.html": page, "app/renderer.html": page, "app/mockup-renderer.html": page, "app/reader.html": page,
		"app/assets/owner.js": page, "app/assets/app.css": page, "chrome.css": page, "brand.svg": page}
	return Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, app)
}

// A background serve of one installed release, a newer release selected while it
// cannot pass its check, and then the fault passing. Real processes: the serve
// replaces itself by exec and nothing restarts it.
func TestBackgroundServeMovesToTheInstalledRelease(t *testing.T) {
	// A Unix socket path is short.
	root, err := os.MkdirTemp("/tmp", "cu-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { colabpages.RemoveAll(root) })
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	data := filepath.Join(root, "data")
	must(os.Mkdir(data, 0700))
	core := filepath.Join(root, "tmt")
	must(clitest.LinkScript(core, "#!/bin/sh\nread -r request\ncase $request in *'\"storage.root\"'*) printf '{\"dataRoot\":\"%s\"}' '"+data+"';; *) exit 1;; esac\n"))
	self, err := os.Executable()
	must(err)
	lib := filepath.Join(root, "lib", "tmt-colab")
	install := func(id, version string) string {
		dir := filepath.Join(lib, "releases", id)
		must(os.MkdirAll(dir, 0700))
		program := filepath.Join(dir, "tmt-colab")
		if os.Link(self, program) != nil {
			body, err := os.ReadFile(self)
			must(err)
			must(os.WriteFile(program, body, 0700))
		}
		file, err := os.Open(program)
		must(err)
		defer file.Close()
		hash := sha256.New()
		_, err = io.Copy(hash, file)
		must(err)
		receipt := fmt.Sprintf(`{"version":%q,"file_sha256":{"tmt-colab":"%x"}}`, version, hash.Sum(nil))
		must(os.WriteFile(filepath.Join(dir, "receipt.json"), []byte(receipt), 0600))
		must(os.WriteFile(filepath.Join(dir, "VERSION"), []byte(version), 0600))
		return program
	}
	current := filepath.Join(lib, "current")
	older := install("older", "0.1.0-alpha.1")
	newer := install("newer", "0.1.0-alpha.2")
	must(os.Symlink(filepath.Join("releases", "older"), current))

	run := func(ctx context.Context, program string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, program, args...)
		cmd.Env = []string{"HOME=" + root, "TMT_HOME=" + data, "TMT_EXECUTABLE=" + core, "PATH=", "LANG=C"}
		out, err := clitest.CombinedOutput(cmd)
		return string(out), err
	}
	out, err := run(t.Context(), older, "serve", "--background", "--json")
	if err != nil {
		t.Fatal(out, err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if out, err := run(ctx, newer, "stop", "--json"); err != nil {
			t.Error(out, err)
		}
	})
	await := func(what string, done func() bool) {
		t.Helper()
		deadline := time.After(45 * time.Second)
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for !done() {
			select {
			case <-deadline:
				t.Fatal("timed out waiting: " + what)
			case <-tick.C:
			}
		}
	}
	checks := func() int {
		raw, err := os.ReadFile(filepath.Join(filepath.Dir(newer), "checks"))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return strings.Count(string(raw), "checked")
	}

	unready := filepath.Join(filepath.Dir(newer), "unready")
	must(os.WriteFile(unready, nil, 0600))
	next := current + ".next"
	must(os.Symlink(filepath.Join("releases", "newer"), next))
	must(os.Rename(next, current))
	await("the older serve to check the newer release", func() bool { return checks() > 0 })

	// The old serve still holds the space and answers, and the command a user
	// would try says why it is still there.
	if out, err = run(t.Context(), newer, "ls", "--json"); err != nil {
		t.Fatal(out, err)
	}
	out, err = run(t.Context(), newer, "serve", "--background", "--json")
	want := "Colab is already serving with 0.1.0-alpha.1; release 0.1.0-alpha.2 is installed. Run tmt colab stop, then tmt colab serve --background."
	if err == nil || !strings.Contains(out, "COLAB_ALREADY_SERVING") || !strings.Contains(out, want) {
		t.Fatal(out, err)
	}

	must(os.Remove(unready))
	await("the background serve to move to the newer release by itself", func() bool {
		code, raw, err := serve.Post(t.Context(), data, "/.tmt/colab/local/release", nil)
		var status struct{ Running string }
		return err == nil && code == 200 && json.Unmarshal(raw, &status) == nil && status.Running == "0.1.0-alpha.2"
	})
	if checks() < 2 {
		t.Fatal("the failed release was not checked again")
	}
}
