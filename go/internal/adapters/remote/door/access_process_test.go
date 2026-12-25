package door

import (
	"bufio"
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

func TestRemoteChoiceIsRecordedOrRefused(t *testing.T) {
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
	environment := []string{"HOME=" + root, "TMT_EXECUTABLE=" + filepath.Join(root, "core"), "TMT_HOME=" + filepath.Join(root, "home"), "PATH=" + root, "NO_COLOR=1"}
	answer := func(line string) string {
		t.Helper()
		master, slave, err := sys.OpenPTY(120, 20)
		if err != nil {
			t.Fatal(err)
		}
		defer master.Close()
		defer slave.Close()
		c := exec.CommandContext(ctx, exe, "on")
		c.Env = environment
		var out bytes.Buffer
		c.Stdin, c.Stdout, c.Stderr = slave, &out, slave
		// The question takes only an answer that is typed after it.
		answered := make(chan error, 1)
		go func() {
			question, err := bufio.NewReader(master).ReadString(']')
			if err == nil && strings.HasSuffix(question, "[y/N]") {
				_, err = master.WriteString(line + "\n")
			}
			answered <- err
		}()
		if err := clitest.Run(c); err != nil {
			t.Fatalf("on: %v %s", err, out.String())
		}
		if err := <-answered; err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	// Off is reported only when it is recorded.
	if err := remotestore.SetAccess(state, true); err != nil {
		t.Fatal(err)
	}
	release := holdSettings(t, state)
	off := exec.CommandContext(ctx, exe, "off")
	off.Env = environment
	var said bytes.Buffer
	off.Stdout, off.Stderr = &said, &said
	if err := clitest.Run(off); err == nil || !strings.Contains(said.String(), "busy") || strings.Contains(said.String(), "Remote is off") {
		t.Fatalf("off with busy settings: %v %s", err, said.String())
	}
	release()
	if err := remotestore.CheckAccess(state); err != nil {
		t.Fatalf("a failed off changed the choice: %v", err)
	}
	if err := remotestore.SetAccess(state, false); err != nil {
		t.Fatal(err)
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
