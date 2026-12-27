package ownerline

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// WorkerBundle names the folder that worker/build.sh made. WORKERD is the runtime.
const WorkerBundle = "TMT_COLAB_WORKER"

// Hosted runs the hosted service on the local runtime. It skips the test where
// the runtime is not named, so its cases count only where they ran.
func Hosted(t *testing.T) *Carrier {
	t.Helper()
	bundle := os.Getenv(WorkerBundle)
	if bundle == "" || os.Getenv("WORKERD") == "" {
		t.Skip("not run: it needs " + WorkerBundle + " and WORKERD")
	}
	script, err := filepath.Abs(filepath.Join(repository(t), "extensions/tmt-colab/qa/worker/serve.mjs"))
	must(t, err)
	node, err := exec.LookPath("node")
	must(t, err)
	home, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	cmd := exec.Command(node, script, bundle, filepath.Join(home, "worker"))
	cmd.Env = []string{"HOME=" + home, "TMT_HOME=" + filepath.Join(home, "data"), "PATH=", "WORKERD=" + os.Getenv("WORKERD")}
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	must(t, err)
	out, err := cmd.StdoutPipe()
	must(t, err)
	must(t, clitest.Start(cmd))
	t.Cleanup(func() {
		_ = in.Close() // it stops the runtime and ends
		done := make(chan error, 1)
		time.AfterFunc(0, func() { done <- cmd.Wait() })
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			t.Error("the runtime did not stop")
		}
	})
	lines := bufio.NewReader(out)
	started := func() shares.Workspace {
		t.Helper()
		line, err := lines.ReadString('\n')
		must(t, err)
		said := strings.Fields(line)
		if len(said) != 4 {
			t.Fatal("the runtime said", line)
		}
		number, err := strconv.ParseUint(said[2], 10, 64)
		must(t, err)
		return shares.Workspace{Name: "home", Address: said[0], Key: said[1], Registration: number, Hosted: true, Access: &shares.Access{Person: said[3], Name: "Robin"}}
	}
	c := &Carrier{Workspace: started()}
	again := func(how string) func() shares.Workspace {
		return func() shares.Workspace {
			t.Helper()
			_, err := io.WriteString(in, how+"\n")
			must(t, err)
			return started()
		}
	}
	c.Restart, c.UsedUp = again("restart"), again("used-up")
	return c
}

func repository(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	must(t, err)
	for ; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, "extensions/tmt-colab/worker")); err == nil {
			return dir
		}
	}
	t.Fatal("no repository")
	return ""
}
