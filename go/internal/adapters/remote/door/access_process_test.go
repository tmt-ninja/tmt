package door

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// The peer answers only where the state is. No real Core or tmux.
const storageRootFixture = `#!/bin/sh
/bin/cat >/dev/null
printf '{"dataRoot":"%s/state"}' "$HOME"
`

func TestRemoteTurnsOnOnlyAfterAnAnswerInATerminal(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	root := t.TempDir()
	exe := filepath.Join(root, "tmt-remote")
	if b, err := clitest.FixtureBuild(ctx, "-o", exe, "../../../../cmd/tmt-remote").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, b)
	}
	if err := os.WriteFile(filepath.Join(root, "core"), []byte(storageRootFixture), 0700); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(root, "state")
	settings := filepath.Join(state, "remote", "settings.json")
	if err := remotestore.SetAccess(state, false); err != nil {
		t.Fatal(err)
	}
	answer := func(line string) string {
		t.Helper()
		master, slave, err := sys.OpenPTY(120, 20)
		if err != nil {
			t.Fatal(err)
		}
		defer master.Close()
		defer slave.Close()
		c := exec.CommandContext(ctx, exe, "on")
		c.Env = []string{"HOME=" + root, "TMT_EXECUTABLE=" + filepath.Join(root, "core"), "TMT_HOME=" + filepath.Join(root, "home"), "PATH=" + root, "NO_COLOR=1"}
		var out bytes.Buffer
		c.Stdin, c.Stdout, c.Stderr = slave, &out, slave
		if _, err := master.WriteString(line + "\n"); err != nil {
			t.Fatal(err)
		}
		if err := clitest.Run(c); err != nil {
			t.Fatalf("on: %v %s", err, out.String())
		}
		return out.String()
	}
	for _, line := range []string{"", "n", "sure"} {
		if got := answer(line); !strings.Contains(got, "stays off") || !remoteRefusal(remotestore.CheckAccess(state), remotestore.AccessOff) {
			t.Fatalf("answer %q = %s", line, got)
		}
	}
	if got := answer("y"); !strings.Contains(got, "nothing was started") || remotestore.CheckAccess(state) != nil {
		t.Fatalf("answer y = %s", got)
	}
	if err := os.WriteFile(settings, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := answer("yes"); !strings.Contains(got, "Remote is on") || remotestore.CheckAccess(state) != nil {
		t.Fatalf("repair = %s", got)
	}
}
