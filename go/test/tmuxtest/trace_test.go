package tmuxtest_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestTraceCommandsNamesEachCall(t *testing.T) {
	trace := "-u -S /private/tmp/x/s list-panes -a -f #{==:#{pane_id},%1} -F fmt\n" +
		"-u -S /private/tmp/x/s display-message -p -t %1 #{pane_id}\n" +
		"\n" +
		"-u -f /dev/null -S /private/tmp/x/s show-options -s -v @tmt_server_id\n" +
		"-u -S /private/tmp/x/s if-shell -F -t %1 #{pane_in_mode} display-message -p -t %1 tmt-pane-in-mode 'send-keys' '-t' '%1' 'Enter'\n" +
		"-u -S /private/tmp/x/s if-shell -F #{==:a,a} set-option -p @x y\n" +
		"-V\n"
	want := []string{"list-panes", "display-message", "show-options", "send-keys", "if-shell"}
	if got := tmuxtest.TraceCommands([]byte(trace)); !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
	if got := tmuxtest.TraceCommands(nil); len(got) != 0 {
		t.Fatalf("an empty trace named %q", got)
	}
}

// The wrapper never starts tmux here: its real program is a script that
// records that it ran.
func TestTraceWrapperRecordsPrivateCallsAndRefusesTheHost(t *testing.T) {
	dir := t.TempDir()
	ran := filepath.Join(dir, "ran")
	real := filepath.Join(dir, "real")
	if err := os.WriteFile(real, []byte("#!/bin/sh\nprintf 'x' >> '"+ran+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	trace := tmuxtest.TraceWrapperFor(t, dir, real)
	private := filepath.Join(dir, "s")
	call := func(tmux string, args ...string) int {
		t.Helper()
		cmd := exec.Command(filepath.Join(dir, "tmux"), args...)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + dir,
			"TMT_HOME=" + filepath.Join(dir, "native"), "TMT_GO_HOME=" + filepath.Join(dir, "go")}
		if tmux != "" {
			cmd.Env = append(cmd.Env, "TMUX="+tmux)
		}
		if err := clitest.Run(cmd); err != nil {
			exit, ok := err.(*exec.ExitError)
			if !ok {
				t.Fatal(err)
			}
			return exit.ExitCode()
		}
		return 0
	}
	// A TMUX naming the host socket cannot be tried here: clitest refuses to
	// launch such a process at all, before the wrapper would.
	for _, refused := range []struct {
		name, tmux string
		args       []string
	}{
		{"bare", "", []string{"list-panes", "-a"}},
		{"label", private + ",1,0", []string{"-L", "other", "list-panes"}},
		{"joined label", private + ",1,0", []string{"-Lother", "list-panes"}},
		{"host socket argument", "", []string{"-S", tmuxtest.HostDefaultSocket(), "list-panes"}},
	} {
		if status := call(refused.tmux, refused.args...); status != 97 {
			t.Fatalf("%s: status %d, want 97", refused.name, status)
		}
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("a refused call reached the real tmux")
	}
	if data, _ := os.ReadFile(trace); len(data) != 0 {
		t.Fatalf("a refused call was traced: %q", data)
	}
	if status := call("", "-u", "-S", private, "list-panes", "-a"); status != 0 {
		t.Fatalf("private -S call: status %d", status)
	}
	if status := call(private+",1,0", "display-message", "-p", "two\nlines"); status != 0 {
		t.Fatalf("private TMUX call: status %d", status)
	}
	data, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), "-u -S "+private+" list-panes -a\ndisplay-message -p two lines\n"; got != want {
		t.Fatalf("trace = %q, want %q", got, want)
	}
	if got, _ := os.ReadFile(ran); strings.Count(string(got), "x") != 2 {
		t.Fatalf("the real tmux ran %q times, want 2", got)
	}
}
