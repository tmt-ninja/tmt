package colabcmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/colabpages"
)

// install is a private Colab installation with a background serve on it.
type install struct {
	*testing.T
	dir, lib, data, link string
	env                  []string
}

func newInstall(t *testing.T) *install {
	t.Helper()
	// The socket path has to stay short, so this is not t.TempDir().
	dir, err := os.MkdirTemp("", "cu")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	i := &install{T: t, dir: dir, lib: filepath.Join(dir, "lib", "tmt-colab"), data: filepath.Join(dir, "data"), link: filepath.Join(dir, "tmt-colab")}
	for _, path := range []string{filepath.Join(i.lib, "releases"), i.data, filepath.Join(dir, "home")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	// The command on PATH follows the install, like the one the installer writes.
	if err := os.Symlink("lib/tmt-colab/current/tmt-colab", i.link); err != nil {
		t.Fatal(err)
	}
	// Core names the data folder, unless the test says that it is down. The door
	// is one that somebody else started, so the serve attaches to it.
	core := filepath.Join(dir, "tmt")
	if err := clitest.LinkScript(core, `#!/bin/sh
case "$*" in
api)
  read -r request
  case $request in *'"storage.root"'*) ;; *) exit 1;; esac
  if [ -e '`+dir+`/core-down' ]; then echo >> '`+dir+`/core-asked'; exit 1; fi
  printf '{"dataRoot":"%s"}' '`+i.data+`';;
'remote status --json') echo '{"running":true,"origin":"http://127.0.0.1:9","path":"/r/abc"}';;
*) exit 1;;
esac
`); err != nil {
		t.Fatal(err)
	}
	i.env = append([]string{"HOME=" + filepath.Join(dir, "home"), "TMT_HOME=" + i.data, "TMT_EXECUTABLE=" + core, "PATH=", "LANG=C"}, colabpages.Env()...)
	return i
}

// release installs a version: a healthy one, or an executable that cannot start.
func (i *install) release(version string, healthy bool) {
	i.Helper()
	dir := filepath.Join(i.lib, "releases", version)
	if err := os.Mkdir(dir, 0700); err != nil {
		i.Fatal(err)
	}
	program := filepath.Join(dir, "tmt-colab")
	var err error
	if healthy {
		err = clitest.LinkBuild(i.Context(), program, "../../test/fixtures/colab-release-fixture")
	} else {
		err = clitest.LinkScript(program, "#!/bin/sh\nexit 1\n")
	}
	if err != nil {
		i.Fatal(err)
	}
	raw, err := os.ReadFile(program)
	if err != nil {
		i.Fatal(err)
	}
	receipt := fmt.Sprintf(`{"version":%q,"file_sha256":{"tmt-colab":"%x"}}`, version, sha256.Sum256(raw))
	if err := os.WriteFile(filepath.Join(dir, "receipt.json"), []byte(receipt), 0600); err != nil {
		i.Fatal(err)
	}
	next := filepath.Join(i.lib, "next")
	if err := os.Symlink(filepath.Join("releases", version), next); err != nil {
		i.Fatal(err)
	}
	if err := os.Rename(next, filepath.Join(i.lib, "current")); err != nil {
		i.Fatal(err)
	}
}

func (i *install) run(program string, args ...string) (object, string, error) {
	i.Helper()
	// Not the test's context: the last stop runs in a cleanup, after it ended.
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Env = i.env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := clitest.Output(cmd)
	var value object
	if err == nil && args[len(args)-1] == "--json" && json.Unmarshal(out, &value) != nil {
		i.Fatalf("%v: %s", args, out)
	}
	return value, stderr.String(), err
}

func (i *install) must(program string, args ...string) object {
	i.Helper()
	value, stderr, err := i.run(program, args...)
	if err != nil {
		i.Fatalf("%v: %v %s", args, err, stderr)
	}
	return value
}

func (i *install) serve() {
	i.Helper()
	i.Cleanup(func() {
		if _, stderr, err := i.run(i.link, "stop", "--json"); err != nil {
			// The newest release may be the broken one. The first can always stop it.
			if _, stderr, err = i.run(filepath.Join(i.lib, "releases", "1.0.0", "tmt-colab"), "stop", "--json"); err != nil {
				i.Errorf("stop: %v %s", err, stderr)
			}
		}
	})
	if ready := i.must(i.link, "serve", "--background", "--json"); ready["background"] != true || ready["door"] != "attached" {
		i.Fatal(ready)
	}
}

func (i *install) file(name string) string {
	raw, err := os.ReadFile(filepath.Join(i.dir, name))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		i.Fatal(err)
	}
	return string(raw)
}

func (i *install) until(what string, ready func() bool) {
	i.Helper()
	for deadline := time.Now().Add(30 * time.Second); !ready(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			i.Fatalf("%s never happened; serves started: %q", what, i.file("lib/tmt-colab/served"))
		}
	}
}

func (i *install) served(versions ...string) func() bool {
	return func() bool {
		return i.file("lib/tmt-colab/served") == strings.Join(versions, "\n")+"\n"
	}
}

func (i *install) locked() {
	i.Helper()
	lock, err := colabstore.AcquireServeLock(i.data)
	if err == nil {
		lock.Close()
	}
	if !errors.Is(err, colabstore.ErrAlreadyServing) {
		i.Fatalf("the serve lost its lock: %v", err)
	}
}

// The check starts the new release, which asks Core for the data folder. While
// an upgrade runs, one such call can fail without anything wrong with the release.
func TestABackgroundServeMovesAfterACheckThatFailedOnce(t *testing.T) {
	t.Parallel()
	i := newInstall(t)
	i.release("1.0.0", true)
	i.serve()
	down := filepath.Join(i.dir, "core-down")
	if err := os.WriteFile(down, nil, 0600); err != nil {
		t.Fatal(err)
	}
	i.release("2.0.0", true)
	i.until("the failed check", func() bool { return i.file("core-asked") != "" })
	i.locked()
	if !i.served("1.0.0")() {
		t.Fatalf("replaced after a failed check: %q", i.file("lib/tmt-colab/served"))
	}
	if err := os.Remove(down); err != nil {
		t.Fatal(err)
	}
	i.until("the replacement", i.served("1.0.0", "2.0.0"))
	i.until("the new release's answer", func() bool {
		_, _, err := i.run(i.link, "page", "create", "--title", "After", "--no-open", "--json")
		return err == nil
	})
	i.locked()
}

func TestAReleaseThatCannotTakeOverLeavesTheServeWorking(t *testing.T) {
	t.Parallel()
	i := newInstall(t)
	i.release("1.0.0", true)
	i.serve()
	old := filepath.Join(i.lib, "releases", "1.0.0", "tmt-colab")
	i.release("2.0.0", false)
	const notice = "Colab 2.0.0 is installed, but 1.0.0 is still running. Run tmt colab stop, then tmt colab serve --background."
	space := func() object { return i.must(old, "spaces", "--json")["spaces"].([]any)[0].(object) }
	i.until("the notice", func() bool { return space()["warning"] != nil })
	if got := space(); got["warning"] != notice || got["running"] != true {
		t.Fatal(got)
	}
	// The serve writes this page itself, and its decoder is a child of its own release.
	id := i.must(old, "page", "create", "--title", "Still here", "--no-open", "--json")["pageId"].(string)
	if got := i.must(old, "open", id, "--json"); got["warning"] != notice || got["running"] != true {
		t.Fatal(got)
	}
	if _, stderr, err := i.run(old, "open", id, "--no-open"); err != nil || !strings.Contains(stderr, notice) {
		t.Fatal(stderr, err)
	}
	for _, mode := range []string{"--background", "--foreground"} {
		if _, stderr, err := i.run(old, "serve", mode, "--json"); err == nil || !strings.Contains(stderr, "COLAB_ALREADY_SERVING") || !strings.Contains(stderr, notice) {
			t.Fatal(mode, stderr, err)
		}
	}
	i.locked()
	if !i.served("1.0.0", "1.0.0", "1.0.0")() { // the two refused starts above
		t.Fatalf("replaced by a broken release: %q", i.file("lib/tmt-colab/served"))
	}
	// The next good release needs no help.
	i.release("3.0.0", true)
	i.until("the replacement", i.served("1.0.0", "1.0.0", "1.0.0", "3.0.0"))
	i.until("a quiet space", func() bool { got := space(); return got["running"] == true && got["warning"] == nil })
	if stopped := i.must(i.link, "stop", "--json"); stopped["state"] != "stopped" || stopped["door"] != "attached" {
		t.Fatal(stopped)
	}
}
