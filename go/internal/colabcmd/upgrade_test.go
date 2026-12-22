package colabcmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// installedCommand runs this test binary as an installed tmt-colab. Its
// version is the name of its release folder.
func installedCommand() int {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	Version = filepath.Base(filepath.Dir(exe))
	app := fstest.MapFS{}
	for _, name := range []string{"app/index.html", "app/renderer.html", "app/mockup-renderer.html", "app/reader.html", "app/assets/app.js", "app/assets/app.css", "chrome.css", "brand.svg"} {
		app[name] = &fstest.MapFile{Data: []byte("x"), Mode: 0o444}
	}
	return Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, app)
}

// installation is a private prefix and space with real processes. The serve
// and the commands reach their Core through different executables.
type installation struct {
	t                         *testing.T
	prefix, root, home, serve string
}

func newInstallation(t *testing.T) *installation {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	folder := func(parent, name string) string {
		dir, err := os.MkdirTemp(parent, name)
		if err == nil {
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			dir, err = filepath.EvalSymlinks(dir)
		}
		if err != nil {
			t.Fatal(err)
		}
		return dir
	}
	// Releases are hard links of this binary, so they stay on its volume. A
	// socket needs the short path of the space.
	w := &installation{t: t, prefix: folder(filepath.Dir(exe), "prefix-"), root: folder("/tmp", "cu-"), home: t.TempDir()}
	for _, dir := range []string{"bin", "lib/tmt-colab/releases"} {
		if err := os.MkdirAll(filepath.Join(w.prefix, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../lib/tmt-colab/current/tmt-colab", filepath.Join(w.prefix, "bin", "tmt-colab")); err != nil {
		t.Fatal(err)
	}
	w.serve = filepath.Join(w.home, "started-with")
	w.core(filepath.Join(w.prefix, "bin", "tmt"))
	w.core(w.serve)
	return w
}

// core is a tmt that only names the data folder, and refuses that as long as
// the file beside it exists.
func (w *installation) core(path string) {
	w.t.Helper()
	script := fmt.Sprintf("#!/bin/sh\nread -r request\n[ ! -e '%s.refuses' ] || exit 1\nprintf '{\"dataRoot\":\"%s\"}'\n", path, w.root)
	if err := clitest.LinkScript(path, script); err != nil {
		w.t.Fatal(err)
	}
}

func (w *installation) install(version string) {
	w.t.Helper()
	exe, err := os.Executable()
	if err != nil {
		w.t.Fatal(err)
	}
	w.installProgram(version, exe)
}

func (w *installation) installProgram(version, exe string) {
	w.t.Helper()
	dir := filepath.Join(w.prefix, "lib", "tmt-colab", "releases", version)
	if err := os.Mkdir(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.Link(exe, filepath.Join(dir, "tmt-colab")); err != nil {
		w.t.Fatal(err)
	}
	file, err := os.Open(exe)
	if err != nil {
		w.t.Fatal(err)
	}
	defer file.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		w.t.Fatal(err)
	}
	receipt := fmt.Sprintf(`{"version":%q,"file_sha256":{"tmt-colab":"%x"}}`, version, sum.Sum(nil))
	if err := os.WriteFile(filepath.Join(dir, "receipt.json"), []byte(receipt), 0o600); err != nil {
		w.t.Fatal(err)
	}
	lib := filepath.Dir(filepath.Dir(dir))
	if err := os.Symlink(filepath.Join("releases", version), filepath.Join(lib, "next")); err != nil {
		w.t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(lib, "next"), filepath.Join(lib, "current")); err != nil {
		w.t.Fatal(err)
	}
}

func (w *installation) run(core string, args ...string) (stdout, stderr string, err error) {
	w.t.Helper()
	cmd := exec.CommandContext(w.t.Context(), filepath.Join(w.prefix, "bin", "tmt-colab"), args...)
	cmd.Env = []string{"HOME=" + w.home, "TMT_HOME=" + w.root, "TMT_EXECUTABLE=" + core, "PATH=", "LANG=C"}
	var errs bytes.Buffer
	cmd.Stderr = &errs
	out, err := clitest.Output(cmd)
	return string(out), errs.String(), err
}

// command is one that a person or an agent runs after the upgrade.
func (w *installation) command(args ...string) (stdout, stderr string) {
	w.t.Helper()
	stdout, stderr, err := w.run(filepath.Join(w.prefix, "bin", "tmt"), args...)
	if err != nil {
		w.t.Fatalf("%v: %v %s", args, err, stderr)
	}
	return stdout, stderr
}

func (w *installation) start() {
	w.t.Helper()
	first, err := filepath.EvalSymlinks(filepath.Join(w.prefix, "bin", "tmt-colab"))
	if err != nil {
		w.t.Fatal(err)
	}
	if _, stderr, err := w.run(w.serve, "serve", "--background", "--json"); err != nil {
		w.t.Fatal(err, stderr)
	}
	w.t.Cleanup(func() {
		// Not the command link: the newest release may be one that cannot start.
		cmd := exec.Command(first, "stop", "--json")
		cmd.Env = []string{"HOME=" + w.home, "TMT_HOME=" + w.root, "TMT_EXECUTABLE=" + filepath.Join(w.prefix, "bin", "tmt"), "PATH=", "LANG=C"}
		if out, err := clitest.CombinedOutput(cmd); err != nil || !strings.Contains(string(out), `"stopped"`) {
			w.t.Errorf("the serve did not stop: %v %s", err, out)
		}
	})
}

// release is what the serve says about itself, or nothing while it restarts.
func (w *installation) release() (running string, failed bool) {
	code, raw, err := serve.Post(w.t.Context(), w.root, "/.tmt/colab/local/serve-release", nil)
	var status struct {
		Running       string
		RestartFailed bool
	}
	if err != nil || code != 200 || json.Unmarshal(raw, &status) != nil {
		return "", false
	}
	return status.Running, status.RestartFailed
}

func (w *installation) until(what string, done func() bool) {
	w.t.Helper()
	deadline := time.Now().Add(time.Minute)
	for !done() {
		if time.Now().After(deadline) {
			running, failed := w.release()
			w.t.Fatalf("%s: running %q, failed %v", what, running, failed)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// One check that failed, as when Core is busy during the same upgrade, once
// left the serve on its old release for good, and nobody was told (#8716).
func TestABackgroundServeMovesAfterACheckThatFailed(t *testing.T) {
	t.Parallel()
	w := newInstallation(t)
	w.install("1.0.0")
	w.start()
	refuses := w.serve + ".refuses"
	if err := os.WriteFile(refuses, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	w.install("2.0.0")
	w.until("the check did not fail", func() bool { _, failed := w.release(); return failed })

	// The old serve keeps its lock and its pages, and every command says so.
	created, _ := w.command("page", "create", "--title", "Written before the move", "--no-open", "--json")
	var page struct{ PageID string }
	if err := json.Unmarshal([]byte(created), &page); err != nil || page.PageID == "" {
		t.Fatal(created, err)
	}
	_, told := w.command("page", "read", page.PageID, "--json")
	_, again, err := w.run(filepath.Join(w.prefix, "bin", "tmt"), "serve", "--background")
	if err == nil || !strings.Contains(again, "COLAB_ALREADY_SERVING") {
		t.Fatal("the old serve lost its lock", again, err)
	}
	for _, text := range []string{told, again} {
		for _, want := range []string{"2.0.0 is installed", "1.0.0 is still running", "tmt colab stop", "tmt colab serve --background"} {
			if !strings.Contains(text, want) {
				t.Errorf("%q does not say %q", text, want)
			}
		}
	}
	// A failure in JSON mode stays one JSON value.
	_, refused, err := w.run(filepath.Join(w.prefix, "bin", "tmt"), "page", "read", "00000000", "--json")
	if err == nil || !json.Valid([]byte(refused)) {
		t.Errorf("%v %q", err, refused)
	}
	if running, _ := w.release(); running != "1.0.0" {
		t.Fatalf("%q serves while the check fails", running)
	}

	if err := os.Remove(refuses); err != nil {
		t.Fatal(err)
	}
	w.until("the serve did not move", func() bool { running, _ := w.release(); return running == "2.0.0" })
	read, told := w.command("page", "read", page.PageID, "--json")
	if !strings.Contains(read, "Written before the move") || told != "" {
		t.Fatal(read, told)
	}
}

// A serve outlives the tmt that started it. It then moves with the tmt of its
// own installation, for this upgrade and the next.
func TestABackgroundServeMovesWithoutTheTmtThatStartedIt(t *testing.T) {
	t.Parallel()
	w := newInstallation(t)
	w.install("1.0.0")
	w.start()
	if err := os.Remove(w.serve); err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"2.0.0", "3.0.0"} {
		w.install(version)
		w.until("the serve did not move to "+version, func() bool { running, _ := w.release(); return running == version })
	}
}

// The command link leads to the newest release, also when that one cannot
// start. The old serve must not take its decoder from there.
func TestAReleaseThatCannotStartLeavesTheServeWorking(t *testing.T) {
	t.Parallel()
	w := newInstallation(t)
	w.install("1.0.0")
	w.start()
	broken := filepath.Join(w.prefix, "broken")
	if err := clitest.LinkScript(broken, "#!/bin/sh\nexit 1\n"); err != nil {
		t.Fatal(err)
	}
	w.installProgram("2.0.0", broken)
	w.until("the check did not fail", func() bool { _, failed := w.release(); return failed })
	cmd := exec.CommandContext(t.Context(), filepath.Join(w.prefix, "lib", "tmt-colab", "releases", "1.0.0", "tmt-colab"),
		"page", "create", "--title", "Still here", "--no-open", "--json")
	cmd.Env = []string{"HOME=" + w.home, "TMT_HOME=" + w.root, "TMT_EXECUTABLE=" + w.serve, "PATH=", "LANG=C"}
	if out, err := clitest.CombinedOutput(cmd); err != nil {
		t.Fatalf("the old serve cannot create a page: %v %s", err, out)
	}
	if running, _ := w.release(); running != "1.0.0" {
		t.Fatalf("%q serves although 2.0.0 cannot start", running)
	}
	// The next good release needs no help.
	w.install("3.0.0")
	w.until("the serve did not move", func() bool { running, _ := w.release(); return running == "3.0.0" })
}
