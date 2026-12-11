package tmuxtest_test

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

const orphanChildEnv = "TMT_GO_TMUXTEST_ORPHAN_CHILD"

// A test binary killed before t.Cleanup (a go test -timeout or a SIGKILL)
// must not leave its private tmux server running as an orphan.
func TestKilledTestProcessLeavesNoTmuxServer(t *testing.T) {
	if os.Getenv(orphanChildEnv) == "1" {
		s := tmuxtest.Start(t)
		os.Stdout.WriteString("SOCKET=" + s.Socket + "\n")
		select {} // killed by the parent
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	home := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestKilledTestProcessLeavesNoTmuxServer$", "-test.count=1")
	cmd.Env = []string{
		"PATH=" + clitest.ToolPath,
		"HOME=" + home,
		"TMT_GO_HOME=" + filepath.Join(home, "tmt-go"),
		"TMPDIR=" + os.TempDir(),
		orphanChildEnv + "=1",
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := clitest.Start(cmd); err != nil {
		t.Fatal(err)
	}
	socket := ""
	lines := bufio.NewScanner(out)
	for socket == "" && lines.Scan() {
		socket, _ = strings.CutPrefix(lines.Text(), "SOCKET=")
	}
	if socket == "" {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal("child did not report its socket")
	}
	probe := tmuxtest.Existing(t, socket)
	alive := probe.Alive
	if !alive() {
		t.Fatal("child server was not running before the kill")
	}
	if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	deadline := time.Now().Add(15 * time.Second)
	for alive() {
		if time.Now().After(deadline) {
			// Leave nothing behind even when the watchdog failed.
			probe.Run("kill-server")
			t.Fatalf("private server %s outlived its killed test process", socket)
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = os.RemoveAll(filepath.Dir(socket))
}
