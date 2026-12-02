package workspace

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// Paired ports of the restore cases in
// typescript/test/e2e/workspace-snapshot.e2e.test.ts. restoreWorld mirrors
// harness/fixture.ts withE2EFixture and that file's withRestoreFixture: one
// private tmux server with session e2e (160x50) in the fixture workspace, a
// private wrapper directory first on PATH, and Core run through clitest.

type restoreRuntime struct {
	name, executable, homeKey, database, namespace, binary string
}

// restoreRuntimes builds the private Go Core into the test's temp dir and
// adds main-derived native tmt when TMT_GO_PARITY_NATIVE names it.
func restoreRuntimes(t *testing.T) []restoreRuntime {
	t.Helper()
	core := filepath.Join(t.TempDir(), flavor.Binary)
	args := []string{"-o", core}
	if flavor.NativeCompatible {
		args = append(args, "-tags", "nativecompat")
	}
	build := clitest.FixtureBuild(t.Context(), append(args, "../../../cmd/tmt-go")...)
	if body, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build private Core: %v\n%s", err, body)
	}
	runtimes := []restoreRuntime{{"go", core, flavor.EnvHome, home.DatabaseName, flavor.OptionNamespace, flavor.Binary}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); native != "" {
		runtimes = append(runtimes, restoreRuntime{"native", native, "TMT_HOME", "tmt.db", "@tmt.", "tmt"})
	}
	return runtimes
}

type restoreWorld struct {
	t           *testing.T
	ctx         context.Context
	rt          restoreRuntime
	root        string // fixture.root
	workspace   string // fixture.workspace
	globalDir   string // fixture.globalDir
	wrapperDir  string // fixture.wrapperDir
	server      *tmuxtest.Server
	socket      string
	serverPID   int
	incarnation string
	pane        string
}

type restoreRun struct {
	outside bool
	locale  string
}

// withRestoreWorld is withRestoreFixture: after the case, it records the
// server and pane processes, ends only this fixture's server by its exact
// socket after the incarnation check, and requires every recorded process
// and the socket gone.
func withRestoreWorld(t *testing.T, test func(t *testing.T, w *restoreWorld)) {
	t.Helper()
	for _, rt := range restoreRuntimes(t) {
		t.Run(rt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
			defer cancel()
			// tmux reports physical paths; macOS temp dirs sit behind /var.
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			w := &restoreWorld{t: t, ctx: ctx, rt: rt, root: root, workspace: filepath.Join(root, "workspace"),
				globalDir: filepath.Join(root, "global"), wrapperDir: filepath.Join(root, "bin")}
			for _, dir := range []string{w.workspace, w.globalDir, w.wrapperDir, filepath.Join(root, "home")} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			w.server = tmuxtest.Start(t)
			w.socket = w.server.Socket
			paneEnv, err := providerblock.Guard(w.wrapperDir + ":" + tmuxtest.SystemPath)
			if err != nil {
				t.Fatal(err)
			}
			w.server.Run("set-environment", "-g", "PATH", paneEnv)
			w.server.Run("new-session", "-d", "-s", "e2e", "-x", "160", "-y", "50", "-c", w.workspace, "-e", "PATH="+paneEnv)
			w.server.Run("kill-session", "-t", "=t")
			w.server.Run("set-option", "-gw", "pane-border-status", "top")
			w.adoptServer()
			w.pane = w.tmuxTrim("display-message", "-p", "-t", "e2e:0.0", "#{pane_id}")
			defer w.stop()
			test(t, w)
		})
	}
}

// adoptServer records the exact incarnation that cleanup may end.
func (w *restoreWorld) adoptServer() {
	w.t.Helper()
	w.incarnation = w.tmuxTrim("display-message", "-p", "#{pid}|#{start_time}")
	pid, err := strconv.Atoi(strings.Split(w.incarnation, "|")[0])
	if err != nil || pid <= 0 {
		w.t.Fatalf("private server incarnation %q", w.incarnation)
	}
	w.serverPID = pid
	if socket := w.tmuxTrim("display-message", "-p", "#{socket_path}"); socket != w.socket {
		w.t.Fatalf("private server socket %q, want %q", socket, w.socket)
	}
}

// tmux runs one command on this fixture's exact private socket.
func (w *restoreWorld) tmux(args ...string) string {
	w.t.Helper()
	if slices.Contains(args, "kill-server") {
		w.t.Fatal("restore fixtures end their server only through stop")
	}
	return w.server.Run(args...)
}

func (w *restoreWorld) tmuxTrim(args ...string) string {
	w.t.Helper()
	return strings.TrimSpace(w.tmux(args...))
}

func (w *restoreWorld) alive() bool {
	w.t.Helper()
	return w.server.Alive()
}

func (w *restoreWorld) killServer() {
	w.t.Helper()
	if current := w.tmuxTrim("display-message", "-p", "#{pid}|#{start_time}"); current != w.incarnation {
		w.t.Fatalf("refusing to end server %q, fixture owns %q", current, w.incarnation)
	}
	w.server.Run("kill-server")
}

func (w *restoreWorld) stop() {
	t := w.t
	t.Helper()
	if !w.alive() {
		return
	}
	var owned []int
	for _, field := range strings.Fields(w.tmux("list-panes", "-a", "-F", "#{pane_pid}")) {
		if pid, err := strconv.Atoi(field); err == nil {
			owned = append(owned, pid)
		}
	}
	owned = append(owned, w.serverPID)
	// Record each incarnation before the kill, so absence is not vacuous.
	starts := make(map[int]sys.ProcessStart)
	for _, pid := range owned {
		observed, ok := sys.ReadProcessStarts(w.ctx, []int{pid})
		if !ok || len(observed) != 1 {
			t.Fatalf("cannot observe owned process %d before cleanup", pid)
		}
		starts[pid] = observed[0]
	}
	w.killServer()
	w.waitFor(2*time.Second, "restored server and pane processes cleaned up", func() bool {
		for pid, start := range starts {
			if processLive(w.ctx, pid, start) {
				return false
			}
		}
		return true
	})
	// tmux may leave its dead socket inode; tmuxtest removes its private
	// directory, as the TS fixture removes its socket root.
	if w.alive() {
		t.Error("private server still answers after cleanup")
	}
}

// processLive is fixture.mockProcessIsRunning for one recorded incarnation.
func processLive(ctx context.Context, pid int, start sys.ProcessStart) bool {
	current, ok := sys.ReadProcessStarts(ctx, []int{pid})
	return ok && len(current) == 1 && current[0].Seconds == start.Seconds && current[0].State != 'X' && current[0].State != 'Z'
}

func (w *restoreWorld) waitFor(limit time.Duration, label string, ready func() bool) {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(w.ctx, limit)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for !ready() {
		select {
		case <-ctx.Done():
			w.t.Fatalf("timed out waiting for %s", label)
		case <-ticker.C:
		}
	}
}

func (w *restoreWorld) env(opts restoreRun) []string {
	w.t.Helper()
	env := append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(w.root, "home"), "XDG_CONFIG_HOME="+filepath.Join(w.root, "config"),
		w.rt.homeKey+"="+w.globalDir, "PATH="+w.wrapperDir+":"+clitest.ToolPath, "SHELL=/bin/bash",
		"TMT_DIGEST_PRICING_URL=off")
	if opts.locale != "" {
		env = append(env, "LC_ALL="+opts.locale)
	}
	if !opts.outside {
		session := strings.TrimPrefix(w.tmuxTrim("display-message", "-p", "-t", w.pane, "#{session_id}"), "$")
		env = append(env, "TMUX="+w.socket+","+strconv.Itoa(w.serverPID)+","+session, "TMUX_PANE="+w.pane)
	}
	return env
}

// run is fixture.runCli.
func (w *restoreWorld) run(opts restoreRun, args ...string) ports.Bounded {
	w.t.Helper()
	res, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: w.rt.executable, Args: args, Dir: w.workspace,
		Env: w.env(opts), Timeout: 20 * time.Second, MaxOut: 4 << 20})
	if err != nil {
		w.t.Fatalf("%v: %v", args, err)
	}
	return res
}

// runJSON is fixture.runJsonCli: the same call with --json, decoded.
func (w *restoreWorld) runJSON(opts restoreRun, value any, args ...string) ports.Bounded {
	w.t.Helper()
	res := w.run(opts, append(args, "--json")...)
	if value != nil && len(bytes.TrimSpace(res.Stdout)) != 0 {
		if err := json.Unmarshal(res.Stdout, value); err != nil {
			w.t.Fatalf("%v JSON %q: %v", args, res.Stdout, err)
		}
	}
	return res
}

func (w *restoreWorld) requireOK(res ports.Bounded, label string) {
	w.t.Helper()
	if res.ExitCode != 0 {
		w.t.Logf("%s failed: full stdout:\n%s\nfull stderr:\n%s", label, res.Stdout, res.Stderr)
		w.diagnosePanes()
		w.t.Fatalf("%s: exit=%d stdout=%q stderr=%q", label, res.ExitCode, res.Stdout, res.Stderr)
	}
}

// logTrace logs a tmux call trace with each guarded word's octal escapes
// decoded, one call per line.
func (w *restoreWorld) logTrace(path string) {
	w.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		w.t.Logf("tmux trace unavailable: %v", err)
		return
	}
	w.t.Logf("tmux calls:\n%s", decodeTrace(data))
}

// decodeTrace numbers each traced call and decodes guarded octal escapes.
func decodeTrace(data []byte) string {
	octal := regexp.MustCompile(`\\([0-3][0-7]{2})`)
	var out strings.Builder
	for i, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		decoded := octal.ReplaceAllStringFunc(line, func(m string) string {
			value, _ := strconv.ParseUint(m[1:], 8, 8)
			return string(rune(value))
		})
		fmt.Fprintf(&out, "%d: %s\n", i, decoded)
	}
	return out.String()
}

// diagnosePanes logs every pane's process and directory evidence twice, 200 ms
// apart, so a failed run shows whether a pane's directory settled after the
// command observed it. On Linux it also reads each pane process's own cwd and
// executable, and the server's cwd.
func (w *restoreWorld) diagnosePanes() {
	w.t.Helper()
	proc := func(pid string) string {
		if goruntime.GOOS != "linux" {
			return ""
		}
		cwd, cwdErr := os.Readlink("/proc/" + pid + "/cwd")
		exe, exeErr := os.Readlink("/proc/" + pid + "/exe")
		return fmt.Sprintf(" proc.cwd=%q(%v) proc.exe=%q(%v)", cwd, cwdErr, exe, exeErr)
	}
	for round := range 2 {
		if round == 1 {
			time.Sleep(200 * time.Millisecond)
		}
		out := w.tmux("-u", "list-panes", "-a", "-F",
			"#{pane_id} #{pane_pid} #{pane_current_command} start=#{pane_start_path} current=#{pane_current_path}")
		w.t.Logf("panes round %d at %s:", round, time.Now().Format("15:04:05.000000"))
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			fields := strings.Fields(line)
			extra := ""
			if len(fields) > 1 {
				extra = proc(fields[1])
			}
			w.t.Logf("  %s%s", line, extra)
		}
		w.t.Logf("  server pid %d%s", w.serverPID, proc(strconv.Itoa(w.serverPID)))
	}
}

func (w *restoreWorld) name(label string) {
	w.t.Helper()
	w.requireOK(w.runJSON(restoreRun{}, nil, "name", label, "-s"), "name "+label)
}

func (w *restoreWorld) snapshotPath() string {
	return filepath.Join(w.globalDir, "workspace", digestHex([]byte(w.socket)), "latest.json")
}

// readSnapshot decodes latest.json keeping every field the TS type names.
func (w *restoreWorld) readSnapshot() map[string]any {
	w.t.Helper()
	data, err := os.ReadFile(w.snapshotPath())
	if err != nil {
		w.t.Fatal(err)
	}
	var snapshot map[string]any
	if err := json.Unmarshal(data, &snapshot); err != nil {
		w.t.Fatal(err)
	}
	return snapshot
}

// recoveryInput writes latest.json and removes generations.json.
func (w *restoreWorld) recoveryInput(snapshot any) []byte {
	w.t.Helper()
	data, ok := snapshot.([]byte)
	if !ok {
		var err error
		if data, err = json.Marshal(snapshot); err != nil {
			w.t.Fatal(err)
		}
	}
	if err := os.WriteFile(w.snapshotPath(), data, 0600); err != nil {
		w.t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(filepath.Dir(w.snapshotPath()), "generations.json")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		w.t.Fatal(err)
	}
	return data
}

func (w *restoreWorld) readFile(path string) []byte {
	w.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		w.t.Fatal(err)
	}
	return data
}

func (w *restoreWorld) database() string { return filepath.Join(w.globalDir, w.rt.database) }

func (w *restoreWorld) option(name string) string { return w.rt.namespace + name }

type layoutRestore struct {
	Status   string
	Sessions []struct {
		Recorded, Name, Action string
		Native                 *string
		RestoredAs             *string `json:"restoredAs"`
		RetainedBootstrap      *string `json:"retainedBootstrap"`
		RetainedReason         *string `json:"retainedReason"`
	}
	Windows  []struct{ Recorded, Native string }
	Panes    []struct{ Recorded, Native string }
	Revival  []map[string]any
	Failures []string
}

func (r layoutRestore) pane(recorded string) string {
	for _, pane := range r.Panes {
		if pane.Recorded == recorded {
			return pane.Native
		}
	}
	return ""
}

func (r layoutRestore) window(recorded string) string {
	for _, window := range r.Windows {
		if window.Recorded == recorded {
			return window.Native
		}
	}
	return ""
}

func asMaps(value any) []map[string]any {
	items, _ := value.([]any)
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		out = append(out, item.(map[string]any))
	}
	return out
}

func numberText(value any) string {
	if number, ok := value.(float64); ok {
		return strconv.FormatFloat(number, 'f', -1, 64)
	}
	return fmt.Sprint(value)
}

var restoreLayoutInputs = []struct {
	label, layout string
	width, height int
	activePane    string
	panes         []map[string]any
	floating      []map[string]any
}{
	{
		label:  "four-pane producer",
		layout: `{"V":2,"L":{"t":"v","w":120,"h":40,"x":0,"y":0,"c":[{"t":"h","w":120,"h":19,"x":0,"y":0,"c":[{"t":"p","w":59,"h":19,"x":0,"y":0,"a":true,"i":0,"I":"%0"},{"t":"p","w":60,"h":19,"x":60,"y":0,"i":1,"I":"%3"}]},{"t":"h","w":120,"h":20,"x":0,"y":20,"c":[{"t":"p","w":59,"h":20,"x":0,"y":20,"i":2,"I":"%2"},{"t":"p","w":60,"h":20,"x":60,"y":20,"i":3,"I":"%1"}]}]}}`,
		width:  120, height: 40, activePane: "%0",
		panes: []map[string]any{
			{"id": "%0", "index": 0, "left": 0, "top": 0, "width": 59, "height": 19},
			{"id": "%1", "index": 3, "left": 60, "top": 20, "width": 60, "height": 20},
			{"id": "%2", "index": 2, "left": 0, "top": 20, "width": 59, "height": 20},
			{"id": "%3", "index": 1, "left": 60, "top": 0, "width": 60, "height": 19},
		},
	},
	{
		label:  "reversed-index producer",
		layout: `{"V":2,"L":{"t":"h","w":80,"h":24,"x":0,"y":0,"c":[{"t":"p","w":29,"h":24,"x":0,"y":0,"i":1,"I":"%1"},{"t":"p","w":50,"h":24,"x":30,"y":0,"a":true,"i":0,"I":"%0"}]}}`,
		width:  80, height: 24, activePane: "%0",
		panes: []map[string]any{
			{"id": "%0", "index": 0, "left": 30, "top": 0, "width": 50, "height": 24},
			{"id": "%1", "index": 1, "left": 0, "top": 0, "width": 29, "height": 24},
		},
	},
	{
		label:  "floating-pane producer",
		layout: `{"V":2,"L":{"t":"h","w":120,"h":40,"x":0,"y":0,"c":[{"t":"p","w":60,"h":40,"x":0,"y":0,"a":true,"i":0,"I":"%0"},{"t":"p","w":60,"h":10,"x":4,"y":2,"i":2,"z":0,"I":"%2"},{"t":"p","w":59,"h":40,"x":61,"y":0,"i":1,"I":"%1"}]}}`,
		width:  120, height: 40, activePane: "%0",
		panes: []map[string]any{
			{"id": "%0", "index": 0, "left": 0, "top": 0, "width": 60, "height": 40},
			{"id": "%1", "index": 1, "left": 61, "top": 0, "width": 59, "height": 40},
		},
		floating: []map[string]any{{"id": "%2", "index": 2, "left": 4, "top": 2, "width": 60, "height": 10}},
	},
}

func TestWorkspaceRestoreLayoutOnTheLiveEncodingWithEachPanesGeometryAndCwd(t *testing.T) {
	for _, input := range restoreLayoutInputs {
		t.Run(input.label, func(t *testing.T) {
			// When either row fails, log every runtime's timed call trace from
			// this same run side by side (a passing row logs nothing on its own).
			traces := map[string][]byte{}
			t.Cleanup(func() {
				if t.Failed() {
					for _, name := range []string{"go", "native"} {
						if data, ok := traces[name]; ok {
							t.Logf("%s restore trace:\n%s", name, decodeTrace(data))
						}
					}
				}
			})
			withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
				w.name("Retained V2 Control")
				saved := w.readSnapshot()
				original := w.tmux("list-panes", "-a", "-F", "#{pane_id}|#{pane_pid}|#{window_layout}")
				asMaps(saved["sessions"])[0]["name"] = "retained-v2"
				window := asMaps(saved["windows"])[0]
				window["layout"], window["visibleLayout"] = input.layout, input.layout
				window["width"], window["height"], window["activePane"] = input.width, input.height, input.activePane
				var panes []any
				for _, pane := range append(slices.Clone(input.panes), input.floating...) {
					cwd := filepath.Join(w.workspace, "pane-"+numberText(pane["index"]))
					if err := os.Mkdir(cwd, 0700); err != nil {
						t.Fatal(err)
					}
					copied := map[string]any{"window": window["id"], "cwd": cwd, "identity": nil, "command": nil}
					for key, value := range pane {
						copied[key] = value
					}
					panes = append(panes, copied)
				}
				saved["panes"] = panes
				bytesBefore := w.recoveryInput(saved)
				var result layoutRestore
				// Every tmux call of the restore is traced and logged on failure,
				// so a runtime-only failure shows its exact call sequence.
				trace := filepath.Join(w.root, "restore-trace.log")
				w.tmuxWrapper(restoreTmuxConfig{Trace: trace, TraceOutput: true})
				res := w.runJSON(restoreRun{outside: true}, &result, "workspace", "restore", "--layout-only", "--socket", w.socket)
				if data, err := os.ReadFile(trace); err == nil {
					traces[w.rt.name] = data
				}
				if res.ExitCode != 0 {
					w.logTrace(trace)
				}
				w.requireOK(res, "layout restore")
				var created bool
				for _, session := range result.Sessions {
					created = created || session.Name == "retained-v2" && session.Action == "created"
				}
				if !created || len(result.Panes) != len(input.panes) {
					t.Fatalf("restore = %s", res.Stdout)
				}
				var wantRevival []map[string]any
				for _, pane := range input.floating {
					wantRevival = append(wantRevival, map[string]any{"recorded": pane["id"], "native": nil, "name": pane["id"],
						"status": "skipped", "message": "skipped (floating pane)"})
				}
				gotRevival, _ := json.Marshal(result.Revival)
				wantText, _ := json.Marshal(wantRevival)
				if len(input.floating) == 0 && len(result.Revival) != 0 || len(input.floating) != 0 && string(gotRevival) != string(wantText) {
					t.Fatalf("revival = %s, want %s", gotRevival, wantText)
				}
				if listed := strings.Split(w.tmuxTrim("list-panes", "-t", "retained-v2", "-F", "#{pane_id}"), "\n"); len(listed) != len(input.panes) {
					t.Fatalf("restored panes = %q", listed)
				}
				for _, raw := range panes {
					pane := raw.(map[string]any)
					if slices.ContainsFunc(input.floating, func(float map[string]any) bool { return float["id"] == pane["id"] }) {
						continue
					}
					native := result.pane(pane["id"].(string))
					if native == "" {
						t.Fatalf("no mapping for %v", pane["id"])
					}
					want := fmt.Sprintf("retained-v2|%s|%s|%s|%s|%s", numberText(pane["left"]), numberText(pane["top"]),
						numberText(pane["width"]), numberText(pane["height"]), pane["cwd"])
					if got := w.tmuxTrim("display-message", "-p", "-t", native,
						"#{session_name}|#{pane_left}|#{pane_top}|#{pane_width}|#{pane_height}|#{pane_current_path}"); got != want {
						t.Fatalf("pane %v = %q, want %q", pane["id"], got, want)
					}
				}
				if got := w.tmux("list-panes", "-t", "e2e", "-F", "#{pane_id}|#{pane_pid}|#{window_layout}"); got != original {
					t.Fatalf("e2e changed: %q, want %q", got, original)
				}
				if !bytes.Equal(w.readFile(w.snapshotPath()), bytesBefore) {
					t.Fatal("snapshot changed")
				}
			})
		})
	}
}

// The TS node wrappers become two inline Go programs built into the temp dir.
// Each reads the JSON file beside its own executable, so nothing reaches a
// real provider: the gated fake records only its pid and argv.
const restoreGatedFakeSource = `package main

import (
	"encoding/json"
	"io"
	"net"
	"os"
)

func main() {
	var config struct{ Gate, Report, Done string }
	self, err := os.Executable()
	if err != nil {
		os.Exit(96)
	}
	data, err := os.ReadFile(self + ".json")
	if err != nil || json.Unmarshal(data, &config) != nil {
		os.Exit(96)
	}
	listener, err := net.Listen("unix", config.Gate)
	if err != nil {
		os.Exit(95)
	}
	report, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "argv": os.Args[1:]})
	if os.WriteFile(config.Report, report, 0600) != nil {
		os.Exit(94)
	}
	peer, err := listener.Accept()
	if err != nil {
		os.Exit(93)
	}
	text, _ := io.ReadAll(peer)
	if string(text) != "release" {
		os.Exit(97)
	}
	_, _ = peer.Write([]byte("released"))
	_ = peer.Close()
	_ = listener.Close()
	_ = os.WriteFile(config.Done, []byte("done"), 0600)
}
`

const restoreTmuxWrapperSource = `package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type config struct {
	Real, Trace, Fault, FaultTrace string
	ReplaceMarker, ReplaceTarget  string
	ReplaceBody                   string
	TraceOutput bool
}

var octal = regexp.MustCompile(` + "`" + `\\([0-3][0-7]{2})` + "`" + `)

func main() {
	var c config
	self, err := os.Executable()
	if err != nil {
		os.Exit(96)
	}
	data, err := os.ReadFile(self + ".json")
	if err != nil || json.Unmarshal(data, &c) != nil {
		os.Exit(96)
	}
	args := os.Args[1:]
	if c.Trace != "" && !c.TraceOutput {
		appendLine(c.Trace, strings.ReplaceAll(strings.Join(args, " "), "\n", " "))
	}
	started := time.Now()
	if c.ReplaceMarker != "" {
		if _, err := os.Stat(c.ReplaceMarker); os.IsNotExist(err) {
			_ = os.WriteFile(c.ReplaceTarget, []byte(c.ReplaceBody), 0600)
			_ = os.WriteFile(c.ReplaceMarker, []byte("replaced"), 0600)
		}
	}
	var branch string
	if c.Fault != "" {
		for _, arg := range args {
			decoded := octal.ReplaceAllStringFunc(arg, func(m string) string {
				value, _ := strconv.ParseUint(m[1:], 8, 8)
				return string(rune(value))
			})
			if strings.HasPrefix(decoded, "\"link-window\"") ||
				strings.HasPrefix(decoded, "\"display-message\"") && strings.Contains(decoded, "pane_tty") {
				branch = decoded
				break
			}
		}
		if branch != "" {
			appendLine(c.FaultTrace, branch)
		}
		if c.Fault == "link" && strings.HasPrefix(branch, "\"link-window\"") {
			os.Exit(97)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.Real, args...)
	cmd.Stdin = os.Stdin
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	output := stdout.String()
	if strings.Contains(branch, "pane_tty") {
		fields := strings.Split(output, "__TMT_FIELD_4f1c__")
		if len(fields) == 4 {
			switch c.Fault {
			case "pid":
				fields[1] = "2147483647"
			case "tty":
				fields[2] = "/dev/null"
			case "command":
				fields[3] = "/bin/sh -l" + strings.TrimPrefix(fields[3], strings.TrimRight(fields[3], "\n"))
			case "split":
				// Split the placeholder's window after its evidence read, before the kill.
				var socket, pane string
				for i := 0; i+1 < len(args); i++ {
					if args[i] == "-S" && socket == "" {
						socket = args[i+1]
					}
					if args[i] == "-t" && pane == "" {
						pane = args[i+1]
					}
				}
				split := exec.Command(c.Real, "-S", socket, "split-window", "-d", "-t", pane, "/bin/sh", "-i")
				if split.Run() != nil {
					os.Exit(95)
				}
			}
		}
		output = strings.Join(fields, "__TMT_FIELD_4f1c__")
	}
	if c.TraceOutput {
		code := 0
		if exit, ok := err.(*exec.ExitError); ok {
			code = exit.ExitCode()
		}
		appendLine(c.Trace, started.Format("15:04:05.000000")+".."+time.Now().Format("15:04:05.000000")+" "+
			strings.ReplaceAll(strings.Join(args, " "), "\n", " ")+" => "+strconv.Itoa(code)+": "+strings.ReplaceAll(output, "\n", "|"))
	}
	_, _ = os.Stdout.WriteString(output)
	_, _ = os.Stderr.Write(stderr.Bytes())
	if exit, ok := err.(*exec.ExitError); ok {
		os.Exit(exit.ExitCode())
	}
	if err != nil {
		os.Exit(98)
	}
}

func appendLine(path, line string) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err == nil {
		_, _ = file.WriteString(line + "\n")
		_ = file.Close()
	}
}
`

// restoreProgram builds one fixture program into the test's temp dir.
func (w *restoreWorld) restoreProgram(name, source string) string {
	w.t.Helper()
	dir := w.t.TempDir()
	path := filepath.Join(dir, name+".go")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		w.t.Fatal(err)
	}
	build := clitest.FixtureBuild(w.ctx, "-o", filepath.Join(dir, name), path)
	if body, err := build.CombinedOutput(); err != nil {
		w.t.Fatalf("build %s: %v\n%s", name, err, body)
	}
	return filepath.Join(dir, name)
}

func (w *restoreWorld) install(program, name string, config any) {
	w.t.Helper()
	data, err := os.ReadFile(program)
	if err == nil {
		err = os.WriteFile(filepath.Join(w.wrapperDir, name), data, 0700)
	}
	if err != nil {
		w.t.Fatal(err)
	}
	w.configure(name, config)
}

func (w *restoreWorld) configure(name string, config any) {
	w.t.Helper()
	data, err := json.Marshal(config)
	if err == nil {
		err = os.WriteFile(filepath.Join(w.wrapperDir, name+".json"), data, 0600)
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

type restoreTmuxConfig struct {
	Real, Trace, Fault, FaultTrace string
	ReplaceMarker, ReplaceTarget   string
	ReplaceBody                    string
	TraceOutput                    bool
}

// tmuxWrapper places a delegating tmux first on Core's private PATH.
func (w *restoreWorld) tmuxWrapper(config restoreTmuxConfig) {
	w.t.Helper()
	wrapper := w.restoreProgram("tmux", restoreTmuxWrapperSource)
	real, err := lookPath("tmux", clitest.ToolPath)
	if err != nil {
		w.t.Fatal(err)
	}
	config.Real = real
	w.install(wrapper, "tmux", config)
}

func lookPath(name, path string) (string, error) {
	for _, dir := range filepath.SplitList(path) {
		candidate := filepath.Join(dir, name)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("%s not found on %s", name, path)
}

// twoMissingLinkedSessions adds two saved sessions linking the e2e windows.
func (w *restoreWorld) twoMissingLinkedSessions() map[string]any {
	w.t.Helper()
	saved := w.readSnapshot()
	var original map[string]any
	for _, session := range asMaps(saved["sessions"]) {
		if session["name"] == "e2e" {
			original = session
		}
	}
	if original == nil {
		w.t.Fatal("no saved e2e session")
	}
	sessions := []any{original}
	for index, name := range []string{"restore-first", "restore-shared"} {
		sessions = append(sessions, map[string]any{"id": fmt.Sprintf("$%d", 9000+index), "name": name, "windows": original["windows"]})
	}
	saved["sessions"] = sessions
	return saved
}

func (r layoutRestore) session(name string) (index int) {
	for i, session := range r.Sessions {
		if session.Name == name {
			return i
		}
	}
	return -1
}

func TestWorkspaceRestoreAddsTheSavedWindowsToTheFreshDefaultSessionAfterItsOwnWindowThenRecognisesTheRepeat(t *testing.T) {
	withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
		w.name("Fresh Default Control")
		saved := w.readSnapshot()
		for _, pane := range asMaps(saved["panes"]) {
			pane["identity"] = nil
		}
		w.recoveryInput(saved)
		// A new server's default session holds one window of one pane with nothing bound to it.
		w.tmux("-u", "set-option", "-p", "-u", "-t", w.pane, w.option("agent"))
		own := []string{"-u", "list-panes", "-s", "-t", "e2e", "-F", "#{window_index}:#{window_id}:#{pane_id}:#{pane_pid}:#{window_layout}"}
		before := w.tmux(own...)
		if lines := strings.Split(strings.TrimSpace(before), "\n"); len(lines) != 1 {
			t.Fatalf("own panes = %q", before)
		}
		var added int
		for _, session := range asMaps(saved["sessions"]) {
			if session["name"] == "e2e" {
				added = len(session["windows"].([]any))
			}
		}
		restore := func() (layoutRestore, ports.Bounded) {
			var result layoutRestore
			res := w.runJSON(restoreRun{outside: true, locale: "C"}, &result, "workspace", "restore", "--layout-only", "--socket", w.socket)
			return result, res
		}
		result, res := restore()
		w.requireOK(res, "restore")
		merged := result.Sessions[result.session("e2e")]
		if merged.Action != "merged" || merged.RestoredAs == nil || *merged.RestoredAs != "e2e" || len(result.Failures) != 0 {
			t.Fatalf("merge = %s", res.Stdout)
		}
		after := strings.Split(strings.TrimSpace(w.tmux(own...)), "\n")
		if len(after) != 1+added || after[0]+"\n" != before {
			t.Fatalf("after = %q, before %q", after, before)
		}
		var windows []int
		for _, field := range strings.Fields(w.tmux("-u", "list-windows", "-t", "e2e", "-F", "#{window_index}")) {
			index, _ := strconv.Atoi(field)
			windows = append(windows, index)
		}
		if len(windows) < 2 || windows[1] <= windows[0] {
			t.Fatalf("window order = %v", windows)
		}
		again, res := restore()
		w.requireOK(res, "repeat")
		if again.Sessions[again.session("e2e")].Action != "skip_existing" {
			t.Fatalf("repeat = %s", res.Stdout)
		}
		if lines := strings.Split(strings.TrimSpace(w.tmux(own...)), "\n"); len(lines) != 1+added {
			t.Fatalf("repeat panes = %q", lines)
		}
	})
}

func TestWorkspaceRestoreBesideASessionInUseLeavesItUntouchedAndRestoresTwoMissingSessionsSharingOneSinglePaneWindow(t *testing.T) {
	withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
		w.name("Preserved Restore Pane")
		w.recoveryInput(w.twoMissingLinkedSessions())
		// A configured login shell must survive restore; explicit /bin/sh would fail.
		// TS uses /usr/bin/zsh from its Docker image. Any login shell other than
		// /bin/sh proves the same, so take the first the host has, identically
		// for both runtimes (ubuntu runners have no zsh, macOS has it at /bin/zsh).
		shell := ""
		for _, candidate := range []string{"/usr/bin/zsh", "/bin/zsh", "/bin/bash", "/usr/bin/bash"} {
			if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
				shell = candidate
				break
			}
		}
		if shell == "" {
			t.Fatal("no login shell other than /bin/sh on this host")
		}
		w.tmux("-u", "set-option", "-g", "default-shell", shell)
		w.tmux("-u", "set-option", "-g", "default-command", "")
		w.tmux("-u", "set-option", "-p", "-t", w.pane, "@restore-user-data", "unchanged")
		listing := []string{"-u", "list-panes", "-t", "e2e", "-F",
			"#{window_layout}:#{pane_id}:#{pane_pid}:#{pane_current_path}:#{" + w.option("agent") + "}:#{@restore-user-data}"}
		topology := w.tmux(listing...)
		var result layoutRestore
		res := w.runJSON(restoreRun{outside: true, locale: "C"}, &result, "workspace", "restore", "--layout-only", "--socket", w.socket)
		w.requireOK(res, "restore")
		var actions []string
		var restoredAs []any
		for _, session := range result.Sessions {
			actions = append(actions, session.Action)
			if session.RestoredAs == nil {
				restoredAs = append(restoredAs, nil)
			} else {
				restoredAs = append(restoredAs, *session.RestoredAs)
			}
		}
		if !slices.Equal(actions, []string{"created", "created", "created"}) ||
			fmt.Sprint(restoredAs) != fmt.Sprint([]any{"e2e-restored", nil, nil}) ||
			len(result.Windows) != 1 || len(result.Panes) != 1 || result.Panes[0].Native == w.pane {
			t.Fatalf("restore = %s", res.Stdout)
		}
		if got := w.tmuxTrim("-u", "show-options", "-g", "-v", "default-shell"); got != shell {
			t.Fatalf("default-shell = %q", got)
		}
		if got := w.tmuxTrim("-u", "display-message", "-p", "-t", result.Panes[0].Native, "#{pane_current_command}"); got != filepath.Base(shell) {
			t.Fatalf("restored pane command = %q", got)
		}
		if got := w.tmuxTrim("-u", "show-options", "-g", "-v", "default-command"); got != "" {
			t.Fatalf("default-command = %q", got)
		}
		for _, name := range []string{"e2e-restored", "restore-first", "restore-shared"} {
			if got := w.tmuxTrim("-u", "list-windows", "-t", name, "-F", "#{window_id}"); got != result.Windows[0].Native {
				t.Fatalf("%s windows = %q", name, got)
			}
		}
		for _, session := range result.Sessions {
			if session.RetainedBootstrap != nil {
				t.Fatalf("retained bootstrap: %s", res.Stdout)
			}
		}
		if got := w.tmux(listing...); got != topology {
			t.Fatalf("e2e changed: %q, want %q", got, topology)
		}
	})
}

func TestWorkspaceRestoreRetainsTheBootstrapAndLeavesExistingPanesUntouched(t *testing.T) {
	for _, fault := range []string{"link", "pid"} {
		label := map[string]string{"link": "after failed linking", "pid": "after fresh pid mismatch"}[fault]
		t.Run(label, func(t *testing.T) {
			withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
				w.name("Bootstrap Failure Preserve")
				w.recoveryInput(w.twoMissingLinkedSessions())
				listing := []string{"-u", "list-panes", "-t", "e2e", "-F", "#{pane_id}:#{pane_pid}:#{window_layout}:#{" + w.option("agent") + "}"}
				original := w.tmux(listing...)
				trace := filepath.Join(w.root, "restore-fault.log")
				w.tmuxWrapper(restoreTmuxConfig{Fault: fault, FaultTrace: trace})
				var result layoutRestore
				res := w.runJSON(restoreRun{outside: true, locale: "C"}, &result, "workspace", "restore", "--layout-only", "--socket", w.socket)
				index := result.session("restore-first")
				if index < 0 {
					t.Fatalf("restore = %d %s %s", res.ExitCode, res.Stdout, res.Stderr)
				}
				first := result.Sessions[index]
				if fault == "link" {
					if res.ExitCode != 1 || result.Status != "partial" || first.Action != "partial" {
						t.Fatalf("link fault = %d %s", res.ExitCode, res.Stdout)
					}
				} else if res.ExitCode != 0 || result.Status != "completed" || first.Action != "created" ||
					first.RetainedReason == nil || *first.RetainedReason != "its shell, command or terminal changed" {
					t.Fatalf("pid fault = %d %s", res.ExitCode, res.Stdout)
				}
				if first.RetainedBootstrap == nil || !strings.HasPrefix(*first.RetainedBootstrap, "%") {
					t.Fatalf("retained bootstrap: %s", res.Stdout)
				}
				panes := strings.Split(w.tmuxTrim("-u", "list-panes", "-s", "-t", "restore-first", "-F", "#{pane_id}"), "\n")
				want := map[string]int{"link": 1, "pid": 2}[fault]
				if !slices.Contains(panes, *first.RetainedBootstrap) || len(panes) != want {
					t.Fatalf("restore-first panes = %q", panes)
				}
				traced := string(w.readFile(trace))
				if !strings.Contains(traced, `"link-window"`) || fault == "pid" && !strings.Contains(traced, "pane_tty") {
					t.Fatalf("trace = %q", traced)
				}
				if got := w.tmux(listing...); got != original {
					t.Fatalf("e2e changed: %q, want %q", got, original)
				}
				var again layoutRestore
				res = w.runJSON(restoreRun{outside: true, locale: "C"}, &again, "workspace", "restore", "--layout-only", "--socket", w.socket)
				if again.session("e2e") < 0 || again.Sessions[again.session("e2e")].Action != "skip_existing" {
					t.Fatalf("repeat = %s", res.Stdout)
				}
				repeatFirst := again.Sessions[again.session("restore-first")].Action
				if fault == "link" && repeatFirst == "skip_existing" || fault == "pid" && repeatFirst != "skip_existing" {
					t.Fatalf("repeat restore-first = %q", repeatFirst)
				}
				if got := strings.Split(w.tmuxTrim("-u", "list-panes", "-s", "-t", "restore-first", "-F", "#{pane_id}"), "\n"); !slices.Equal(got, panes) {
					t.Fatalf("restore-first changed: %q, want %q", got, panes)
				}
			})
		})
	}
}

func TestWorkspaceNamedSelectionPreservesNamedBytesAcrossCaptureRefusesChangedLatestBeforeEffectsAndRestoresFrozenInputAfterReplacement(t *testing.T) {
	withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
		w.name("Guard Snapshot Identity")
		original := w.readSnapshot()
		asMaps(original["sessions"])[0]["name"] = "guard-frozen"
		encoded, err := json.Marshal(original)
		if err != nil {
			t.Fatal(err)
		}
		content := append(encoded, '\n')
		w.recoveryInput(content)
		selected := []string{"--socket", w.socket}
		var saved struct{ Digest string }
		res := w.runJSON(restoreRun{}, &saved, append([]string{"workspace", "save", "work"}, selected...)...)
		w.requireOK(res, "save")
		digest := digestHex(content)
		if saved.Digest != digest {
			t.Fatalf("digest = %q, want %q", saved.Digest, digest)
		}
		named := filepath.Join(filepath.Dir(w.snapshotPath()), "saved-work.json")
		if !bytes.Equal(w.readFile(named), content) {
			t.Fatal("named bytes differ")
		}
		// A committed binding change captures latest independently of refresh cadence.
		w.requireOK(w.runJSON(restoreRun{}, nil, "mv", "Guard Snapshot Identity", "Guard Renamed Identity"), "mv")
		if bytes.Equal(w.readFile(w.snapshotPath()), content) || !bytes.Equal(w.readFile(named), content) {
			t.Fatal("capture did not replace latest or changed the named snapshot")
		}
		changed := w.readSnapshot()
		for key := range changed {
			delete(changed, key)
		}
		if err := json.Unmarshal(encoded, &changed); err != nil {
			t.Fatal(err)
		}
		changed["capturedAtMs"] = original["capturedAtMs"].(float64) + 1
		changedBytes := w.recoveryInput(changed)
		databaseBytes := w.readFile(w.database())
		trace := filepath.Join(w.root, "tmux-command-trace.log")
		if err := os.WriteFile(trace, nil, 0600); err != nil {
			t.Fatal(err)
		}
		w.tmuxWrapper(restoreTmuxConfig{Trace: trace})
		var refused struct{ Error struct{ Code string } }
		res = w.runJSON(restoreRun{outside: true}, &refused, append([]string{"workspace", "restore", "--expect", digest}, selected...)...)
		if res.ExitCode != 5 || refused.Error.Code != "WORKSPACE_SNAPSHOT_CHANGED" {
			t.Fatalf("refused = %d %s", res.ExitCode, res.Stdout)
		}
		if traced := w.readFile(trace); len(traced) != 0 {
			t.Fatalf("tmux reached before admission: %q", traced)
		}
		if !bytes.Equal(w.readFile(w.database()), databaseBytes) || !bytes.Equal(w.readFile(w.snapshotPath()), changedBytes) {
			t.Fatal("refusal changed state")
		}
		var positive layoutRestore
		res = w.runJSON(restoreRun{outside: true}, &positive,
			append([]string{"workspace", "restore", "work", "--layout-only", "--expect", digest}, selected...)...)
		w.requireOK(res, "named restore")
		if index := positive.session("guard-frozen"); index < 0 || positive.Sessions[index].Action != "created" {
			t.Fatalf("named restore = %s", res.Stdout)
		}
		if got := w.tmux("has-session", "-t", "e2e"); got != "" {
			t.Fatalf("has-session = %q", got)
		}
		if !bytes.Equal(w.readFile(w.database()), databaseBytes) {
			t.Fatal("named restore changed the database")
		}
		// The first live host read is a deterministic barrier after acquisition.
		w.recoveryInput(content)
		replacement := w.readSnapshot()
		asMaps(replacement["sessions"])[0]["name"] = "guard-replacement"
		replacementBytes, err := json.Marshal(replacement)
		if err != nil {
			t.Fatal(err)
		}
		replaced := filepath.Join(w.root, "guard-replaced")
		w.tmuxWrapper(restoreTmuxConfig{Trace: trace, ReplaceMarker: replaced, ReplaceTarget: w.snapshotPath(), ReplaceBody: string(replacementBytes)})
		var frozen layoutRestore
		res = w.runJSON(restoreRun{outside: true}, &frozen, append([]string{"workspace", "restore", "--layout-only", "--expect", digest}, selected...)...)
		w.requireOK(res, "frozen restore")
		if string(w.readFile(replaced)) != "replaced" {
			t.Fatal("replacement barrier not reached")
		}
		if index := frozen.session("guard-frozen"); index < 0 || frozen.Sessions[index].Action != "skip_existing" || frozen.session("guard-replacement") >= 0 {
			t.Fatalf("frozen restore = %s", res.Stdout)
		}
		if strings.Contains(w.tmux("list-sessions", "-F", "#{session_name}"), "guard-replacement") {
			t.Fatal("replacement session created")
		}
		if !bytes.Equal(w.readFile(named), content) || !bytes.Equal(w.readFile(w.database()), databaseBytes) {
			t.Fatal("frozen restore changed the named snapshot or database")
		}
	})
}

var restorePaneCell = regexp.MustCompile(`(\d+x\d+,\d+,\d+),(\d+)`)

// tmux 3.8 reports the V2 JSON layout, which names each pane as "I":"%N";
// the TS remap covers the classic cell form only.
var restorePaneV2 = regexp.MustCompile(`"I":"%(\d+)"`)

func TestWorkspaceRestoreStartsAFreshServerOutsideTmuxAndRestoresGeometryCwdLinksSelectionAndZoomWithoutRevival(t *testing.T) {
	for _, serverExit := range []string{"clean", "crash"} {
		t.Run("after "+serverExit+" exit", func(t *testing.T) {
			withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
				special := filepath.Join(w.root, "cwd '$#(unused) ending;")
				if err := os.Mkdir(special, 0700); err != nil {
					t.Fatal(err)
				}
				w.tmux("-u", "new-window", "-d", "-t", "e2e:4", "-n", "Literal ##(unused) '$name\\;",
					"-c", strings.TrimSuffix(strings.ReplaceAll(special, "#", "##"), ";")+"\\;", "/bin/sh", "-i")
				split := w.tmuxTrim("-u", "split-window", "-d", "-h", "-l", "100", "-P", "-F", "#{pane_id}", "-t", "e2e:4",
					"-c", w.workspace, "/bin/sh", "-i")
				w.tmux("-u", "split-window", "-d", "-v", "-l", "20", "-t", split, "-c", w.root, "/bin/sh", "-i")
				w.tmux("-u", "select-pane", "-t", split)
				w.tmux("-u", "resize-pane", "-Z", "-t", split)
				w.tmux("-u", "new-session", "-d", "-s", "linked")
				w.tmux("-u", "link-window", "-s", "e2e:4", "-t", "linked:9")
				w.name("Restore Remembered Identity")
				saved := w.readSnapshot()
				// Restore also accepts literal cwd bytes from valid synthetic recovery input;
				// capture's line-delimited host read is a separate contract.
				newlineCwd := filepath.Join(w.root, "cwd with\nnewline;")
				if err := os.Mkdir(newlineCwd, 0700); err != nil {
					t.Fatal(err)
				}
				for _, pane := range asMaps(saved["panes"]) {
					if pane["cwd"] == special {
						pane["cwd"] = newlineCwd
					}
				}
				snapshotBytes := w.recoveryInput(saved)
				databaseBytes := w.readFile(w.database())
				oldID := w.tmuxTrim("-u", "show-option", "-s", "-v", w.option("server-id"))
				oldPID := w.serverPID
				pids := []int{oldPID}
				for _, field := range strings.Fields(w.tmux("-u", "list-panes", "-a", "-F", "#{pane_pid}")) {
					pid, _ := strconv.Atoi(field)
					pids = append(pids, pid)
				}
				starts := make(map[int]sys.ProcessStart)
				for _, pid := range pids {
					observed, ok := sys.ReadProcessStarts(w.ctx, []int{pid})
					if !ok || len(observed) != 1 {
						t.Fatalf("cannot observe %d", pid)
					}
					starts[pid] = observed[0]
				}
				if serverExit == "crash" {
					w.crashServer()
				} else {
					w.killServer()
				}
				w.waitFor(2*time.Second, "old private server exit", func() bool {
					for pid, start := range starts {
						if processLive(w.ctx, pid, start) {
							return false
						}
					}
					return true
				})
				// tmux may leave its dead socket inode even after clean process exit.
				// This fixture owns the exact socket; make the absent-socket case explicit.
				if info, err := os.Lstat(w.socket); serverExit == "clean" && err == nil {
					if info.Mode()&fs.ModeSocket == 0 {
						t.Fatalf("socket path is not a socket: %v", info.Mode())
					}
					if err := os.Remove(w.socket); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := os.Lstat(w.socket); (err == nil) != (serverExit == "crash") {
					t.Fatalf("socket presence after %s exit: %v", serverExit, err)
				}
				restore := func() (layoutRestore, ports.Bounded) {
					var result layoutRestore
					res := w.runJSON(restoreRun{outside: true, locale: "C"}, &result, "workspace", "restore", "--layout-only", "--socket", w.socket)
					return result, res
				}
				result, res := restore()
				w.requireOK(res, "fresh server restore")
				for _, session := range result.Sessions {
					if session.Action != "created" {
						t.Fatalf("restore = %s", res.Stdout)
					}
				}
				if result.Status != "completed" {
					t.Fatalf("status = %s", res.Stdout)
				}
				w.adoptServer()
				if w.serverPID == oldPID {
					t.Fatal("restore reused the old server")
				}
				if id := w.tmuxTrim("-u", "show-option", "-s", "-v", w.option("server-id")); id == oldID {
					t.Fatalf("server id kept: %q", id)
				}
				if !bytes.Equal(w.readFile(w.snapshotPath()), snapshotBytes) || !bytes.Equal(w.readFile(w.database()), databaseBytes) {
					t.Fatal("restore changed the snapshot or database")
				}
				for _, session := range asMaps(saved["sessions"]) {
					var native string
					for _, restored := range result.Sessions {
						if restored.Recorded == session["id"] && restored.Native != nil {
							native = *restored.Native
						}
					}
					var want []string
					for _, link := range asMaps(session["windows"]) {
						active := 0
						if link["active"] == true {
							active = 1
						}
						want = append(want, fmt.Sprintf("%s:%s:%d", numberText(link["index"]), result.window(link["window"].(string)), active))
					}
					got := strings.Split(w.tmuxTrim("-u", "list-windows", "-t", native, "-F", "#{window_index}:#{window_id}:#{window_active}"), "\n")
					if !slices.Equal(got, want) {
						t.Fatalf("session %v links = %q, want %q", session["name"], got, want)
					}
				}
				defaultShell := filepath.Base(w.tmuxTrim("-u", "show-options", "-g", "-v", "default-shell"))
				for _, pane := range asMaps(saved["panes"]) {
					native := result.pane(pane["id"].(string))
					if got := strings.TrimSuffix(w.tmux("-u", "display-message", "-p", "-t", native, "#{pane_current_path}"), "\n"); got != pane["cwd"] {
						t.Fatalf("pane %v cwd = %q, want %q", pane["id"], got, pane["cwd"])
					}
					want := fmt.Sprintf("%s:%s:%s:%s", numberText(pane["left"]), numberText(pane["top"]), numberText(pane["width"]), numberText(pane["height"]))
					if got := w.tmuxTrim("-u", "display-message", "-p", "-t", native, "#{pane_left}:#{pane_top}:#{pane_width}:#{pane_height}"); got != want {
						t.Fatalf("pane %v geometry = %q, want %q", pane["id"], got, want)
					}
					if got := w.tmuxTrim("-u", "display-message", "-p", "-t", native, "#{"+w.option("agent")+"}"); got != "" {
						t.Fatalf("pane %v agent = %q", pane["id"], got)
					}
					if got := w.tmuxTrim("-u", "display-message", "-p", "-t", native, "#{pane_current_command}"); got != defaultShell {
						t.Fatalf("pane %v command = %q, want %q", pane["id"], got, defaultShell)
					}
				}
				restoreOldIDs := func(layout string) string {
					layout = restorePaneV2.ReplaceAllStringFunc(layout, func(match string) string {
						id := restorePaneV2.FindStringSubmatch(match)[1]
						for _, mapped := range result.Panes {
							if mapped.Native == "%"+id {
								return `"I":"` + mapped.Recorded + `"`
							}
						}
						return match
					})
					return restorePaneCell.ReplaceAllStringFunc(layout[5:], func(match string) string {
						parts := restorePaneCell.FindStringSubmatch(match)
						for _, mapped := range result.Panes {
							if mapped.Native == "%"+parts[2] {
								return parts[1] + "," + strings.TrimPrefix(mapped.Recorded, "%")
							}
						}
						return match
					})
				}
				for _, window := range asMaps(saved["windows"]) {
					native := result.window(window["id"].(string))
					if got := strings.TrimSuffix(w.tmux("-u", "display-message", "-p", "-t", native, "#{window_name}"), "\n"); got != window["name"] {
						t.Fatalf("window name = %q, want %q", got, window["name"])
					}
					layout, visible := window["layout"].(string), window["visibleLayout"].(string)
					if got := restoreOldIDs(w.tmuxTrim("-u", "display-message", "-p", "-t", native, "#{window_layout}")); got != layout[5:] {
						t.Fatalf("layout = %q, want %q", got, layout[5:])
					}
					if got := restoreOldIDs(w.tmuxTrim("-u", "display-message", "-p", "-t", native, "#{window_visible_layout}")); got != visible[5:] {
						t.Fatalf("visible layout = %q, want %q", got, visible[5:])
					}
					zoomed := 0
					if layout != visible {
						zoomed = 1
					}
					want := fmt.Sprintf("%sx%s:%d", numberText(window["width"]), numberText(window["height"]), zoomed)
					if got := w.tmuxTrim("-u", "display-message", "-p", "-t", native, "#{window_width}x#{window_height}:#{window_zoomed_flag}"); got != want {
						t.Fatalf("window size/zoom = %q, want %q", got, want)
					}
				}
				topologyFormat := []string{"-u", "list-panes", "-a", "-F",
					"#{session_id}:#{window_id}:#{window_layout}:#{pane_id}:#{pane_pid}:#{pane_current_path}"}
				topology := w.tmux(topologyFormat...)
				again, res := restore()
				w.requireOK(res, "repeat")
				for _, session := range again.Sessions {
					if session.Action != "skip_existing" {
						t.Fatalf("repeat = %s", res.Stdout)
					}
				}
				if len(again.Panes) != 0 || w.tmux(topologyFormat...) != topology {
					t.Fatalf("repeat changed topology: %s", res.Stdout)
				}
			})
		})
	}
}

// crashServer is process.kill(serverPid, 'SIGKILL') on this fixture's own
// recorded server, after the incarnation check.
func (w *restoreWorld) crashServer() {
	w.t.Helper()
	if current := w.tmuxTrim("display-message", "-p", "#{pid}|#{start_time}"); current != w.incarnation {
		w.t.Fatalf("refusing to kill server %q, fixture owns %q", current, w.incarnation)
	}
	process, err := os.FindProcess(w.serverPID)
	if err == nil {
		err = process.Kill()
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

// Native workspace_restore.rs remove_bootstrap and kill_bootstrap keep an
// unproven placeholder with an exact reason and never kill it. Each row fails
// one proof on a private server; both runtimes must keep the pane and report
// the same reason.
func TestWorkspaceRestoreKeepsAnUnprovenBootstrapWithItsNativeReason(t *testing.T) {
	for _, row := range []struct{ fault, reason string }{
		{"pid", "its shell, command or terminal changed"},
		{"command", "its shell, command or terminal changed"},
		{"tty", "its shell, command or terminal changed"},
		// The read-only recheck resolves the target after the split, so native
		// also names the pane id check.
		{"split", "its pane id changed, its window has more than one pane"},
	} {
		t.Run(row.fault, func(t *testing.T) {
			withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
				w.name("Bootstrap Proof " + row.fault)
				w.recoveryInput(w.twoMissingLinkedSessions())
				trace := filepath.Join(w.root, "restore-fault.log")
				w.tmuxWrapper(restoreTmuxConfig{Fault: row.fault, FaultTrace: trace})
				var result layoutRestore
				res := w.runJSON(restoreRun{outside: true, locale: "C"}, &result, "workspace", "restore", "--layout-only", "--socket", w.socket)
				index := result.session("restore-first")
				if res.ExitCode != 0 || result.Status != "completed" || index < 0 {
					t.Fatalf("restore = %d %s %s", res.ExitCode, res.Stdout, res.Stderr)
				}
				first := result.Sessions[index]
				if first.Action != "created" || first.RetainedReason == nil || *first.RetainedReason != row.reason ||
					first.RetainedBootstrap == nil {
					t.Fatalf("kept bootstrap = %s", res.Stdout)
				}
				panes := strings.Split(w.tmuxTrim("-u", "list-panes", "-s", "-t", "restore-first", "-F", "#{pane_id}"), "\n")
				if !slices.Contains(panes, *first.RetainedBootstrap) {
					t.Fatalf("placeholder %s was killed: %q", *first.RetainedBootstrap, panes)
				}
				if !strings.Contains(string(w.readFile(trace)), "pane_tty") {
					t.Fatal("the evidence read was not observed")
				}
			})
		})
	}
}

// Native workspace_restore_layout takes a socket as stale only when the live
// inspection failed as a tmux exit that is not a permission denial, the path
// is still a socket, and a connect is refused with ECONNREFUSED. Each row
// breaks one condition on a private path; neither runtime may start a server
// over it or replace its inode.
func TestWorkspaceRestoreNeverTakesALiveOrUnprovenSocketAsStale(t *testing.T) {
	results := make(map[string][]string)
	for _, row := range []string{"live", "permission", "file", "datagram"} {
		t.Run(row, func(t *testing.T) {
			withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
				w.name("Stale Probe " + row)
				socket := w.socket
				if row != "live" {
					dir, err := os.MkdirTemp("", "g3s-")
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = os.RemoveAll(dir) })
					socket = filepath.Join(dir, "s")
					switch row {
					case "permission":
						listener, err := net.Listen("unix", socket)
						if err != nil {
							t.Fatal(err)
						}
						t.Cleanup(func() { _ = listener.Close() })
						if err := os.Chmod(socket, 0); err != nil {
							t.Fatal(err)
						}
					case "file":
						if err := os.WriteFile(socket, []byte("not a socket"), 0600); err != nil {
							t.Fatal(err)
						}
					case "datagram":
						conn, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: socket, Net: "unixgram"})
						if err != nil {
							t.Fatal(err)
						}
						t.Cleanup(func() { _ = conn.Close() })
					}
				}
				saved := w.readSnapshot()
				saved["server"].(map[string]any)["socket"] = socket
				asMaps(saved["sessions"])[0]["name"] = "stale-probe"
				store := filepath.Join(w.globalDir, "workspace", digestHex([]byte(socket)))
				if err := os.MkdirAll(store, 0700); err != nil {
					t.Fatal(err)
				}
				data, err := json.Marshal(saved)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(store, "latest.json"), data, 0600); err != nil {
					t.Fatal(err)
				}
				before, err := os.Lstat(socket)
				if err != nil {
					t.Fatal(err)
				}
				serverPID := w.serverPID
				var body struct {
					Error struct{ Code, Message string }
				}
				res := w.runJSON(restoreRun{outside: true, locale: "C"}, &body, "workspace", "restore", "--layout-only", "--socket", socket)
				after, err := os.Lstat(socket)
				if err != nil || !os.SameFile(before, after) {
					t.Fatalf("socket inode replaced: %v", err)
				}
				if row == "live" {
					w.requireOK(res, "restore on the live server")
					w.adoptServer()
					if w.serverPID != serverPID {
						t.Fatalf("live server replaced: %d -> %d", serverPID, w.serverPID)
					}
					return
				}
				if res.ExitCode == 0 || body.Error.Code == "" {
					t.Fatalf("restore over %s = %d %s %s", row, res.ExitCode, res.Stdout, res.Stderr)
				}
				t.Logf("%s %s: %d %s %s", w.rt.name, row, res.ExitCode, body.Error.Code, body.Error.Message)
				results[row] = append(results[row], fmt.Sprintf("%d %s", res.ExitCode, body.Error.Code))
			})
		})
	}
	for row, outcomes := range results {
		if len(outcomes) == 2 && outcomes[0] != outcomes[1] {
			t.Errorf("%s: go %s, native %s", row, outcomes[0], outcomes[1])
		}
	}
}

type fullRestore struct {
	layoutRestore
	LayoutOnly bool `json:"layoutOnly"`
}

// createShellPane is fixture.createShellPane: a real interactive shell window.
func (w *restoreWorld) createShellPane(name string) string {
	w.t.Helper()
	return w.tmuxTrim("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "e2e", "-n", name, "-c", w.workspace,
		"/bin/bash --noprofile --norc -i")
}

type restoreGate struct{ report, gate, done string }

func (g restoreGate) release() error {
	conn, err := net.DialTimeout("unix", g.gate, 5*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("release")); err != nil {
		return err
	}
	if err := conn.(*net.UnixConn).CloseWrite(); err != nil {
		return err
	}
	response, err := io.ReadAll(conn)
	if err != nil {
		return err
	}
	if string(response) != "released" {
		return fmt.Errorf("release not acknowledged: %q", response)
	}
	return nil
}

type restoreReport struct {
	PID  int      `json:"pid"`
	Argv []string `json:"argv"`
}

// readReport requires the fake to have recorded only its own pid and argv.
func (w *restoreWorld) readReport(path string) restoreReport {
	w.t.Helper()
	data := w.readFile(path)
	var keys map[string]json.RawMessage
	var report restoreReport
	if err := json.Unmarshal(data, &keys); err != nil || len(keys) != 2 || keys["pid"] == nil || keys["argv"] == nil {
		w.t.Fatalf("fake report %q records more than its pid and argv (%v)", data, err)
	}
	if err := json.Unmarshal(data, &report); err != nil || report.PID <= 0 {
		w.t.Fatalf("fake report %q: %v", data, err)
	}
	return report
}

func TestWorkspaceRestoreStartsExactResumeAndLiteralBoardArgvLeavesMissingStaleChangedIdentitiesAsShellsAndSkipsExistingSessionsOnRerun(t *testing.T) {
	withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
		labels := []string{"Exact Agent", "Stale Agent", "Missing Agent", "Replaced Agent", "Renamed Agent", "No Session", "board", "shell"}
		for index := 1; index < len(labels); index++ {
			w.createShellPane(fmt.Sprintf("revival-%d", index))
		}
		w.name("Recovery Anchor")
		saved := w.readSnapshot()
		var annotation map[string]any
		for _, pane := range asMaps(saved["panes"]) {
			if identity, ok := pane["identity"].(map[string]any); ok && annotation == nil {
				annotation = identity
			}
		}
		if annotation == nil {
			t.Fatal("no captured identity")
		}
		records := make(map[string]string)
		for _, name := range labels[:6] {
			var created struct{ Identity struct{ ID string } }
			w.requireOK(w.runJSON(restoreRun{}, &created, "identity", "create", name), "identity create "+name)
			records[name] = created.Identity.ID
		}
		const session = "33333333-3333-4333-8333-333333333333"
		db, err := sql.Open("sqlite", w.database())
		if err != nil {
			t.Fatal(err)
		}
		// workspace-snapshot.e2e.test.ts:1258-1266, verbatim.
		for _, name := range labels[:5] {
			var stale any
			if name == "Stale Agent" {
				stale = 1
			}
			if _, err := db.ExecContext(w.ctx, `INSERT INTO identity_session_preferences
            (identity_id, preferred_harness, remembered_harness, runtime_mode, provider_session_id, stale_at_ms)
            VALUES (?, 'claude', 'claude', 'default', ?, ?)`, records[name], session, stale); err != nil {
				t.Fatal(errors.Join(err, db.Close()))
			}
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		// Frozen recovery input deliberately retains the original UUID and name.
		w.requireOK(w.run(restoreRun{}, "rm", "Missing Agent", "--force"), "rm Missing")
		w.requireOK(w.run(restoreRun{}, "rm", "Replaced Agent", "--force"), "rm Replaced")
		w.requireOK(w.run(restoreRun{}, "identity", "create", "Replaced Agent"), "recreate Replaced")
		w.requireOK(w.run(restoreRun{}, "mv", "Renamed Agent", "New Agent Name"), "mv Renamed")
		for _, s := range asMaps(saved["sessions"]) {
			s["name"] = "restored-" + s["name"].(string)
		}
		panes := asMaps(saved["panes"])
		if len(panes) != len(labels) {
			t.Fatalf("captured %d panes, want %d", len(panes), len(labels))
		}
		boardArgv := []any{"tmt", "workspace-board", "ui", "--tabs=agents,requests", "literal '$()#{pid};\n"}
		for index, pane := range panes {
			pane["identity"], pane["command"] = nil, nil
			if index < 6 {
				identity := map[string]any{}
				for key, value := range annotation {
					identity[key] = value
				}
				identity["id"], identity["name"] = records[labels[index]], labels[index]
				pane["identity"] = identity
			}
			if index == 6 {
				pane["command"] = map[string]any{"argv": boardArgv, "owner": saved["server"].(map[string]any)["process"]}
			}
		}
		gateDir, err := os.MkdirTemp("", "g3g-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(gateDir) })
		fake := w.restoreProgram("fake", restoreGatedFakeSource)
		var gates []restoreGate
		for index, executable := range []string{"claude", "tmt-workspace-board"} {
			gate := restoreGate{report: filepath.Join(w.root, []string{"resume-argv.json", "board-argv.json"}[index]),
				gate: filepath.Join(gateDir, []string{"r", "b"}[index])}
			gate.done = gate.report + ".done"
			gates = append(gates, gate)
			w.install(fake, executable, map[string]string{"Gate": gate.gate, "Report": gate.report, "Done": gate.done})
		}
		w.recoveryInput(saved)
		var live []struct {
			pid   int
			start sys.ProcessStart
		}
		resumeStarted := false
		var revived []string
		shellCommand := ""
		func() {
			defer func() {
				// Shut down only the fixture-owned children, then require both
				// the child and its foreground tmt owner to settle.
				for _, gate := range gates {
					if _, err := os.Stat(gate.gate); err != nil {
						continue
					}
					if err := gate.release(); err != nil {
						t.Errorf("release %s: %v", gate.gate, err)
						continue
					}
					w.waitFor(5*time.Second, "restored command exited", func() bool {
						_, err := os.Stat(gate.done)
						return err == nil
					})
				}
				w.waitFor(5*time.Second, "restored provider/board process absence", func() bool {
					for _, process := range live {
						if processLive(w.ctx, process.pid, process.start) {
							return false
						}
					}
					return true
				})
				if resumeStarted {
					w.waitFor(5*time.Second, "foreground resume completion stored", func() bool {
						oracle, err := sql.Open("sqlite", "file:"+w.database()+"?mode=ro")
						if err != nil {
							return false
						}
						defer oracle.Close()
						var state string
						err = oracle.QueryRowContext(w.ctx, "SELECT runtime_state FROM bindings WHERE identity_id = ?", records["Exact Agent"]).Scan(&state)
						return err == nil && state == "ended"
					})
				}
			}()
			var result fullRestore
			res := w.runJSON(restoreRun{outside: true}, &result, "workspace", "restore", "--socket", w.socket)
			w.requireOK(res, "restore")
			if result.LayoutOnly || len(result.Revival) == 0 {
				t.Fatalf("restore = %s", res.Stdout)
			}
			resumeStarted = result.Revival[0]["status"] == "started"
			revived = []string{result.pane(panes[0]["id"].(string)), result.pane(panes[6]["id"].(string))}
			// tmux can report the shell executable name (bash/dash) for /bin/sh.
			// Observe the untouched default-shell pane instead of inferring from its path.
			shellCommand = w.tmuxTrim("display-message", "-p", "-t", result.pane(panes[7]["id"].(string)), "#{pane_current_command}")
			if shellCommand == "" {
				t.Fatal("no shell command")
			}
			var statuses [][2]string
			for _, pane := range result.Revival {
				statuses = append(statuses, [2]string{fmt.Sprint(pane["name"]), fmt.Sprint(pane["status"])})
			}
			want := [][2]string{{"Exact Agent", "started"}, {"Stale Agent", "needs_you"}, {"Missing Agent", "needs_you"},
				{"Replaced Agent", "needs_you"}, {"Renamed Agent", "needs_you"}, {"No Session", "needs_you"},
				{"workspace-board", "relaunched"}, {panes[7]["id"].(string), "skipped"}}
			if !slices.Equal(statuses, want) {
				t.Fatalf("revival = %v, want %v", statuses, want)
			}
			for _, gate := range gates {
				w.waitFor(5*time.Second, "restored command causal output", func() bool {
					_, err := os.Stat(gate.report)
					return err == nil
				})
			}
			agent, board := w.readReport(gates[0].report), w.readReport(gates[1].report)
			for _, report := range []restoreReport{agent, board} {
				observed, ok := sys.ReadProcessStarts(w.ctx, []int{report.PID})
				if !ok || len(observed) != 1 {
					t.Fatalf("cannot observe fake %d", report.PID)
				}
				live = append(live, struct {
					pid   int
					start sys.ProcessStart
				}{report.PID, observed[0]})
			}
			resume := slices.Index(agent.Argv, "--resume")
			if resume < 0 || resume+1 >= len(agent.Argv) || agent.Argv[resume+1] != session {
				t.Fatalf("resume argv = %q", agent.Argv)
			}
			if fmt.Sprint(board.Argv) != fmt.Sprint(boardArgv[2:]) {
				t.Fatalf("board argv = %q", board.Argv)
			}
			// Direct startup is causal; it also traverses the generic marker owner.
			if w.tmuxTrim("show-option", "-p", "-qv", "-t", revived[1], w.option("workspace-command")) == "" {
				t.Fatal("board pane has no workspace command marker")
			}
			for _, index := range []int{1, 2, 3, 4, 5, 7} {
				if got := w.tmuxTrim("display-message", "-p", "-t", result.pane(panes[index]["id"].(string)), "#{pane_current_command}"); got != shellCommand {
					t.Fatalf("pane %d command = %q, want %q", index, got, shellCommand)
				}
			}
			// Launch events may refresh the latest snapshot. Restore the exact
			// frozen input to prove rerun's existing-session skip independently.
			w.recoveryInput(saved)
			var repeat fullRestore
			res = w.runJSON(restoreRun{outside: true}, &repeat, "workspace", "restore", "--socket", w.socket)
			w.requireOK(res, "repeat")
			if len(repeat.Panes) != 0 {
				t.Fatalf("repeat panes = %s", res.Stdout)
			}
			for _, pane := range repeat.Revival {
				if pane["message"] != "skipped (existing session)" {
					t.Fatalf("repeat revival = %s", res.Stdout)
				}
			}
			if w.readReport(gates[0].report).PID != agent.PID || w.readReport(gates[1].report).PID != board.PID {
				t.Fatal("repeat relaunched a revived command")
			}
		}()
		// Provider and board exit must preserve their exact restored panes.
		for _, pane := range revived {
			want := "0|" + shellCommand
			observed := ""
			w.waitFor(5*time.Second, "restored pane returns to the user shell", func() bool {
				observed = w.tmuxTrim("display-message", "-p", "-t", pane, "#{pane_dead}|#{pane_current_command}")
				return observed == want
			})
		}
	})
}
