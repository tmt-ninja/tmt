//go:build darwin || linux

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// liveAPIWorld is CLI-30 batch 2's live host: each runtime gets its own
// private tmux server (tmuxtest: an asserted private -S socket, no inherited
// TMUX, ended by its own cleanup) with one shell pane named as a member, and
// its own state root. API calls run outside the pane, as an extension does.
type liveAPIWorld struct {
	t        *testing.T
	ctx      context.Context
	rt       apiRuntime
	root     string
	sandbox  string
	server   *tmuxtest.Server
	pane     string
	inPane   []string
	outside  []string
	memberID string
}

// forEachLiveAPIRuntimeBinaries builds the private Go Core once and runs
// test for it and, with TMT_GO_PARITY_NATIVE, for native.
func forEachLiveAPIRuntimeBinaries(t *testing.T, test func(t *testing.T, rt apiRuntime)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	t.Cleanup(cancel)
	core := filepath.Join(t.TempDir(), flavor.Binary)
	args := []string{"-o", core}
	if flavor.NativeCompatible {
		args = append(args, "-tags", "nativecompat")
	}
	if body, err := clitest.FixtureBuild(ctx, append(args, "../../../cmd/tmt-go")...).CombinedOutput(); err != nil {
		t.Fatalf("build private Core: %v\n%s", err, body)
	}
	for _, rt := range []apiRuntime{
		{"go", core, flavor.EnvHome, home.DatabaseName},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME", "tmt.db"},
	} {
		t.Run(rt.name, func(t *testing.T) {
			if rt.executable == "" {
				t.Skip("set TMT_GO_PARITY_NATIVE to a rebuilt native tmt")
			}
			test(t, rt)
		})
	}
}

func forEachLiveAPIRuntime(t *testing.T, test func(t *testing.T, w *liveAPIWorld)) {
	t.Helper()
	forEachLiveAPIRuntimeBinaries(t, func(t *testing.T, rt apiRuntime) {
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
		t.Cleanup(cancel)
		// Terminal sockets sit at <root>/pty/term_<32 hex>.sock, so the
		// sandbox is short (unix socket paths are length-limited); tmux
		// and process cwds report physical paths.
		short, err := os.MkdirTemp("/tmp", "tmtapi-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(short) })
		sandbox, err := filepath.EvalSymlinks(short)
		if err != nil {
			t.Fatal(err)
		}
		root := filepath.Join(sandbox, "state")
		homeDir := filepath.Join(sandbox, "home")
		if err := os.Mkdir(homeDir, 0o700); err != nil {
			t.Fatal(err)
		}
		server := tmuxtest.Start(t)
		paneEnv, err := providerblock.Guard(tmuxtest.SystemPath)
		if err != nil {
			t.Fatal(err)
		}
		server.Run("new-session", "-d", "-s", "live", "-c", sandbox, "-e", "PATH="+paneEnv)
		pane := strings.TrimSpace(server.Run("display-message", "-p", "-t", "live:0.0", "#{pane_id}"))
		serverPID := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))
		if socket := strings.TrimSpace(server.Run("display-message", "-p", "#{socket_path}")); socket != server.Socket {
			t.Fatalf("private server socket %q, want %q", socket, server.Socket)
		}
		session := strings.TrimPrefix(strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{session_id}")), "$")
		outside := append(tmuxtest.GuardEnv(), "HOME="+homeDir, "XDG_CONFIG_HOME="+filepath.Join(sandbox, "config"),
			rt.homeKey+"="+root, "PATH="+clitest.ToolPath, "SHELL=/bin/sh", "TMT_AGENT=1")
		w := &liveAPIWorld{t: t, ctx: ctx, rt: rt, root: root, sandbox: sandbox, server: server, pane: pane,
			outside: outside, inPane: append(slices.Clone(outside), "TMUX="+server.Socket+","+serverPID+","+session, "TMUX_PANE="+pane)}
		var bound struct{ ID string }
		res := w.run(w.inPane, nil, "name", "Peer", "--json")
		if res.ExitCode != 0 || json.Unmarshal(res.Stdout, &bound) != nil || bound.ID == "" {
			t.Fatalf("name Peer = %d %s %s", res.ExitCode, res.Stdout, res.Stderr)
		}
		w.memberID = bound.ID
		test(t, w)
	})
}

func (w *liveAPIWorld) run(env []string, stdin []byte, args ...string) ports.Bounded {
	w.t.Helper()
	res, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: w.rt.executable, Args: args, Dir: w.sandbox,
		Env: env, Stdin: stdin, Timeout: 20 * time.Second, MaxOut: 4 << 20})
	if err != nil {
		w.t.Fatalf("%v: %v", args, err)
	}
	return res
}

// api sends one envelope from outside the pane and returns its exit code
// and stdout, with stderr required empty on success.
func (w *liveAPIWorld) api(operation, input string) (int, string) {
	w.t.Helper()
	res := w.run(w.outside, []byte(`{"version":1,"operation":"`+operation+`","input":`+input+`}`), "api")
	return res.ExitCode, strings.TrimSpace(string(res.Stdout)) + "|" + string(res.Stderr)
}

// closeAll force-closes every terminal the member still lists, so no
// supervisor outlives its runtime's subtest.
func (w *liveAPIWorld) closeAll() {
	w.t.Helper()
	// t.Context is cancelled before cleanups run; this cleanup is bounded on
	// its own.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(w.ctx), 30*time.Second)
	defer cancel()
	w.ctx = ctx
	_, answer := w.api("terminal.list", `{"identityId":"`+w.memberID+`"}`)
	for _, id := range liveTerminalID.FindAllString(answer, -1) {
		w.api("terminal.close", `{"terminalId":"`+id+`","force":true}`)
	}
}

var liveTerminalID = regexp.MustCompile(`term_[0-9a-f]{32}`)

// TestAPIMemberTerminalsMatchNativeBytes is CLI-30 batch 2, slice 2: a live
// tmux member's extra terminals through terminal.list (single and batch),
// terminal.open, terminal.stream and terminal.close, in order on one world.
// Only ids, the state root, process ids and start tokens, and times are
// normalized.
func TestAPIMemberTerminalsMatchNativeBytes(t *testing.T) {
	unknown := randomUUID(t)
	clock := regexp.MustCompile(`("[a-zA-Z]*(Ms|At)"):\d+`)
	pid := regexp.MustCompile(`"pid":\d+`)
	start := regexp.MustCompile(`"start":"[^"]*"`)
	answers := map[string][]string{}
	forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
		t.Cleanup(w.closeAll)
		var terminals []string
		normalize := func(text string) string {
			for _, id := range liveTerminalID.FindAllString(text, -1) {
				if !slices.Contains(terminals, id) {
					terminals = append(terminals, id)
				}
			}
			for i, id := range terminals {
				text = strings.ReplaceAll(text, id, fmt.Sprintf("<terminal-%d>", i+1))
			}
			text = strings.NewReplacer(w.root, "<root>", w.sandbox, "<sandbox>", w.memberID, "<member>",
				unknown, "<id>").Replace(text)
			text = start.ReplaceAllString(pid.ReplaceAllString(text, `"pid":0`), `"start":"<start>"`)
			return clock.ReplaceAllString(text, `$1:0`)
		}
		member := `{"identityId":"` + w.memberID + `"}`
		var got []string
		call := func(operation, input string) string {
			status, answer := w.api(operation, input)
			line := fmt.Sprintf("%s %s -> %d %s", operation, normalize(input), status, normalize(answer))
			got = append(got, line)
			return answer
		}
		call("terminal.list", member)
		opened := call("terminal.open", member)
		first := liveTerminalID.FindString(opened)
		if first == "" {
			t.Fatalf("%s terminal.open answered no terminal: %s", w.rt.name, opened)
		}
		call("terminal.list", member)
		call("terminal.list", `{"identityIds":["`+unknown+`","`+w.memberID+`"]}`)
		call("terminal.stream", member)
		call("terminal.open", `{"identityId":"`+unknown+`"}`)
		call("terminal.close", `{"terminalId":"`+first+`"}`)
		call("terminal.close", `{"terminalId":"`+first+`"}`)
		call("terminal.list", member)
		call("terminal.close", `{"terminalId":"term_`+strings.Repeat("0", 32)+`","force":true}`)
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	native, ok := answers["native"]
	if !ok {
		return
	}
	for i, goAnswer := range answers["go"] {
		if goAnswer != native[i] {
			t.Errorf("live terminal answer differs\n    go: %s\nnative: %s", goAnswer, native[i])
		}
	}
}

// TestAPIMemberTerminalCommandsMatchNativeBytes is CLI-30 batch 2, slice 3,
// for what one `tmt api` envelope reaches: terminal.run in a member's open
// terminal (after its shell is idle), terminal.command.target, the framed
// session terminal.command.run and keep require, terminal.saved.* misses,
// and terminal.resume and terminal.relaunch on a tmux member. Only ids, the
// state root, process tokens and times are normalized.
func TestAPIMemberTerminalCommandsMatchNativeBytes(t *testing.T) {
	unknown := randomUUID(t)
	clock := regexp.MustCompile(`("[a-zA-Z]*(Ms|At)"):\d+`)
	incarnation := regexp.MustCompile(`"paneIncarnation":"[^"]*"`)
	bindingID := regexp.MustCompile(`"bindingId":"[^"]*"`)
	answers := map[string][]string{}
	forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
		t.Cleanup(w.closeAll)
		var terminals []string
		normalize := func(text string) string {
			for _, id := range liveTerminalID.FindAllString(text, -1) {
				if !slices.Contains(terminals, id) {
					terminals = append(terminals, id)
				}
			}
			for i, id := range terminals {
				text = strings.ReplaceAll(text, id, fmt.Sprintf("<terminal-%d>", i+1))
			}
			text = strings.NewReplacer(w.root, "<root>", w.sandbox, "<sandbox>", w.memberID, "<member>",
				unknown, "<id>").Replace(text)
			text = incarnation.ReplaceAllString(text, `"paneIncarnation":"<incarnation>"`)
			text = bindingID.ReplaceAllString(text, `"bindingId":"<binding>"`)
			return clock.ReplaceAllString(text, `$1:0`)
		}
		var got []string
		record := func(operation, input string, status int, answer string) {
			got = append(got, fmt.Sprintf("%s %s -> %d %s", operation, normalize(input), status, normalize(answer)))
		}
		call := func(operation, input string) string {
			status, answer := w.api(operation, input)
			record(operation, input, status, answer)
			return answer
		}
		member := `{"identityId":"` + w.memberID + `"}`
		opened := call("terminal.open", member)
		terminal := liveTerminalID.FindString(opened)
		if terminal == "" {
			t.Fatalf("%s terminal.open answered no terminal: %s", w.rt.name, opened)
		}
		// The terminal's shell becomes idle once it has started; a run
		// before that is TERMINAL_BUSY. Only the settled answer is paired.
		run := `{"identityId":"` + w.memberID + `","terminalId":"` + terminal + `","command":"true"}`
		deadline := time.Now().Add(10 * time.Second)
		for {
			status, answer := w.api("terminal.run", run)
			if !strings.Contains(answer, `"TERMINAL_BUSY"`) || time.Now().After(deadline) {
				record("terminal.run", run, status, answer)
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		call("terminal.run", `{"identityId":"`+w.memberID+`","terminalId":"term_`+strings.Repeat("0", 32)+`","command":"true"}`)
		target := call("terminal.command.target", member)
		var observed struct {
			Cwd, BindingID, PaneIncarnation string
		}
		_ = json.Unmarshal([]byte(strings.SplitN(target, "|", 2)[0]), &observed)
		memberTarget, _ := json.Marshal(map[string]any{"command": "true", "target": map[string]any{"kind": "member",
			"identityId": w.memberID, "cwd": observed.Cwd, "bindingId": observed.BindingID,
			"paneIncarnation": observed.PaneIncarnation}})
		call("terminal.command.run", string(memberTarget))
		call("terminal.command.keep", `{"runId":"`+unknown+`"}`)
		call("terminal.saved.list", `{}`)
		call("terminal.saved.get", `{"terminalId":"`+unknown+`"}`)
		call("terminal.saved.move", `{"terminalId":"`+unknown+`","expectedRevision":1,"placement":{"kind":"local"}}`)
		call("terminal.saved.openShell", `{"terminalId":"`+unknown+`","expectedRevision":1}`)
		call("terminal.saved.remove", `{"terminalId":"`+unknown+`","expectedRevision":1}`)
		call("terminal.resume", member)
		call("terminal.relaunch", `{"identityId":"`+w.memberID+`","kind":"shell"}`)
		call("terminal.close", `{"terminalId":"`+terminal+`","force":true}`)
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	native, ok := answers["native"]
	if !ok {
		return
	}
	for i, goAnswer := range answers["go"] {
		if goAnswer != native[i] {
			t.Errorf("live terminal command answer differs\n    go: %s\nnative: %s", goAnswer, native[i])
		}
	}
}

// TestAPIMemberShellAndStopMatchNativeBytes is CLI-30 batch 2, slice 4:
// shell.run in a live member's verified directory, then identity.stop's
// misses, its kept-pane stop and its closing stop, with whether the member's
// pane survives each. Only ids, the root and times are normalized.
func TestAPIMemberShellAndStopMatchNativeBytes(t *testing.T) {
	unknown := randomUUID(t)
	clock := regexp.MustCompile(`("[a-zA-Z]*(Ms|At)"):\d+`)
	answers := map[string][]string{}
	forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
		normalize := func(text string) string {
			text = strings.NewReplacer(w.root, "<root>", w.sandbox, "<sandbox>", w.memberID, "<member>",
				unknown, "<id>").Replace(text)
			return clock.ReplaceAllString(text, `$1:0`)
		}
		// The member's own pane process, by exact pid: a stop may end only
		// this private world's member, and a refused stop must leave it.
		panePID := strings.TrimSpace(w.server.Run("display-message", "-p", "-t", w.pane, "#{pane_pid}"))
		paneAlive := func() bool {
			for _, line := range strings.Split(strings.TrimSpace(w.server.Run("list-panes", "-a", "-F", "#{pane_id} #{pane_pid}")), "\n") {
				if line == w.pane+" "+panePID {
					return true
				}
			}
			return false
		}
		var got []string
		call := func(operation, input string) {
			status, answer := w.api(operation, input)
			got = append(got, fmt.Sprintf("%s %s -> %d %s | pane=%t", operation, normalize(input), status,
				normalize(answer), paneAlive()))
		}
		call("shell.run", `{"identityId":"`+w.memberID+`","command":"pwd; printf out; printf err >&2; exit 3"}`)
		call("shell.run", `{"identityId":"`+unknown+`","command":"true"}`)
		call("identity.stop", `{"identityId":"`+unknown+`","expectedName":"Peer","close":false}`)
		call("identity.stop", `{"identityId":"`+w.memberID+`","expectedName":"Other","close":false}`)
		call("identity.stop", `{"identityId":"`+w.memberID+`","expectedName":"Peer","close":false}`)
		call("identity.stop", `{"identityId":"`+w.memberID+`","expectedName":"Peer","close":true}`)
		if strings.Contains(got[len(got)-1], `"error"`) && !paneAlive() {
			t.Fatalf("%s: a refused stop ended the member's pane process %s", w.rt.name, panePID)
		}
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	native, ok := answers["native"]
	if !ok {
		return
	}
	for i, goAnswer := range answers["go"] {
		if goAnswer != native[i] {
			t.Errorf("live shell or stop answer differs\n    go: %s\nnative: %s", goAnswer, native[i])
		}
	}
}
