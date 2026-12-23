//go:build rexlive

// This test starts its own Rex server, with its own socket, state,
// configuration and HOME. Run:
// go test -tags rexlive,nativecompat -run OpensInRex ./internal/adapters/workspace
package workspace

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestWorkspaceSavedInTmuxOpensInRex(t *testing.T) {
	rex, err := exec.LookPath("rex")
	if err != nil {
		t.Fatal("the rex command is needed for live tests")
	}
	withScaleTeamIn(t, shortWorld, func(t *testing.T, w *restoreWorld, team *scaleTeam) {
		// A socket path is short, so it is not under the world's root.
		short, err := os.MkdirTemp("/tmp", "tmt-rex-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(short) })
		userHome, socket := filepath.Join(w.root, "home"), filepath.Join(short, "s.sock")
		w.rex = "unix://" + socket
		if os.Getenv("REX_SERVER") == w.rex {
			t.Fatal("refusing the inherited Rex server")
		}
		// Rex runs the login shell of the account, whichever that is. A server
		// run in the foreground does not name itself in its panes, and TMT would
		// then look for the user's own server.
		path := "PATH='" + w.paneEnv + "'; REX_SERVER='" + w.rex + "'; export PATH REX_SERVER; unset TMUX TMUX_PANE\n"
		for path, body := range map[string]string{filepath.Join(short, "init.lua"): "",
			filepath.Join(userHome, ".profile"): path, filepath.Join(userHome, ".zprofile"): path} {
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(rex, filepath.Join(w.wrapperDir, "rex")); err != nil {
			t.Fatal(err)
		}
		server := exec.Command(rex, "server", "run", "--listen", w.rex, "--state-dir", filepath.Join(short, "state"),
			"--config", filepath.Join(short, "init.lua"))
		server.Env = append(w.env(restoreRun{outside: true}), "TERM=xterm-256color")
		if err := clitest.Start(server); err != nil {
			t.Fatal(err)
		}
		ended := make(chan struct{})
		go func() { _ = server.Wait(); close(ended) }()
		defer func() {
			_ = server.Process.Signal(os.Interrupt)
			select {
			case <-ended:
			case <-time.After(10 * time.Second):
				_ = server.Process.Kill()
				<-ended
				t.Error("the private Rex server did not stop by itself")
			}
			w.stop() // Still up when the test ended early.
			team.quiet()
		}()
		w.waitFor(10*time.Second, "the Rex server", func() bool { _, err := os.Stat(socket); return err == nil })
		client := func(args ...string) []byte {
			t.Helper()
			res, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: rex, Dir: w.root, Env: w.env(restoreRun{outside: true}),
				Args: append([]string{"--autostart=false", "--server", w.rex}, args...), Timeout: 10 * time.Second, MaxOut: 4 << 20})
			if err != nil || res.ExitCode != 0 {
				t.Fatalf("rex %v: exit %d, %v: %s%s", args, res.ExitCode, err, res.Stdout, res.Stderr)
			}
			return res.Stdout
		}
		// A pane without the guard would let TMT search the host's tmux server
		// for its caller and bind the pane this test was started from. So one
		// pane shows its environment before any member opens in one.
		seen := filepath.Join(w.root, "rex-pane-environment") // The tmux half has its own.
		client("new", "guard", "--cwd", w.root, "--", "/bin/sh", "-c",
			`printf '%s|%s|%s|%s' "$`+invoke.TmuxGuardEnv+`" "$TMUX_TMPDIR" "${TMUX-none}" "${TMUX_PANE-none}" > '`+seen+`.new' && mv '`+seen+`.new' '`+seen+`'`)
		w.waitFor(10*time.Second, "a pane to show its environment", func() bool { _, err := os.Stat(seen); return err == nil })
		want := os.Getenv(invoke.TmuxGuardEnv) + "|" + os.Getenv("TMUX_TMPDIR") + "|none|none"
		if got, err := os.ReadFile(seen); err != nil || strings.HasPrefix(want, "|") || string(got) != want {
			t.Fatalf("a Rex pane could reach the host's tmux server: %q, want %q (%v)", got, want, err)
		}
		w.requireOK(w.run(restoreRun{outside: true}, "driver", "install", w.rt.executable, "--yes"), "approve the Rex driver")

		team.crash()
		open := func(round string, members, others string) openedTeam {
			t.Helper()
			var opened openedTeam
			began := time.Now()
			res := w.runJSON(restoreRun{outside: true, limit: 60 * time.Second}, &opened, "workspace", "restore", "--host", "rex")
			t.Logf("%s open took %s", round, time.Since(began).Round(time.Millisecond))
			counts := map[string]int{}
			for _, pane := range opened.Panes {
				counts[pane.Status]++
			}
			want := map[string]int{members: scaleMembers}
			if others == members {
				want[members] = scalePanes
			} else {
				want["relaunched"], want[others] = 1, scalePanes-scaleMembers-1
			}
			if fmt.Sprint(counts) != fmt.Sprint(want) {
				shown := 0
				for _, pane := range opened.Panes {
					if pane.Status == "unconfirmed" || pane.Status == "failed" {
						block := pane.Native[4:]
						block = "block:" + block[:8] + "-" + block[8:12] + "-" + block[12:16] + "-" + block[16:20] + "-" + block[20:]
						shown++
						t.Logf("%s's pane:\n%s", pane.Name, client("capture", "-b", block, "--trim"))
						if shown == 3 {
							break
						}
					}
				}
				t.Fatalf("%s open = %v, want %v: %s", round, counts, want, res.Stdout)
			}
			w.requireOK(res, round+" open")
			return opened
		}
		claude := filepath.Join(w.wrapperDir, "claude")
		if err := os.Rename(claude, claude+".off"); err != nil {
			t.Fatal(err)
		}
		var refused openedTeam
		began := time.Now()
		res := w.runJSON(restoreRun{outside: true, limit: 60 * time.Second}, &refused, "workspace", "restore", "--host", "rex")
		failed := 0
		for _, pane := range refused.Panes {
			if pane.Status == "failed" {
				failed++
			}
		}
		if res.ExitCode != 1 || refused.Status != "partial" || failed != scaleMembers {
			t.Fatalf("open without the provider = exit %d, %s, %d failed: %s", res.ExitCode, refused.Status, failed, res.Stdout)
		}
		t.Logf("%d failed starts were known after %s", failed, time.Since(began).Round(time.Millisecond))
		if err := os.Rename(claude+".off", claude); err != nil {
			t.Fatal(err)
		}
		// Their panes are open with the reason in them, so the person closes
		// those sessions and asks again.
		for _, session := range scaleSessions {
			client("kill", session.name)
		}
		open("first", "started", "opened")
		open("second", "skipped", "skipped")

		out := client("ls", "--json")
		var listed any
		if json.Unmarshal(out, &listed) != nil {
			t.Fatalf("sessions = %s", out)
		}
		t.Logf("Rex sessions: %s", out)
	})
}
