//go:build rexlive

// This test starts its own Rex server, with its own socket, state,
// configuration and HOME. Run:
// go test -tags rexlive,nativecompat -run OpensInRex ./internal/adapters/workspace
package workspace

import (
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// rexTeam is a private Rex server beside the saved tmux workspace of a team.
type rexTeam struct {
	*restoreWorld
	claude             string // the program of every member
	start, stop, crash func()
	client             func(args ...string) []byte
	open               func(round, members, others string) openedTeam
}

func withRexTeam(t *testing.T, body func(t *testing.T, r rexTeam)) {
	rex, err := exec.LookPath("rex")
	if err != nil {
		t.Fatal("the rex command is needed for live tests")
	}
	withScaleTeamIn(t, shortWorld, func(t *testing.T, w *restoreWorld, team *scaleTeam) {
		// A socket path is short, so it is not under the world's root.
		short, err := os.MkdirTemp("", "tmt-rex-")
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
		// login(1), which starts the shell of a block that a person opens, sets
		// HOME to that of the account. ZDOTDIR keeps such a shell off the user's
		// own start files and history, and these bring HOME back.
		path := "PATH='" + w.paneEnv + "'; REX_SERVER='" + w.rex + "'; HOME='" + userHome + "'; HISTFILE=; export PATH REX_SERVER HOME HISTFILE; unset TMUX TMUX_PANE\n"
		for path, body := range map[string]string{filepath.Join(short, "init.lua"): "",
			filepath.Join(userHome, ".profile"): path, filepath.Join(userHome, ".zprofile"): path} {
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(rex, filepath.Join(w.wrapperDir, "rex")); err != nil {
			t.Fatal(err)
		}
		var server *exec.Cmd
		var ended chan struct{}
		startServer := func() {
			t.Helper()
			server = exec.Command(rex, "server", "run", "--listen", w.rex, "--state-dir", filepath.Join(short, "state"),
				"--config", filepath.Join(short, "init.lua"))
			server.Env = append(w.env(restoreRun{outside: true}), "TERM=xterm-256color", "ZDOTDIR="+userHome)
			if err := clitest.Start(server); err != nil {
				t.Fatal(err)
			}
			ended = make(chan struct{})
			go func(server *exec.Cmd, ended chan struct{}) { _ = server.Wait(); close(ended) }(server, ended)
			w.waitFor(10*time.Second, "the Rex server", func() bool {
				connection, err := net.Dial("unix", socket)
				if err == nil {
					_ = connection.Close()
				}
				return err == nil
			})
		}
		stopServer := func() {
			_ = server.Process.Signal(os.Interrupt)
			select {
			case <-ended:
			case <-time.After(10 * time.Second):
				_ = server.Process.Kill()
				<-ended
				t.Error("the private Rex server did not stop by itself")
			}
		}
		startServer()
		defer func() {
			stopServer()
			w.stop() // Still up when the test ended early.
			team.quiet()
		}()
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
			if opened.From.Host == "rex" {
				want[members] = len(opened.Panes) // It holds what Rex has now.
				if want[members] < scaleMembers {
					t.Fatalf("the workspace that Rex saved holds %d panes", want[members])
				}
			}
			if fmt.Sprint(counts) != fmt.Sprint(want) {
				shown := 0
				for _, pane := range opened.Panes {
					if pane.Status == "unconfirmed" || pane.Status == "failed" {
						block := rexBlock(pane.Native)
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
		body(t, rexTeam{restoreWorld: w, claude: filepath.Join(w.wrapperDir, "claude"), start: startServer, stop: stopServer,
			crash: func() { _ = server.Process.Kill(); <-ended }, client: client, open: open})
	})
}

func TestWorkspaceSavedInTmuxOpensInRex(t *testing.T) {
	withRexTeam(t, func(t *testing.T, r rexTeam) {
		if err := os.Rename(r.claude, r.claude+".off"); err != nil {
			t.Fatal(err)
		}
		var refused openedTeam
		began := time.Now()
		res := r.runJSON(restoreRun{outside: true, limit: 60 * time.Second}, &refused, "workspace", "restore", "--host", "rex")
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
		if err := os.Rename(r.claude+".off", r.claude); err != nil {
			t.Fatal(err)
		}
		// Their panes are open with the reason in them, so the person closes
		// those sessions and asks again.
		for _, session := range scaleSessions {
			r.client("kill", session.name)
		}
		r.open("first", "started", "opened")
		second := r.open("second", "skipped", "skipped")
		if second.From.Host != "rex" {
			t.Fatalf("Rex did not save its members: the second open is of %+v", second.From)
		}

		// Rex starts the shell of a block that a person opens in another way than
		// that of a block TMT opened: through login on macOS.
		block := regexp.MustCompile(`block:[0-9a-f-]+`)
		r.client("new", "by-hand", "--cwd", r.root)
		hand := string(block.Find(r.client("block", "ls", "-s", "by-hand", "--json")))
		if hand == "" {
			t.Fatal("the block opened by hand has no ID")
		}
		enter := func(line string) {
			r.client("send", "-b", hand, line)
			r.client("send-key", "-b", hand, "enter")
		}
		// The user's own agent must never start here.
		finds := filepath.Join(r.root, "by-hand-finds")
		enter(`printf '%s|%s' "$HOME" "$(command -v claude)" > ` + core.CommandWord(finds+".new") + " && mv " + core.CommandWord(finds+".new") + " " + core.CommandWord(finds))
		r.waitFor(10*time.Second, "the block opened by hand to show what it finds", func() bool { _, err := os.Stat(finds); return err == nil })
		if got, err := os.ReadFile(finds); err != nil || string(got) != filepath.Join(r.root, "home")+"|"+r.claude {
			t.Fatalf("the block opened by hand finds %q (%v), not the stand-in", got, err)
		}
		enter(core.CommandWord(r.rt.executable) + " run --save by-hand claude")
		r.waitFor(20*time.Second, "the saved conversation of the member started by hand", func() bool {
			return strings.Contains(string(r.run(restoreRun{outside: true}, "workspace", "show", "--socket", strings.TrimPrefix(r.rex, "unix://")).Stdout), `resume remembered session ("by-hand")`)
		})

		// A restart ends every agent and keeps every pane. One plain restore
		// brings all of them back, each where it was.
		places := memberPlaces(t, r.restoreWorld)
		r.stop()
		r.start()
		var back openedTeam
		began = time.Now()
		res = r.runJSON(restoreRun{outside: true, limit: 60 * time.Second}, &back, "workspace", "restore")
		t.Logf("the restore after a Rex restart took %s", time.Since(began).Round(time.Millisecond))
		started := 0
		for _, pane := range back.Panes {
			if pane.Status == "started" {
				started++
				if pane.Message != "resumed in its own pane" {
					t.Errorf("%s: %s", pane.Name, pane.Message)
				}
			} else if pane.Status == "failed" && !t.Failed() {
				t.Errorf("%s's pane:\n%s", pane.Name, r.client("capture", "-b", rexBlock(pane.Native), "--trim"))
			}
		}
		if res.ExitCode != 0 || back.From.Host != "rex" || started != scaleMembers+1 {
			t.Fatalf("restore after a restart: exit %d, %d started: %s%s", res.ExitCode, started, res.Stdout, res.Stderr)
		}
		if got := memberPlaces(t, r.restoreWorld); !maps.Equal(got, places) {
			t.Fatalf("members are in %v, and were in %v", got, places)
		}

		out := r.client("ls", "--json")
		var listed any
		if json.Unmarshal(out, &listed) != nil {
			t.Fatalf("sessions = %s", out)
		}
		t.Logf("Rex sessions: %s", out)
	})
}

// A block where somebody typed is left alone, and an agent that outlived
// Rex is not started a second time.
func TestWorkspaceOpensInRexAfterACrashBesideWhatIsInUse(t *testing.T) {
	withRexTeam(t, func(t *testing.T, r rexTeam) {
		r.open("first", "started", "opened")
		places := memberPlaces(t, r.restoreWorld)
		typed := slices.Sorted(maps.Keys(places))[:2]
		if err := os.WriteFile(r.claude+".deaf", nil, 0600); err != nil {
			t.Fatal(err)
		}
		// Rex kills what is left when it stops, so only its own crash leaves one.
		r.crash()
		r.waitFor(10*time.Second, "an agent to outlive Rex", func() bool {
			claimed, _ := filepath.Glob(r.claude + ".deaf-*")
			return len(claimed) == 1
		})
		claimed, err := filepath.Glob(r.claude + ".deaf-*")
		if err != nil || len(claimed) != 1 {
			t.Fatalf("agents that ignored the end of Rex: %v, %v", claimed, err)
		}
		pid, err := strconv.Atoi(strings.TrimPrefix(claimed[0], r.claude+".deaf-"))
		if err != nil {
			t.Fatal(err)
		}
		survivor, err := os.FindProcess(pid)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = survivor.Kill() }()
		r.start()
		time.Sleep(6 * time.Second) // What a shell reads in its first four seconds counts as its own.
		for _, name := range typed {
			r.client("send", "-b", rexBlock(places[name]), "half a line")
		}
		var third openedTeam
		res := r.runJSON(restoreRun{outside: true, limit: 90 * time.Second}, &third, "workspace", "restore")
		alive := 0
		for _, pane := range third.Panes {
			switch {
			case pane.Status == "skipped": // a plain pane
			case pane.Status != "started":
				alive++
				shown := pane.Message
				if pane.Native != "" {
					shown += string(r.client("capture", "-b", rexBlock(pane.Native), "--trim"))
				}
				t.Logf("%s is %s in %q: %s", pane.Name, pane.Status, pane.Native, shown)
				if !strings.Contains(shown, strconv.Itoa(pid)) {
					t.Errorf("%s: the answer does not name process %d", pane.Name, pid)
				}
			case slices.Contains(typed, pane.Name) == (pane.Native == places[pane.Name]):
				t.Errorf("%s, typed %v: %s, was in %s and is in %s", pane.Name, typed, pane.Message, places[pane.Name], pane.Native)
			}
		}
		if alive != 1 || res.ExitCode != 1 {
			t.Fatalf("exit %d, %d members not started, want the one whose agent still runs: %s", res.ExitCode, alive, res.Stdout)
		}
		if seen, err := (runtime.Observer{Process: process.Runner{}}).Observe(r.ctx, pid); err != nil || seen.State != runtime.Alive {
			t.Fatalf("the agent that still ran was ended: %v, %v", seen, err)
		}
		for _, name := range typed {
			if screen := r.client("capture", "-b", rexBlock(places[name]), "--trim"); !strings.Contains(string(screen), "half a line") || strings.Contains(string(screen), "resume") {
				t.Errorf("the block with typed text changed:\n%s", screen)
			}
		}
	})
}

// Start files take as long as they like, and some ask the terminal a question.
func TestWorkspaceOpensInRexInShellsWithSlowStartFiles(t *testing.T) {
	withRexTeam(t, func(t *testing.T, r rexTeam) {
		r.open("first", "started", "opened")
		places := memberPlaces(t, r.restoreWorld)
		r.stop()
		userHome := filepath.Join(r.root, "home")
		script := `if [[ -o interactive ]]; then
  n=$(( 16#${REX_BLOCK[-2,-1]} )); d=(2 3 3 6); d=$d[$(( n % 4 + 1 ))]; ask=$(( n / 4 % 2 ))
  typeset -F 2 SECONDS; sleep $d; asked=$SECONDS
  if (( ask )); then printf '\e[6n'; IFS= read -rs -t 2 -d R answer; fi
  print -r -- "$REX_BLOCK $d $ask $asked $SECONDS ${#answer}" >> "$HOME/started-shells"
fi
`
		if err := os.WriteFile(filepath.Join(userHome, ".zshrc"), []byte(script), 0600); err != nil {
			t.Fatal(err)
		}
		r.start()
		var back openedTeam
		began := time.Now()
		res := r.runJSON(restoreRun{outside: true, limit: 60 * time.Second}, &back, "workspace", "restore")
		t.Logf("the restore took %s, exit %d", time.Since(began).Round(time.Millisecond), res.ExitCode)
		raw, err := os.ReadFile(filepath.Join(userHome, "started-shells"))
		if err != nil {
			t.Fatal(err)
		}
		kinds := map[string]string{}
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			block, kind, _ := strings.Cut(line, " ")
			kinds[block] = kind
		}
		seen := 0
		for _, pane := range back.Panes {
			was := places[pane.Name]
			if was == "" {
				continue
			}
			seen++
			// Nobody can tell the first read of a slower shell from a person's text.
			kind := kinds[rexBlock(was)]
			t.Logf("start files %q: own pane %t", kind, was == pane.Native)
			if own := kind[0] != '6'; pane.Status != "started" || (was == pane.Native) != own {
				t.Errorf("seconds and question %q: own pane %t, %s, %s", kind, was == pane.Native, pane.Status, pane.Message)
			}
		}
		if seen != scaleMembers || res.ExitCode != 0 {
			t.Fatalf("exit %d, %d members: %s", res.ExitCode, seen, res.Stdout)
		}
	})
}

// memberPlaces is the pane of every member that runs.
func memberPlaces(t *testing.T, w *restoreWorld) map[string]string {
	t.Helper()
	var listed struct {
		Identities []struct {
			Name, Presence string
			Pane           *string
		}
	}
	res := w.runJSON(restoreRun{outside: true}, &listed, "ls")
	places := make(map[string]string)
	for _, row := range listed.Identities {
		if row.Pane != nil {
			places[row.Name] = *row.Pane
		}
	}
	if len(places) < scaleMembers {
		t.Fatalf("%d members have a pane: %s", len(places), res.Stdout)
	}
	return places
}

func rexBlock(pane string) string {
	id := pane[4:]
	return "block:" + id[:8] + "-" + id[8:12] + "-" + id[12:16] + "-" + id[16:20] + "-" + id[20:]
}
