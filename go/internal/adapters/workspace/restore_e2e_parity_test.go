package workspace

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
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

// restoreRuntimes builds the private Go Core into the test's temp dir.
func restoreRuntimes(t *testing.T) []restoreRuntime {
	t.Helper()
	core := filepath.Join(t.TempDir(), flavor.Binary)
	var flags []string
	if flavor.NativeCompatible {
		flags = append(flags, "-tags=nativecompat")
	}
	if err := clitest.CopyBuild(t.Context(), core, "../../../cmd/tmt", flags...); err != nil {
		t.Fatal(err)
	}
	runtimes := []restoreRuntime{{"go", core, flavor.EnvHome, home.DatabaseName, flavor.OptionNamespace, flavor.Binary}}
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
	paneEnv     string
	socket      string
	serverPID   int
	incarnation string
	pane        string
	rex         string // a private Rex server commands may use
}

type restoreRun struct {
	outside bool
	locale  string
	pane    string // caller pane; empty is fixture.pane
	limit   time.Duration
}

// withRestoreWorld is withRestoreFixture: after the case, it records the
// server and pane processes, ends only this fixture's server by its exact
// socket after the incarnation check, and requires every recorded process
// and the socket gone.
func withRestoreWorld(t *testing.T, test func(t *testing.T, w *restoreWorld)) {
	t.Helper()
	withRestoreWorldIn(t, func(t *testing.T) string { return t.TempDir() }, test)
}

// shortWorld keeps the sockets of built-in members within the length macOS
// allows, which the usual temporary directory does not.
func shortWorld(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "tmtws-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func withRestoreWorldIn(t *testing.T, directory func(*testing.T) string, test func(t *testing.T, w *restoreWorld)) {
	t.Helper()
	for _, rt := range restoreRuntimes(t) {
		t.Run(rt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
			defer cancel()
			// tmux reports physical paths; macOS temp dirs sit behind /var.
			root, err := filepath.EvalSymlinks(directory(t))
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
			w.paneEnv = paneEnv
			w.server.Run("set-environment", "-g", "PATH", paneEnv)
			w.server.Run("new-session", "-d", "-s", "e2e", "-x", "160", "-y", "50", "-c", w.workspace, "-e", "PATH="+paneEnv)
			w.server.Run("kill-session", "-t", "=t")
			w.server.Run("set-option", "-gw", "pane-border-status", "top")
			w.adoptServer()
			w.pane = w.tmuxTrim("display-message", "-p", "-t", "e2e:0.0", "#{pane_id}")
			defer w.stop()
			// Before any member starts, one pane proves that it is private.
			seen := filepath.Join(root, "pane-environment")
			w.server.Run("new-window", "-d", "-t", "=e2e:", "/bin/sh", "-c", tmuxtest.PaneReport(seen))
			w.waitFor(5*time.Second, "a pane to report its environment", func() bool { _, err := os.Stat(seen); return err == nil })
			if err := tmuxtest.CheckPane(seen, w.socket); err != nil {
				t.Fatal(err)
			}
			w.waitFor(5*time.Second, "that pane to close", func() bool { return w.tmuxTrim("list-panes", "-s", "-t", "=e2e", "-F", "#{pane_id}") == w.pane })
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

// startedShell is the pane's command, read until it is the shell. The
// shell's startup files run programs of their own: zsh for a user without a
// .zshrc tries "clear" (#9356). A second read could meet one, so there is none.
func (w *restoreWorld) startedShell(pane, shell string) (got string) {
	w.t.Helper()
	w.waitFor(5*time.Second, shell+" to run in pane "+pane, func() bool {
		got = w.tmuxTrim("-u", "display-message", "-p", "-t", pane, "#{pane_current_command}")
		return got == shell
	})
	return got
}

func (w *restoreWorld) env(opts restoreRun) []string {
	w.t.Helper()
	env := append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(w.root, "home"), "XDG_CONFIG_HOME="+filepath.Join(w.root, "config"),
		w.rt.homeKey+"="+w.globalDir, "PATH="+w.wrapperDir+":"+clitest.ToolPath, "SHELL=/bin/bash",
		"TMT_DIGEST_PRICING_URL=off")
	if opts.locale != "" {
		env = append(env, "LC_ALL="+opts.locale)
	}
	if w.rex != "" {
		env = append(env, "REX_SERVER="+w.rex)
	}
	if !opts.outside {
		pane := opts.pane
		if pane == "" {
			pane = w.pane
		}
		session := strings.TrimPrefix(w.tmuxTrim("display-message", "-p", "-t", pane, "#{session_id}"), "$")
		env = append(env, "TMUX="+w.socket+","+strconv.Itoa(w.serverPID)+","+session, "TMUX_PANE="+pane)
	}
	return env
}

// run is fixture.runCli.
func (w *restoreWorld) run(opts restoreRun, args ...string) ports.Bounded {
	w.t.Helper()
	res, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: w.rt.executable, Args: args, Dir: w.workspace,
		Env: w.env(opts), Timeout: cmp.Or(opts.limit, 20*time.Second), MaxOut: 4 << 20})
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
	w.requireExit(res, 0, label)
}

func (w *restoreWorld) requireExit(res ports.Bounded, want int, label string) {
	w.t.Helper()
	if res.ExitCode != want {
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
	w.nameCaptured(restoreRun{}, nil, label)
}

// nameCapturedAttempts is the fixed number of identical binding events a case
// may spend on one capture.
const nameCapturedAttempts = 3

// nameCaptured runs `name <label> -s` for a case whose next step needs this
// event's own capture in latest.json: the first generation, or one whose
// topology this binding changes. Both runtimes capture after the binding
// commits as an advisory step under a 200 ms budget (native
// workspace::refresh_server, Go refreshBoundWorkspace) and exit 0 when it is
// skipped; nothing publishes afterwards, so waiting cannot help. A skipped
// capture is seeded by repeating the identical idempotent bind, which reuses
// the active binding: the guard proves each repeat changed no durable row
// other than the binding's last_verified_at touch, and no pane option.
func (w *restoreWorld) nameCaptured(opts restoreRun, value any, label string) {
	w.t.Helper()
	pane := opts.pane
	if pane == "" {
		pane = w.pane
	}
	state := func() map[string]any {
		bindings := w.tableRows("SELECT * FROM bindings ORDER BY id")
		for _, row := range bindings {
			delete(row, "last_verified_at")
		}
		return map[string]any{
			"identities":  w.tableRows("SELECT * FROM identities ORDER BY id"),
			"bindings":    bindings,
			"preferences": w.tableRows("SELECT * FROM identity_session_preferences ORDER BY identity_id"),
			"pane":        w.tmux("-u", "show-options", "-p", "-t", pane),
		}
	}
	var settled map[string]any
	for attempt := 1; ; attempt++ {
		started := time.Now()
		if attempt > 1 {
			value = nil
		}
		w.requireOK(w.runJSON(opts, value, "name", label, "-s"), "name "+label)
		if attempt == 1 {
			settled = state()
		} else {
			jsonEqual(w.t, fmt.Sprintf("state after repeated name %q", label), state(), settled)
		}
		if w.publishedSince(started) {
			return
		}
		w.t.Logf("name %q attempt %d/%d exited 0 after %s without publishing latest.json (advisory capture skipped)",
			label, attempt, nameCapturedAttempts, time.Since(started))
		if attempt == nameCapturedAttempts {
			w.t.Fatalf("advisory capture skipped %d times after name %q", nameCapturedAttempts, label)
		}
	}
}

// publishedSince reports whether latest.json holds a capture taken at or after
// started.
func (w *restoreWorld) publishedSince(started time.Time) bool {
	w.t.Helper()
	data, err := os.ReadFile(w.snapshotPath())
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		w.t.Fatal(err)
	}
	var snapshot struct {
		CapturedAtMs int64 `json:"capturedAtMs"`
	}
	if err := json.Unmarshal(data, &snapshot); err != nil {
		w.t.Fatal(err)
	}
	return snapshot.CapturedAtMs >= started.UnixMilli()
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
	for _, name := range []string{"generations.json", owedFile} {
		if err := os.Remove(filepath.Join(filepath.Dir(w.snapshotPath()), name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			w.t.Fatal(err)
		}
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
			// When a row fails, log its timed call trace (a passing row logs nothing).
			traces := map[string][]byte{}
			t.Cleanup(func() {
				if t.Failed() {
					for _, name := range []string{"go"} {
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
				bytesBefore := w.recoveryInput(savedElsewhere(saved))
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
	// Both callers take the report's existence as readiness.
	stage := config.Report + ".pending"
	if os.WriteFile(stage, report, 0600) != nil || os.Rename(stage, config.Report) != nil {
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
	Respawn, Socket string
	BreakLayout string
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
	if c.Respawn != "" {
		respawned := false
		for _, arg := range args {
			if strings.HasPrefix(decode(arg), "\"respawn-pane\"") {
				respawned = true
			}
		}
		if _, err := os.Stat(c.Respawn); respawned && os.IsNotExist(err) {
			pane := ""
			for i := 0; i+1 < len(args); i++ {
				if args[i] == "-t" {
					pane = args[i+1]
					break
				}
			}
			if exec.Command(c.Real, "-u", "-S", c.Socket, "respawn-pane", "-k", "-t", pane, "/bin/sleep", "30").Run() != nil {
				os.Exit(97)
			}
			out, err := exec.Command(c.Real, "-u", "-S", c.Socket, "display-message", "-p", "-t", pane, "#{pane_pid}").Output()
			pid, convErr := strconv.Atoi(strings.TrimSpace(string(out)))
			if err != nil || convErr != nil {
				os.Exit(97)
			}
			record, _ := json.Marshal(map[string]any{"pane": pane, "pid": pid})
			_ = os.WriteFile(c.Respawn, record, 0600)
		}
	}
	if c.BreakLayout != "" {
		// Move the created pane to another window once, just before the
		// restore reads its window's live layout.
		read := false
		for _, arg := range args {
			decoded := decode(arg)
			if strings.HasPrefix(decoded, "\"display-message\"") && strings.Contains(decoded, "window_layout") {
				read = true
			}
		}
		if _, err := os.Stat(c.BreakLayout); read && os.IsNotExist(err) {
			pane := ""
			for i := 0; i+1 < len(args); i++ {
				if args[i] == "-t" {
					pane = args[i+1]
					break
				}
			}
			out, err := exec.Command(c.Real, "-u", "-S", c.Socket, "display-message", "-p", "-t", pane, "#{window_id}").Output()
			if err != nil || exec.Command(c.Real, "-u", "-S", c.Socket, "break-pane", "-d", "-s", pane).Run() != nil {
				os.Exit(97)
			}
			record, _ := json.Marshal(map[string]any{"pane": pane, "window": strings.TrimSpace(string(out))})
			_ = os.WriteFile(c.BreakLayout, record, 0600)
		}
	}
	var branch string
	if c.Fault != "" {
		for _, arg := range args {
			decoded := decode(arg)
			if strings.HasPrefix(decoded, "\"link-window\"") ||
				strings.HasPrefix(decoded, "\"display-message\"") && strings.Contains(decoded, "pane_tty") ||
				strings.HasPrefix(c.Fault, "cwd-") && strings.HasPrefix(decoded, "\"display-message\"") &&
					strings.Contains(decoded, "pane_current_path") {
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
	if strings.Contains(branch, "pane_current_path") {
		// A pane still in tmux's fork reports an empty path (#7162): blank the
		// path line, for the first three reads (cwd-late) or every read.
		traced, _ := os.ReadFile(c.FaultTrace)
		reads := strings.Count(string(traced), "pane_current_path")
		if c.Fault == "cwd-never" || c.Fault == "cwd-late" && reads <= 3 {
			body := strings.TrimSuffix(output, "\n")
			if cut := strings.LastIndex(body, "\n"); cut >= 0 {
				output = body[:cut+1] + "\n"
			} else {
				output = "\n"
			}
		}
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

func decode(arg string) string {
	return octal.ReplaceAllStringFunc(arg, func(m string) string {
		value, _ := strconv.ParseUint(m[1:], 8, 8)
		return string(rune(value))
	})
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
	Respawn, Socket                string
	BreakLayout                    string
}

// tmuxWrapper places a delegating tmux first on Core's private PATH.
func (w *restoreWorld) tmuxWrapper(config restoreTmuxConfig) {
	w.t.Helper()
	real, err := lookPath("tmux", clitest.ToolPath)
	if err != nil {
		w.t.Fatal(err)
	}
	config.Real = real
	if config.Fault == "" && config.ReplaceMarker == "" && config.Respawn == "" && config.BreakLayout == "" && !config.TraceOutput {
		// tmux-trace.ts is a shell script; a fresh Go binary's first exec on
		// macOS can outlast the 200 ms host read a preview allows.
		script := "#!/bin/sh\nprintf '%s' \"$*\" | tr '\\n' ' ' >> " + shellWord(config.Trace) +
			"\nprintf '\\n' >> " + shellWord(config.Trace) + "\nexec " + shellWord(real) + " \"$@\"\n"
		path := filepath.Join(w.wrapperDir, "tmux")
		if err := os.WriteFile(path, []byte(script), 0700); err != nil {
			w.t.Fatal(err)
		}
		// The warm-up appends "-V" to the trace; keep the caller's bytes.
		before, err := os.ReadFile(config.Trace)
		if err != nil {
			w.t.Fatal(err)
		}
		w.warmExecutable(path)
		if err := os.WriteFile(config.Trace, before, 0600); err != nil {
			w.t.Fatal(err)
		}
		return
	}
	// Warm with a config that only names the real tmux, so no trace line,
	// fault, replacement or respawn runs, then install the test's config.
	w.install(w.restoreProgram("tmux", restoreTmuxWrapperSource), "tmux", restoreTmuxConfig{Real: real})
	w.warmExecutable(filepath.Join(w.wrapperDir, "tmux"))
	w.configure("tmux", config)
}

// countingPS puts a ps on the wrapper PATH that records each call before
// running the real ps, warmed so its first exec is outside the measurement.
func (w *restoreWorld) countingPS() (string, func()) {
	w.t.Helper()
	real, err := lookPath("ps", clitest.ToolPath)
	if err != nil {
		w.t.Fatal(err)
	}
	calls := filepath.Join(w.root, "ps-calls.log")
	path := filepath.Join(w.wrapperDir, "ps")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + shellWord(calls) + "\nexec " + shellWord(real) + " \"$@\"\n"
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		w.t.Fatal(err)
	}
	command := exec.CommandContext(w.ctx, path, "-p", strconv.Itoa(os.Getpid()))
	command.Env = w.env(restoreRun{outside: true})
	if out, err := clitest.CombinedOutput(command); err != nil {
		w.t.Fatalf("warm %s: %v %s", path, err, out)
	}
	if err := os.WriteFile(calls, nil, 0600); err != nil {
		w.t.Fatal(err)
	}
	remove := func() { _ = os.Remove(path) }
	w.t.Cleanup(remove)
	return calls, remove
}

// warmExecutable runs a freshly written wrapper once, outside any measured
// command. macOS checks a new executable's content on its first exec, which
// measured 185-300 ms for these wrappers; inside a product's 200 ms host
// budget that turned a listing or capture into a budget miss.
func (w *restoreWorld) warmExecutable(path string) {
	w.t.Helper()
	command := exec.CommandContext(w.ctx, path, "-V")
	command.Env = w.env(restoreRun{outside: true})
	if out, err := clitest.CombinedOutput(command); err != nil {
		w.t.Fatalf("warm %s: %v %s", path, err, out)
	}
}

func shellWord(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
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
	return savedElsewhere(saved)
}

// savedElsewhere makes a snapshot of this live server one of an earlier
// server: its sessions are gone, and the open ones only share their names.
func savedElsewhere(saved map[string]any) map[string]any {
	server := saved["server"].(map[string]any)
	server["id"] = "00000000-0000-4000-8000-000000000000"
	server["process"].(map[string]any)["start"] = "an earlier server"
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
		w.recoveryInput(savedElsewhere(saved))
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
		// (ubuntu runners have no zsh, macOS has it at /bin/zsh).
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
		if got := w.startedShell(result.Panes[0].Native, filepath.Base(shell)); got != filepath.Base(shell) {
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

// Native tmux/workspace_restore/tests.rs:267
// successful_link_is_required_before_bootstrap_removal_and_failed_link_retains_it
// (link) and :340 bootstrap_pid_or_process_mismatch_removes_nothing (pid).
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
		original := savedElsewhere(w.readSnapshot())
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
					if got := w.startedShell(native, defaultShell); got != defaultShell {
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
// the same reason. Native tests.rs:340
// bootstrap_pid_or_process_mismatch_removes_nothing (pid, tty) and :496
// bootstrap_with_a_different_start_command_is_retained_before_terminal_or_kill_checks
// (command).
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
				opts := restoreRun{outside: true, locale: "C"}
				args := []string{"workspace", "restore", "--layout-only", "--socket", socket}
				res := w.runJSON(opts, &body, args...)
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
				// A regular file stays a refusal with the file untouched on both
				// runtimes: tmux itself fails to connect, and neither runtime takes a
				// non-socket inode as stale. The inode checks above and below fail this
				// row if either ever unlinks or replaces the file.
				if row == "permission" || row == "datagram" || row == "file" {
					summary := "Could not execute tmux operation (tmux exit 1)"
					if row == "permission" {
						summary = "Could not access the tmux socket (tmux exit 1)"
					}
					base := "Could not restore workspace layout: " + summary
					reportPath := filepath.Join(w.globalDir, "restore-last.json")
					message := base + ". Full report: " + reportPath
					if res.ExitCode != 1 || body.Error.Code != "WORKSPACE_RESTORE_UNAVAILABLE" ||
						body.Error.Message != message || len(res.Stderr) != 0 {
						t.Fatalf("restore over %s = %d %s %s, want %q", row, res.ExitCode, res.Stdout, res.Stderr, message)
					}
					var report struct {
						Version int
						Status  string
						Error   struct{ Code, Message string }
					}
					data, err := os.ReadFile(reportPath)
					if err != nil || json.Unmarshal(data, &report) != nil || report.Version != 1 ||
						report.Status != "failed" || report.Error.Code != body.Error.Code || report.Error.Message != base+"." {
						t.Fatalf("saved failure report = %q (%v)", data, err)
					}
					human := w.run(opts, args...)
					if human.ExitCode != 1 || len(human.Stdout) != 0 || !strings.Contains(string(human.Stderr), message) {
						t.Fatalf("human restore over %s = %d %q %q", row, human.ExitCode, human.Stdout, human.Stderr)
					}
					after, err := os.Lstat(socket)
					if err != nil || !os.SameFile(before, after) {
						t.Fatalf("human restore replaced socket inode: %v", err)
					}
				}
				t.Logf("%s %s: %d %s %s", w.rt.name, row, res.ExitCode, body.Error.Code, body.Error.Message)
			})
		})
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

// Also native tmux/workspace_restore/tests.rs:23
// revival_startup_preserves_literal_hash_arguments_and_expands_only_cwd: the
// board argv below carries native's own literal through a real revival.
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
		db := w.openStore()
		// workspace-snapshot.e2e.test.ts:1258-1266, verbatim.
		// "Renamed Agent" and "No Session" have no conversation, so only one agent starts.
		for _, name := range labels[:4] {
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
		storagetest.KnowStartOptions(t, db)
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
		t.Cleanup(func() {
			if err := os.RemoveAll(gateDir); err != nil {
				t.Error(err)
			}
		})
		fake := w.restoreProgram("fake", restoreGatedFakeSource)
		var gates []restoreGate
		for index, executable := range []string{"claude", "tmt-workspace-board"} {
			gate := restoreGate{report: filepath.Join(w.root, []string{"resume-argv.json", "board-argv.json"}[index]),
				gate: filepath.Join(gateDir, []string{"r", "b"}[index])}
			gate.done = gate.report + ".done"
			gates = append(gates, gate)
			w.install(fake, executable, map[string]string{"Gate": gate.gate, "Report": gate.report, "Done": gate.done})
		}
		w.recoveryInput(savedElsewhere(saved))
		live := make(map[int]sys.ProcessStart)
		record := func(pid int) {
			t.Helper()
			observed, ok := sys.ReadProcessStarts(w.ctx, []int{pid})
			if !ok || len(observed) != 1 || observed[0].State == 'X' || observed[0].State == 'Z' {
				t.Fatalf("cannot observe live restored process %d", pid)
			}
			live[pid] = observed[0]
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
				w.waitFor(5*time.Second, "restored provider, resume launcher and board to exit", func() bool {
					for pid, start := range live {
						now, ok := sys.ReadProcessStarts(w.ctx, []int{pid})
						if !ok || len(now) != 1 || (now[0].State != 'X' && now[0].SameStart(start)) {
							return false
						}
					}
					return true
				})
				if resumeStarted {
					w.waitFor(5*time.Second, "foreground resume completion stored", func() bool {
						oracle, err := sql.Open("sqlite", readOnlyOracleDSN(w.database()))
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
			w.requireExit(res, 1, "restore that leaves members out")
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
				{"Replaced Agent", "needs_you"}, {"New Agent Name", "needs_you"}, {"No Session", "needs_you"},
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
			record(agent.PID)
			record(board.PID)
			// The board replaces its launcher. The provider's parent still
			// captures the workspace after recording the provider's exit,
			// even when tmux already names the shell as the pane command.
			owner := live[agent.PID].Parent
			record(owner)
			rows := w.tableRows("SELECT launch_owner_pid FROM bindings WHERE identity_id = ? AND runtime_pid = ?",
				records["Exact Agent"], agent.PID)
			if len(rows) != 1 || rows[0]["launch_owner_pid"] != int64(owner) {
				t.Fatalf("provider %d parent %d does not match resume binding %v", agent.PID, owner, rows)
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
			w.requireExit(res, 1, "repeat")
			if len(repeat.Panes) != 0 {
				t.Fatalf("repeat panes = %s", res.Stdout)
			}
			for _, pane := range repeat.Revival {
				if pane["status"] == "started" || pane["status"] == "relaunched" {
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

// restartServer is fixture.restartServer: end this fixture's exact server,
// then start a fresh private one on the same socket with the same pane shell
// and PATH as tmuxtest.Start configures.
func (w *restoreWorld) restartServer() {
	w.t.Helper()
	old, ok := sys.ReadProcessStarts(w.ctx, []int{w.serverPID})
	if !ok || len(old) != 1 {
		w.t.Fatalf("cannot observe server %d", w.serverPID)
	}
	oldPID := w.serverPID
	w.killServer()
	w.waitFor(2*time.Second, "private tmux server to exit before restart", func() bool {
		return !processLive(w.ctx, oldPID, old[0])
	})
	w.server.Run("new-session", "-d", "-s", "e2e", "-x", "160", "-y", "50", "-c", w.workspace, "-e", "PATH="+w.paneEnv, "/bin/sh")
	w.server.Run("set-option", "-g", "default-shell", "/bin/sh")
	w.server.Run("set-option", "-g", "default-command", "exec /bin/sh")
	w.server.Run("set-environment", "-g", "PATH", w.paneEnv)
	w.server.Run("set-option", "-gw", "pane-border-status", "top")
	w.adoptServer()
	w.pane = w.tmuxTrim("display-message", "-p", "-t", "e2e:0.0", "#{pane_id}")
}

// createMockPane stands in for fixture.createMockPane: the TS mock agent only
// gives the pane a live foreground, which an interactive shell also does.
func (w *restoreWorld) createMockPane(name string) string {
	w.t.Helper()
	return w.tmuxTrim("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "e2e", "-n", name, "-c", w.workspace, "/bin/sh -i")
}

// traceCommands is tmux-trace.ts commands(): each call's tmux command name.
func traceCommands(data []byte) []string {
	commands := []string{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		words := strings.Fields(line)
		for i := 0; i < len(words); i++ {
			word := words[i]
			if word == "-S" || word == "-L" || word == "-f" || word == "-c" || word == "-T" {
				i++
				continue
			}
			if strings.HasPrefix(word, "-") {
				continue
			}
			commands = append(commands, word)
			break
		}
	}
	return commands
}

// tableRows reads whole rows, for the TS durable-state comparisons.
// readOnlyOracleDSN opens the state database read-only for test oracles.
// The bounded busy_timeout lets SQLite's busy handler retry a transient
// SQLITE_BUSY or SQLITE_BUSY_RECOVERY while a Core process holds the WAL
// recover lock; with modernc's default of 0 a single overlap failed the read.
func readOnlyOracleDSN(path string) string {
	return "file:" + path + "?mode=ro&_pragma=busy_timeout(5000)"
}

func (w *restoreWorld) tableRows(query string, args ...any) []map[string]any {
	w.t.Helper()
	db, err := sql.Open("sqlite", readOnlyOracleDSN(w.database()))
	if err != nil {
		w.t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.QueryContext(w.ctx, query, args...)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		w.t.Fatal(err)
	}
	var out []map[string]any
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			w.t.Fatal(err)
		}
		row := make(map[string]any, len(columns))
		for i, column := range columns {
			if data, ok := values[i].([]byte); ok {
				values[i] = string(data)
			}
			row[column] = values[i]
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}
	return out
}

// openStore opens the state database for a test's own writes. Programs of the
// test may be writing too, so it waits for its turn as long as the product does;
// without the pragma one overlap fails the write at once (#9700).
func (w *restoreWorld) openStore() *sql.DB {
	w.t.Helper()
	db, err := sql.Open("sqlite", "file:"+w.database()+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		w.t.Fatal(err)
	}
	return db
}

func (w *restoreWorld) exec(statement string, args ...any) {
	w.t.Helper()
	db := w.openStore()
	_, err := db.ExecContext(w.ctx, statement, args...)
	if err := errors.Join(err, db.Close()); err != nil {
		w.t.Fatal(err)
	}
}

func jsonEqual(t *testing.T, label string, got, want any) {
	t.Helper()
	gotText, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	wantText, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	_ = json.Unmarshal(gotText, &a)
	_ = json.Unmarshal(wantText, &b)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("%s:\n got %s\nwant %s", label, gotText, wantText)
	}
}

func TestWorkspaceCaptureRetainsThePreCrashGenerationAfterRestartAndRestoresThatProtectedLayoutByDefault(t *testing.T) {
	withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
		panes := []string{w.pane}
		for index := 1; index < 4; index++ {
			panes = append(panes, w.createMockPane(fmt.Sprintf("recovery-%d", index)))
		}
		w.tmux("rename-session", "-t", "e2e", "pre-crash")
		for index, pane := range panes {
			w.nameCaptured(restoreRun{pane: pane}, nil, fmt.Sprintf("Recovery %d", index))
		}
		rich := w.readSnapshot()
		var agents int
		for _, pane := range asMaps(rich["panes"]) {
			if pane["identity"] != nil {
				agents++
			}
		}
		if len(asMaps(rich["panes"])) != 4 || agents != 4 {
			t.Fatalf("rich snapshot panes=%d agents=%d", len(asMaps(rich["panes"])), agents)
		}
		richBytes := w.readFile(w.snapshotPath())
		digest := digestHex(richBytes)
		richFile := filepath.Join(filepath.Dir(w.snapshotPath()), "auto-"+digest+".json")
		if !bytes.Equal(w.readFile(richFile), richBytes) {
			t.Fatal("automatic generation differs from latest")
		}
		oldPID := w.serverPID
		w.restartServer()
		if w.serverPID == oldPID {
			t.Fatal("server not restarted")
		}
		w.nameCaptured(restoreRun{}, nil, "After Restart")
		if n := len(asMaps(w.readSnapshot()["panes"])); n != 1 {
			t.Fatalf("latest panes after restart = %d", n)
		}
		var listing struct{ Snapshots []map[string]any }
		w.requireOK(w.runJSON(restoreRun{}, &listing, "workspace", "ls", "--socket", w.socket), "ls")
		first := listing.Snapshots[0]
		if first["panes"] != float64(1) || first["agents"] != float64(1) || first["shrink"] != true || first["protected"] != false {
			t.Fatalf("newest generation = %v", first)
		}
		var protected map[string]any
		for _, entry := range listing.Snapshots {
			if entry["generation"] == "g:"+digest {
				protected = entry
			}
		}
		if protected == nil || protected["panes"] != float64(4) || protected["agents"] != float64(4) ||
			protected["protected"] != true || protected["shrink"] != false {
			t.Fatalf("protected generation = %v", protected)
		}
		if !bytes.Equal(w.readFile(richFile), richBytes) {
			t.Fatal("protected generation changed")
		}
		var preview struct {
			Generation string
			Snapshot   map[string]any
		}
		w.requireOK(w.runJSON(restoreRun{outside: true}, &preview, "workspace", "show", "--socket", w.socket), "show")
		if preview.Generation != "g:"+digest {
			t.Fatalf("preview generation = %q", preview.Generation)
		}
		jsonEqual(t, "preview snapshot", preview.Snapshot, rich)
		var restored struct {
			layoutRestore
			Generation string
		}
		w.requireOK(w.runJSON(restoreRun{outside: true}, &restored, "workspace", "restore", "--layout-only", "--socket", w.socket), "restore")
		index := restored.session("pre-crash")
		if restored.Generation != "g:"+digest || index < 0 || restored.Sessions[index].Action != "created" {
			t.Fatalf("restore = %+v", restored)
		}
		var count int
		for _, name := range strings.Split(w.tmuxTrim("list-panes", "-t", "pre-crash", "-a", "-F", "#{session_name}"), "\n") {
			if name == "pre-crash" {
				count++
			}
		}
		if count != 4 {
			t.Fatalf("pre-crash panes = %d", count)
		}
		if !bytes.Equal(w.readFile(richFile), richBytes) {
			t.Fatal("protected generation changed by restore")
		}
	})
}

func TestWorkspaceCapturePreviewsCurrentDurableResumeStateWithoutChangingLayoutSnapshotOrIdentityData(t *testing.T) {
	withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
		var bound struct{ ID string }
		w.nameCaptured(restoreRun{}, &bound, "Preview Old Name")
		original := w.readSnapshot()
		synthetic := w.readSnapshot()
		sessions := synthetic["sessions"].([]any)
		synthetic["sessions"] = append(sessions, map[string]any{"id": "$999999", "name": "Preview Missing Session",
			"windows": asMaps(original["sessions"])[0]["windows"]})
		w.requireOK(w.runJSON(restoreRun{}, nil, "rename", "Preview Old Name", "Preview Current Name"), "rename")
		// The recovery input intentionally predates the current name/preferences.
		w.recoveryInput(synthetic)
		// workspace-snapshot.e2e.test.ts:505-509, verbatim.
		w.exec(`INSERT INTO identity_session_preferences
          (identity_id, preferred_harness, remembered_harness, runtime_mode, provider_session_id, resume_pending_at_ms, channel)
          VALUES (?, 'codex', 'codex', 'independent', 'current-conversation', 2, 1)
          ON CONFLICT(identity_id) DO UPDATE SET preferred_harness='codex', remembered_harness='codex', runtime_mode='independent',
          provider_session_id='current-conversation', resume_pending_at_ms=2, channel=1`, bound.ID)
		preferences := func() []map[string]any {
			return w.tableRows("SELECT * FROM identity_session_preferences WHERE identity_id=?", bound.ID)
		}
		before := preferences()
		snapshotBytes := w.readFile(w.snapshotPath())
		topologyFormat := []string{"list-panes", "-a", "-F", "#{session_id}:#{window_id}:#{window_layout}:#{pane_id}:#{pane_pid}:#{pane_current_path}"}
		beforeTopology := w.tmux(topologyFormat...)
		trace := filepath.Join(w.root, "tmux-command-trace.log")
		if err := os.WriteFile(trace, nil, 0600); err != nil {
			t.Fatal(err)
		}
		w.tmuxWrapper(restoreTmuxConfig{Trace: trace})
		var result struct {
			Snapshot map[string]any
			Sessions []map[string]any
			Panes    []map[string]any
		}
		show := w.runJSON(restoreRun{outside: true}, &result, "workspace", "show", "--socket", w.socket)
		defer func() {
			if !t.Failed() {
				return
			}
			t.Logf("original workspace show stderr: %q", show.Stderr)
			w.logTrace(trace)
			if w.rt.name == "go" {
				ctx, cancel := context.WithTimeout(w.ctx, CaptureBudget)
				defer cancel()
				client := tmux.Client{Path: filepath.Join(w.wrapperDir, "tmux"), Process: process.Runner{}}
				names, err := client.WorkspaceSessionNames(ctx, w.socket)
				t.Logf("post-failure WorkspaceSessionNames: names=%q error=%v", names, err)
			}
		}()
		w.requireOK(show, "show")
		jsonEqual(t, "preview snapshot", result.Snapshot, synthetic)
		var wantSessions []any
		for _, session := range asMaps(original["sessions"]) {
			wantSessions = append(wantSessions, map[string]any{"session": session["id"], "action": "name_in_use"})
		}
		wantSessions = append(wantSessions, map[string]any{"session": "$999999", "action": "create"})
		jsonEqual(t, "preview sessions", result.Sessions, wantSessions)
		var pane map[string]any
		for _, entry := range result.Panes {
			if entry["pane"] == w.pane {
				pane = entry
			}
		}
		identity, _ := pane["identity"].(map[string]any)
		resume, _ := pane["resume"].(map[string]any)
		if pane == nil || pane["action"] != "resumable" || identity["id"] != bound.ID || identity["name"] != "Preview Current Name" ||
			identity["channel"] != true || resume["session"] != "current-conversation" || resume["resumePendingAtMs"] != float64(2) {
			t.Fatalf("preview pane = %v", pane)
		}
		if commands := traceCommands(w.readFile(trace)); !slices.Equal(commands, []string{"list-sessions"}) {
			t.Fatalf("tmux commands = %q", commands)
		}
		if !bytes.Equal(w.readFile(w.snapshotPath()), snapshotBytes) || w.tmux(topologyFormat...) != beforeTopology {
			t.Fatal("preview changed the snapshot or layout")
		}
		jsonEqual(t, "preferences", preferences(), before)
		w.exec("UPDATE identity_session_preferences SET stale_at_ms=3 WHERE identity_id=?", bound.ID)
		human := w.run(restoreRun{}, "workspace", "show", "--socket", w.socket)
		w.requireOK(human, "human show")
		if !strings.Contains(string(human.Stdout), "stale remembered session") || strings.Contains(string(human.Stdout), "--retry") {
			t.Fatalf("human show = %q", human.Stdout)
		}
		if !bytes.Equal(w.readFile(w.snapshotPath()), snapshotBytes) {
			t.Fatal("human preview changed the snapshot")
		}
	})
}

func TestWorkspaceCaptureUnicodeTopologyUnderCAndPreservesRecoveryStateOnMultilineRefusal(t *testing.T) {
	withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
		session, window := "日本語 café", "窓 λ"
		cwd := filepath.Join(w.workspace, "雪 café")
		if err := os.Mkdir(cwd, 0700); err != nil {
			t.Fatal(err)
		}
		pane := w.tmuxTrim("-u", "new-session", "-d", "-P", "-F", "#{pane_id}", "-s", session, "-n", window, "-c", cwd, "sleep", "300")
		var bound struct{ ID string }
		w.nameCaptured(restoreRun{locale: "C"}, &bound, "C Locale Seat 雪")
		snapshot := w.readSnapshot()
		var own, recorded map[string]any
		for _, value := range asMaps(snapshot["panes"]) {
			switch value["id"] {
			case w.pane:
				own = value
			case pane:
				recorded = value
			}
		}
		identity, _ := own["identity"].(map[string]any)
		if identity["id"] != bound.ID || identity["name"] != "C Locale Seat 雪" {
			t.Fatalf("own identity = %v", own)
		}
		var saved map[string]any
		for _, value := range asMaps(snapshot["sessions"]) {
			if value["name"] == session {
				saved = value
			}
		}
		if saved == nil {
			t.Fatal("Unicode session not captured")
		}
		link := asMaps(saved["windows"])[0]
		var windowName any
		for _, value := range asMaps(snapshot["windows"]) {
			if value["id"] == link["window"] {
				windowName = value["name"]
			}
		}
		if windowName != window || recorded == nil || recorded["cwd"] != cwd {
			t.Fatalf("window %v, pane %v", windowName, recorded)
		}
		snapshotBytes := w.readFile(w.snapshotPath())
		durable := func() map[string][]map[string]any {
			return map[string][]map[string]any{
				"identities":  w.tableRows("SELECT * FROM identities ORDER BY id"),
				"bindings":    w.tableRows("SELECT * FROM bindings ORDER BY id"),
				"preferences": w.tableRows("SELECT * FROM identity_session_preferences ORDER BY identity_id"),
			}
		}
		before := durable()
		var preview struct{ Sessions []map[string]any }
		w.requireOK(w.runJSON(restoreRun{outside: true, locale: "C"}, &preview, "workspace", "show", "--socket", w.socket), "show")
		var want []any
		for _, value := range asMaps(snapshot["sessions"]) {
			want = append(want, map[string]any{"session": value["id"], "action": "name_in_use"})
		}
		jsonEqual(t, "preview sessions", preview.Sessions, want)
		if !bytes.Equal(w.readFile(w.snapshotPath()), snapshotBytes) {
			t.Fatal("preview changed the snapshot")
		}
		jsonEqual(t, "durable state", durable(), before)
		multiline := filepath.Join(w.workspace, "unsupported\npath")
		if err := os.Mkdir(multiline, 0700); err != nil {
			t.Fatal(err)
		}
		w.tmux("new-window", "-d", "-t", saved["id"].(string), "-c", multiline, "sleep", "300")
		// An admitted idempotent binding event attempts capture. Literal multiline
		// topology is unsupported; it must preserve the previous recovery document.
		w.requireOK(w.runJSON(restoreRun{locale: "C"}, nil, "name", "C Locale Seat 雪", "-s"), "repeat name")
		if !bytes.Equal(w.readFile(w.snapshotPath()), snapshotBytes) {
			t.Fatal("multiline capture replaced the snapshot")
		}
		after := durable()
		jsonEqual(t, "identities", after["identities"], before["identities"])
		jsonEqual(t, "preferences", after["preferences"], before["preferences"])
		// The successful binding event owns a verification timestamp touch;
		// unsupported capture must not change binding identity/runtime fields.
		withoutVerification := func(rows []map[string]any) []map[string]any {
			for _, row := range rows {
				delete(row, "last_verified_at")
			}
			return rows
		}
		jsonEqual(t, "bindings", withoutVerification(after["bindings"]), withoutVerification(before["bindings"]))
	})
}

func TestWorkspaceCaptureLinkedLayoutsAndExactIdentitiesThenReflectsCommittedUnbind(t *testing.T) {
	withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
		w.tmux("new-session", "-d", "-s", "linked")
		w.tmux("link-window", "-s", "e2e:0", "-t", "linked:9")
		var bound struct{ ID string }
		w.nameCaptured(restoreRun{}, &bound, "Snapshot Seat")
		snapshot := w.readSnapshot()
		server := snapshot["server"].(map[string]any)
		process := server["process"].(map[string]any)
		if snapshot["version"] != float64(1) || server["socket"] != w.socket || process["pid"] != float64(w.serverPID) || process["start"] == "" {
			t.Fatalf("snapshot server = %v", server)
		}
		var pane map[string]any
		for _, value := range asMaps(snapshot["panes"]) {
			if value["id"] == w.pane {
				pane = value
			}
		}
		identity, _ := pane["identity"].(map[string]any)
		if identity["id"] != bound.ID || identity["name"] != "Snapshot Seat" || identity["lifetime"] != "saved" ||
			pane["cwd"] != w.workspace || pane["command"] != nil {
			t.Fatalf("pane = %v", pane)
		}
		active := make(map[any]bool)
		for _, window := range asMaps(snapshot["windows"]) {
			if window["activePane"] == w.pane {
				active[window["id"]] = true
			}
			if window["layout"] == "" || window["visibleLayout"] == "" || window["width"].(float64) <= 0 || window["height"].(float64) <= 0 {
				t.Fatalf("window = %v", window)
			}
		}
		var links []map[string]any
		for _, session := range asMaps(snapshot["sessions"]) {
			for _, link := range asMaps(session["windows"]) {
				if active[link["window"]] {
					links = append(links, link)
				}
			}
		}
		if len(links) != 2 || links[0]["window"] != links[1]["window"] || len(active) != 1 {
			t.Fatalf("links = %v", links)
		}
		if info, err := os.Stat(w.snapshotPath()); err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("snapshot mode: %v %v", info, err)
		}
		w.requireOK(w.runJSON(restoreRun{}, nil, "unbind"), "unbind")
		for _, value := range asMaps(w.readSnapshot()["panes"]) {
			if value["id"] == w.pane && value["identity"] != nil {
				t.Fatalf("identity kept after unbind: %v", value)
			}
		}
		var shown struct{ Identity map[string]any }
		w.requireOK(w.runJSON(restoreRun{}, &shown, "identity", "show", "Snapshot Seat"), "identity show")
		if shown.Identity["id"] != bound.ID || shown.Identity["lifetime"] != "saved" {
			t.Fatalf("identity = %v", shown.Identity)
		}
	})
}

func TestWorkspaceCaptureKeepsBytesWhileDisabledAndCapturesEventsEvenWithIntervalZero(t *testing.T) {
	withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
		w.nameCaptured(restoreRun{}, nil, "Snapshot Policy")
		before := w.readFile(w.snapshotPath())
		w.requireOK(w.runJSON(restoreRun{}, nil, "config", "set", "--global", "workspace.snapshotEnabled", "false"), "disable")
		w.requireOK(w.runJSON(restoreRun{}, nil, "unbind"), "unbind")
		if !bytes.Equal(w.readFile(w.snapshotPath()), before) {
			t.Fatal("disabled capture changed the snapshot")
		}
		w.requireOK(w.runJSON(restoreRun{}, nil, "config", "set", "--global", "workspace.snapshotIntervalMs", "0"), "interval")
		w.requireOK(w.runJSON(restoreRun{}, nil, "config", "set", "--global", "workspace.snapshotEnabled", "true"), "enable")
		w.requireOK(w.runJSON(restoreRun{}, nil, "name", "Snapshot Policy"), "rename")
		w.requireOK(w.runJSON(restoreRun{}, nil, "unbind"), "unbind again")
		for _, value := range asMaps(w.readSnapshot()["panes"]) {
			if value["id"] == w.pane && value["identity"] != nil {
				t.Fatalf("identity kept after unbind: %v", value)
			}
		}
	})
}

// submitForeground types one Core command into an explicit fixture pane and
// records its exit status, as workspace-snapshot.e2e.test.ts submitForeground.
func (w *restoreWorld) submitForeground(pane string, args []string, status string, env ...string) {
	w.t.Helper()
	words := []string{"env", w.rt.homeKey + "=" + w.globalDir}
	words = append(words, env...)
	words = append(words, w.rt.executable)
	words = append(words, args...)
	quoted := make([]string, len(words))
	for i, word := range words {
		quoted[i] = shellWord(word)
	}
	w.tmux("send-keys", "-t", pane, "-l", strings.Join(quoted, " ")+"; printf '%s' \"$?\" > "+shellWord(status))
	w.tmux("send-keys", "-t", pane, "Enter")
}

// waitForFileContent is wait-for-file.js: the first non-empty content.
func (w *restoreWorld) waitForFileContent(path, label string) string {
	w.t.Helper()
	var content []byte
	w.waitFor(10*time.Second, label, func() bool {
		data, err := os.ReadFile(path)
		content = data
		return err == nil && len(data) != 0
	})
	return string(content)
}

func (w *restoreWorld) snapshotPane(id string) map[string]any {
	w.t.Helper()
	for _, pane := range asMaps(w.readSnapshot()["panes"]) {
		if pane["id"] == id {
			return pane
		}
	}
	return nil
}

// macOS /bin/sh runs bash in sh mode, which tmux reports as bash.
func shCommandName() string {
	if goruntime.GOOS == "darwin" {
		return "bash"
	}
	return "sh"
}

func TestWorkspaceCaptureRecordsArbitraryForegroundExtensionsWithLiteralArgsAndExcludesAnEndedOwner(t *testing.T) {
	withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
		w.nameCaptured(restoreRun{}, nil, "Before Dispatch")
		directory := filepath.Join(w.root, "extension-bin")
		if err := os.Mkdir(directory, 0700); err != nil {
			t.Fatal(err)
		}
		gateDir, err := os.MkdirTemp("", "g3x-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(gateDir) })
		gate := restoreGate{report: filepath.Join(w.root, "extension-ready"), gate: filepath.Join(gateDir, "x"),
			done: filepath.Join(w.root, "extension-ended")}
		fake := w.restoreProgram("fake", restoreGatedFakeSource)
		data, err := os.ReadFile(fake)
		if err == nil {
			err = os.WriteFile(filepath.Join(directory, "tmt-workspace-example"), data, 0700)
		}
		if err != nil {
			t.Fatal(err)
		}
		config, _ := json.Marshal(map[string]string{"Gate": gate.gate, "Report": gate.report, "Done": gate.done})
		if err := os.WriteFile(filepath.Join(directory, "tmt-workspace-example.json"), config, 0600); err != nil {
			t.Fatal(err)
		}
		words := []string{"env", "PATH=" + directory + ":" + w.paneEnv, w.rt.homeKey + "=" + w.globalDir, w.rt.executable,
			"workspace-example", "ui", "--tabs=agents,requests", "literal $(data)"}
		for i, word := range words {
			words[i] = shellWord(word)
		}
		previous := w.readFile(w.snapshotPath())
		pane := w.tmuxTrim("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "e2e", "-n", "external", "-c", w.workspace,
			strings.Join(words, " ")+"; exec /bin/sh")
		// Keep a live shell after the extension exits. A dead remain-on-exit
		// pane has no current cwd and cannot form a valid recovery snapshot.
		panePID := w.tmuxTrim("display-message", "-p", "-t", pane, "#{pane_pid}")
		w.waitFor(5*time.Second, "external foreground ready", func() bool {
			_, err := os.Stat(gate.report)
			return err == nil
		})
		owner := w.readReport(gate.report).PID
		ownerStart, ok := sys.ReadProcessStarts(w.ctx, []int{owner})
		if !ok || len(ownerStart) != 1 {
			t.Fatalf("cannot observe extension owner %d", owner)
		}
		// Dispatch writes only an advisory marker. Snapshot IO waits for the next
		// eligible event, which independently verifies native owner evidence.
		if !bytes.Equal(w.readFile(w.snapshotPath()), previous) {
			t.Fatal("dispatch rewrote the snapshot")
		}
		// Native tmux/workspace.rs proves the owner's ancestry in-process and
		// never starts ps for it; a counting ps on PATH records any that run.
		psCalls, removePS := w.countingPS()
		// Repeating this exact binding is an admitted native event.
		w.requireOK(w.runJSON(restoreRun{}, nil, "name", "Before Dispatch"), "repeat name")
		if calls := w.readFile(psCalls); len(calls) != 0 {
			t.Fatalf("the capture ran ps: %q", calls)
		}
		removePS()
		command, _ := w.snapshotPane(pane)["command"].(map[string]any)
		ownerRecord, _ := command["owner"].(map[string]any)
		jsonEqual(t, "recorded argv", command["argv"], []any{"tmt", "workspace-example", "ui", "--tabs=agents,requests", "literal $(data)"})
		if ownerRecord["pid"] != float64(owner) {
			t.Fatalf("recorded owner = %v, want %d", ownerRecord, owner)
		}
		if err := gate.release(); err != nil {
			t.Fatal(err)
		}
		if got := w.waitForFileContent(gate.done, "extension ended"); got != "done" {
			t.Fatalf("done = %q", got)
		}
		w.waitFor(5*time.Second, "external owner ended", func() bool { return !processLive(w.ctx, owner, ownerStart[0]) })
		want := panePID + "|0|" + shCommandName() + "|" + w.workspace
		w.waitFor(5*time.Second, "surviving shell owns the same recoverable pane", func() bool {
			return w.tmuxTrim("display-message", "-p", "-t", pane, "#{pane_pid}|#{pane_dead}|#{pane_current_command}|#{pane_current_path}") == want
		})
		w.requireOK(w.runJSON(restoreRun{}, nil, "unbind"), "unbind")
		refreshed := w.readSnapshot()
		for _, value := range asMaps(refreshed["panes"]) {
			if value["id"] == w.pane && value["identity"] != nil {
				t.Fatalf("identity kept after unbind: %v", value)
			}
			if value["id"] == pane && value["cwd"] != w.workspace {
				t.Fatalf("extension pane cwd = %v", value["cwd"])
			}
			if command, ok := value["command"].(map[string]any); ok && command["owner"].(map[string]any)["pid"] == float64(owner) {
				t.Fatalf("ended owner still recorded: %v", value)
			}
		}
	})
}

func TestWorkspaceCaptureClearsTheExactExternalMarkerAfterFailedExecAndPreservesTheBoundIdentity(t *testing.T) {
	withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
		pane := w.createShellPane("snapshot-exec-failure")
		var bound struct{ ID string }
		w.requireOK(w.runJSON(restoreRun{pane: pane}, &bound, "name", "Snapshot Failure", "-s"), "name")
		directory := filepath.Join(w.root, "broken-extension")
		if err := os.Mkdir(directory, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, "tmt-workspace-broken"), []byte("#!/nonexistent-workspace-interpreter\n"), 0700); err != nil {
			t.Fatal(err)
		}
		// Absence cannot pass if marker preparation silently skipped: failed exec
		// can clear only the exact marker it replaced this old value with.
		w.tmux("set-option", "-p", "-t", pane, w.option("workspace-command"), "previous-dispatch")
		status := filepath.Join(w.root, "failed-exec.status")
		w.submitForeground(pane, []string{"workspace-broken", "literal argument"}, status, "PATH="+directory+":"+w.paneEnv)
		if got := w.waitForFileContent(status, "failed extension exec settled"); got != "1" {
			t.Fatalf("status = %q", got)
		}
		if got := w.tmuxTrim("show-options", "-p", "-qv", "-t", pane, w.option("workspace-command")); got != "" {
			t.Fatalf("marker = %q", got)
		}
		recorded := w.snapshotPane(pane)
		identity, _ := recorded["identity"].(map[string]any)
		if recorded["command"] != nil || identity["id"] != bound.ID || identity["name"] != "Snapshot Failure" {
			t.Fatalf("recorded pane = %v", recorded)
		}
		var whoami map[string]any
		w.requireOK(w.runJSON(restoreRun{pane: pane}, &whoami, "whoami"), "whoami")
		if whoami["id"] != bound.ID {
			t.Fatalf("whoami = %v", whoami)
		}
	})
}

func TestWorkspaceRefreshCapturesAManualLayoutEditOnlyAfterTheConfiguredIntervalWithZeroRetainingEventOnlyMode(t *testing.T) {
	withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
		w.nameCaptured(restoreRun{}, nil, "Refresh Seat")
		shell := w.createShellPane("refresh-command-shell")
		// A large server is where a capture costs a caller real time.
		for index := range 60 {
			w.createShellPane(fmt.Sprintf("refresh-bulk-%d", index))
		}
		initial := w.readSnapshot()
		originalWindow := w.snapshotPane(w.pane)["window"].(string)
		w.tmux("rename-window", "-t", originalWindow, "manual-edit")
		// Controlled timestamp avoids waiting for a real clock interval.
		initial["capturedAtMs"] = time.Now().UnixMilli() + 60_000
		fresh := w.recoveryInput(initial)
		sequence := 0
		// A changing command and a talk-to-pane command keep the snapshot fresh.
		refreshing := []string{"check", w.pane, "1", "--json"}
		// Pure reads are extensions' hot paths and never wait for a capture.
		reads := [][]string{{"identity", "list", "--json"}, {"room", "list", "--json"}, {"ls", "--json"}}
		run := func(args []string) {
			t.Helper()
			status := filepath.Join(w.root, fmt.Sprintf("refresh-status-%d", sequence))
			sequence++
			w.submitForeground(shell, args, status)
			if got := w.waitForFileContent(status, "inspection command settled"); got != "0" {
				t.Fatalf("%v status = %q", args, got)
			}
		}
		run(refreshing)
		if !bytes.Equal(w.readFile(w.snapshotPath()), fresh) {
			t.Fatal("a fresh snapshot was replaced before its interval")
		}
		initial["capturedAtMs"] = 1
		stale := w.recoveryInput(initial)
		for _, read := range reads {
			run(read)
			if !bytes.Equal(w.readFile(w.snapshotPath()), stale) {
				t.Fatalf("%v refreshed the snapshot", read)
			}
		}
		run(refreshing)
		updated := w.readSnapshot()
		var windowName any
		for _, window := range asMaps(updated["windows"]) {
			if window["id"] == originalWindow {
				windowName = window["name"]
			}
		}
		identity, _ := w.snapshotPane(w.pane)["identity"].(map[string]any)
		if updated["capturedAtMs"].(float64) <= 1 || len(asMaps(updated["panes"])) < len(asMaps(initial["panes"]))+60 ||
			windowName != "manual-edit" || identity["name"] != "Refresh Seat" {
			t.Fatalf("refreshed snapshot: captured=%v panes=%d window=%v identity=%v", updated["capturedAtMs"],
				len(asMaps(updated["panes"])), windowName, identity)
		}
		w.requireOK(w.run(restoreRun{}, "config", "set", "--global", "workspace.snapshotIntervalMs", "0"), "interval")
		updated["capturedAtMs"] = 1
		eventOnly := w.recoveryInput(updated)
		w.tmux("rename-window", "-t", originalWindow, "event-only-edit")
		run(refreshing)
		if !bytes.Equal(w.readFile(w.snapshotPath()), eventOnly) {
			t.Fatal("interval zero refreshed on a command")
		}
		w.requireOK(w.run(restoreRun{}, "unbind"), "unbind")
		windowName = nil
		for _, window := range asMaps(w.readSnapshot()["windows"]) {
			if window["id"] == originalWindow {
				windowName = window["name"]
			}
		}
		if windowName != "event-only-edit" {
			t.Fatalf("event capture window name = %v", windowName)
		}
	})
}

func TestWorkspaceRefreshDoesNotTrustInheritedPaneCoordinatesFromAProcessOutsideItsNativeAncestry(t *testing.T) {
	withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
		w.nameCaptured(restoreRun{}, nil, "Ancestor Seat")
		prior := w.readSnapshot()
		prior["capturedAtMs"] = 1
		snapshotBytes := w.recoveryInput(prior)
		result := w.runJSON(restoreRun{}, nil, "identity", "list")
		if result.ExitCode != 0 || len(result.Stderr) != 0 {
			t.Fatalf("identity list = %d %q", result.ExitCode, result.Stderr)
		}
		if !bytes.Equal(w.readFile(w.snapshotPath()), snapshotBytes) {
			t.Fatal("a process outside the pane ancestry refreshed the snapshot")
		}
	})
}

// Native tmux/workspace_restore/tests.rs:549
// owned_window_layout_detection_is_fenced_and_precedes_application, through
// the CLI. The created pane is moved to another window just
// before the restore reads its window's live layout, so the window_id fence
// refuses the read on native and on Go. Both then apply nothing and still
// release the size override: native window() releases on every exit path
// (tmux/workspace_restore.rs:846-848, :862) with one server-fenced command
// (release_window_size, :983-998). Decided (Ben, 2026-12-07): per native.
// A respawned pane cannot be a pair: native's read is fenced on window_id
// only and succeeds there, Go's also on the pane.
func TestWorkspaceRestoreReleasesTheWindowSizeAfterItsLayoutReadIsRefused(t *testing.T) {
	input := restoreLayoutInputs[0]
	withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
		w.name("Refused Layout Read")
		saved := w.readSnapshot()
		asMaps(saved["sessions"])[0]["name"] = "refused-read"
		window := asMaps(saved["windows"])[0]
		window["layout"], window["visibleLayout"] = input.layout, input.layout
		window["width"], window["height"], window["activePane"] = input.width, input.height, input.activePane
		var panes []any
		for _, pane := range input.panes {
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
		w.recoveryInput(savedElsewhere(saved))
		trace, broken := filepath.Join(w.root, "restore-trace.log"), filepath.Join(w.root, "broken-fence.json")
		w.tmuxWrapper(restoreTmuxConfig{Trace: trace, TraceOutput: true, BreakLayout: broken, Socket: w.socket})
		var result layoutRestore
		res := w.runJSON(restoreRun{outside: true, locale: "C"}, &result, "workspace", "restore", "--layout-only", "--socket", w.socket)
		var moved struct{ Pane, Window string }
		if data, err := os.ReadFile(broken); err != nil || json.Unmarshal(data, &moved) != nil || moved.Window == "" {
			w.logTrace(trace)
			t.Fatalf("the layout read never reached the fixture: %v; restore = %d %s %s", err, res.ExitCode, res.Stdout, res.Stderr)
		}
		index := result.session("refused-read")
		if res.ExitCode != 1 || result.Status != "partial" || index < 0 || result.Sessions[index].Action != "partial" || len(result.Failures) != 1 {
			w.logTrace(trace)
			t.Fatalf("restore after a refused layout read = %d %s %s", res.ExitCode, res.Stdout, res.Stderr)
		}
		traced := decodeTrace(w.readFile(trace))
		if !strings.Contains(traced, "window_layout") || strings.Contains(traced, "select-layout") {
			t.Fatalf("trace after a refused layout read:\n%s", traced)
		}
		if got := w.tmuxTrim("-u", "display-message", "-p", "-t", moved.Pane, "#{window_id}"); got == moved.Window {
			t.Fatalf("fixture did not move %s out of %s", moved.Pane, moved.Window)
		}
		if got := w.tmuxTrim("-u", "show-options", "-wqv", "-t", moved.Window, "window-size"); got != "" {
			t.Fatalf("window-size of %s after the refused restore = %q, want released\n%s", moved.Window, got, traced)
		}
	})
}

func TestWorkspaceRestoreRefusesStartupAfterItsCreatedShellIsReplacedAndPreservesThatLiveProcess(t *testing.T) {
	withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
		w.nameCaptured(restoreRun{}, nil, "Startup Guard Anchor")
		saved := w.readSnapshot()
		for _, session := range asMaps(saved["sessions"]) {
			session["name"] = "guard-" + session["name"].(string)
		}
		panes := asMaps(saved["panes"])
		for _, pane := range panes {
			pane["identity"], pane["command"] = nil, nil
		}
		panes[0]["command"] = map[string]any{"argv": []any{"tmt", "workspace-refused", "ui"}, "owner": saved["server"].(map[string]any)["process"]}
		launched := filepath.Join(w.root, "unexpected-launch")
		if err := os.WriteFile(filepath.Join(w.wrapperDir, "tmt-workspace-refused"), []byte("#!/bin/sh\nprintf started > "+shellWord(launched)+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		replacement := filepath.Join(w.root, "replacement.json")
		w.tmuxWrapper(restoreTmuxConfig{Respawn: replacement, Socket: w.socket})
		w.recoveryInput(savedElsewhere(saved))
		var replaced struct {
			Pane string
			PID  int
		}
		var start sys.ProcessStart
		defer func() {
			if replaced.Pane == "" {
				if data, err := os.ReadFile(replacement); err == nil {
					_ = json.Unmarshal(data, &replaced)
				}
			}
			if replaced.Pane != "" {
				w.tmux("kill-pane", "-t", replaced.Pane)
				if start.Seconds != 0 {
					w.waitFor(2*time.Second, "owned replacement process cleaned up", func() bool { return !processLive(w.ctx, replaced.PID, start) })
				}
			}
		}()
		var result fullRestore
		res := w.runJSON(restoreRun{outside: true}, &result, "workspace", "restore", "--socket", w.socket)
		if res.ExitCode != 1 || result.Status != "partial" || len(result.Revival) == 0 || result.Revival[0]["status"] != "needs_you" {
			t.Fatalf("restore = %d %s %s", res.ExitCode, res.Stdout, res.Stderr)
		}
		if err := json.Unmarshal(w.readFile(replacement), &replaced); err != nil {
			t.Fatal(err)
		}
		observed, ok := sys.ReadProcessStarts(w.ctx, []int{replaced.PID})
		if !ok || len(observed) != 1 || observed[0].State == 'X' || observed[0].State == 'Z' {
			t.Fatalf("replacement process %d is not running", replaced.PID)
		}
		start = observed[0]
		if got := w.tmuxTrim("display-message", "-p", "-t", replaced.Pane, "#{pane_pid}"); got != strconv.Itoa(replaced.PID) {
			t.Fatalf("replacement pane pid = %q, want %d", got, replaced.PID)
		}
		if _, err := os.Stat(launched); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("refused command launched: %v", err)
		}
	})
}

// Native reads topology as raw formats joined by __TMT_FIELD_4f1c__ and split
// on newlines, so a value holding either refuses the capture and the previous
// latest.json stays byte-identical.
func TestWorkspaceCaptureRefusesAValueThatBreaksTheRawTopologyRow(t *testing.T) {
	for _, row := range []struct {
		name     string
		breakRow func(w *restoreWorld)
	}{
		{"newline-cwd", func(w *restoreWorld) {
			directory := filepath.Join(w.workspace, "line\nbreak")
			if err := os.Mkdir(directory, 0700); err != nil {
				w.t.Fatal(err)
			}
			w.tmux("new-window", "-d", "-t", "e2e", "-c", directory, "sleep", "300")
		}},
		{"separator-window-name", func(w *restoreWorld) {
			w.tmux("new-window", "-d", "-t", "e2e", "-n", "left__TMT_FIELD_4f1c__right", "-c", w.workspace, "sleep", "300")
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
				w.nameCaptured(restoreRun{}, nil, "Raw Row Seat")
				before := w.readFile(w.snapshotPath())
				if len(asMaps(w.readSnapshot()["windows"])) != 1 {
					t.Fatal("unexpected starting topology")
				}
				row.breakRow(w)
				w.requireOK(w.runJSON(restoreRun{}, nil, "name", "Raw Row Seat", "-s"), "repeat name")
				if !bytes.Equal(w.readFile(w.snapshotPath()), before) {
					t.Fatalf("capture replaced latest.json:\n%s", w.readFile(w.snapshotPath()))
				}
			})
		})
	}
}

// A restored pane reports an empty directory while it is still in tmux's fork
// (#7162, native 3f2e157862 settle_cwd). Both runtimes re-read it until it
// settles; one that never settles stops the restore with the last path after
// the 2 s settle bound, in the same words on both.
func TestWorkspaceRestoreWaitsForARestoredPaneDirectoryAndRefusesOneThatNeverSettles(t *testing.T) {
	refusals := map[string]string{}
	for _, fault := range []string{"cwd-late", "cwd-never"} {
		t.Run(fault, func(t *testing.T) {
			withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
				w.name("Directory Settle")
				w.recoveryInput(w.twoMissingLinkedSessions())
				trace := filepath.Join(w.root, "restore-cwd.log")
				w.tmuxWrapper(restoreTmuxConfig{Fault: fault, FaultTrace: trace})
				var result layoutRestore
				started := time.Now()
				res := w.runJSON(restoreRun{outside: true, locale: "C"}, &result, "workspace", "restore", "--layout-only", "--socket", w.socket)
				elapsed := time.Since(started)
				reads := strings.Count(string(w.readFile(trace)), "pane_current_path")
				if fault == "cwd-late" {
					if res.ExitCode != 0 || result.Status != "completed" || reads < 4 {
						t.Fatalf("late directory = %d %s %s after %d reads", res.ExitCode, res.Stdout, res.Stderr, reads)
					}
					return
				}
				text := string(res.Stdout) + string(res.Stderr)
				const marker = "A restored pane opened in  instead of "
				at := strings.Index(text, marker)
				if res.ExitCode == 0 || at < 0 || elapsed < 2*time.Second || reads < 2 {
					t.Fatalf("never-settling directory = %d %s %s after %d reads in %s", res.ExitCode, res.Stdout, res.Stderr, reads, elapsed)
				}
				line := text[at:]
				if end := strings.IndexAny(line, "\"\n"); end >= 0 {
					line = line[:end]
				}
				refusals[w.rt.name] = strings.ReplaceAll(line, w.root, "<root>")
			})
		})
	}
}

// restoreScriptedClaudeSource is the scripted parent of native
// examples/claude-hook-fixture.rs that case 891 uses: it runs each scenario
// step against the pinned CLI, holding at a checkpoint until released, and
// stages its {code, stdout, stderr} report. No provider is involved.
const restoreScriptedClaudeSource = `package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"time"
)

type step struct {
	Args       []string        ` + "`json:\"args\"`" + `
	Input      json.RawMessage ` + "`json:\"input\"`" + `
	Checkpoint string          ` + "`json:\"checkpoint\"`" + `
}

func main() {
	if len(os.Args) != 4 {
		os.Exit(96)
	}
	data, err := os.ReadFile(os.Args[2])
	var steps []step
	if err != nil || json.Unmarshal(data, &steps) != nil {
		os.Exit(96)
	}
	results := []map[string]any{}
	for _, s := range steps {
		if s.Checkpoint != "" {
			if os.WriteFile(s.Checkpoint, []byte("ready"), 0600) != nil {
				os.Exit(95)
			}
			limit := time.Now().Add(10 * time.Second)
			for {
				state, _ := os.ReadFile(s.Checkpoint)
				if string(state) == "continue" {
					break
				}
				if time.Now().After(limit) {
					os.Exit(94)
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
		cmd := exec.Command(os.Args[1], s.Args...)
		if len(s.Input) != 0 {
			cmd.Stdin = bytes.NewReader(s.Input)
		}
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		code := 0
		if err := cmd.Run(); err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				os.Exit(93)
			}
			code = exit.ExitCode()
		}
		results = append(results, map[string]any{"code": code, "stdout": stdout.String(), "stderr": stderr.String()})
	}
	report, _ := json.Marshal(results)
	stage := os.Args[3] + ".pending"
	if os.WriteFile(stage, report, 0600) != nil || os.Rename(stage, os.Args[3]) != nil {
		os.Exit(92)
	}
}
`

func TestWorkspaceCaptureAdmittedLaunchResumeAndProviderHookObservations(t *testing.T) {
	withRestoreWorld(t, func(t *testing.T, w *restoreWorld) {
		pane := w.createShellPane("snapshot-provider")
		const session = "33333333-3333-4333-8333-333333333333"
		scenario := filepath.Join(w.root, "provider-scenario.json")
		report := filepath.Join(w.root, "provider-report.json")
		checkpoint := filepath.Join(w.root, "provider-checkpoint")
		home := filepath.Join(w.root, "provider-home")
		if err := os.Mkdir(home, 0700); err != nil {
			t.Fatal(err)
		}
		step := func(event, source string) map[string]any {
			input := map[string]any{"hook_event_name": event, "session_id": session}
			if event == "SessionStart" {
				input["source"] = source
			} else {
				input["reason"] = source
			}
			// Inspect the admitted worker result independently of optional parent
			// capture headroom.
			return map[string]any{"args": []string{"__hook", "claude", "--worker", "--work-budget-ms", "2000"}, "input": input}
		}
		writeScenario := func(source string) {
			data, _ := json.Marshal([]any{
				map[string]any{"args": []string{"whoami", "--json"}, "checkpoint": checkpoint},
				step("SessionStart", source),
				map[string]any{"args": []string{"whoami", "--json"}},
				step("UserPromptSubmit", ""),
				step("Stop", ""),
				step("SessionEnd", "other"),
			})
			if err := os.WriteFile(scenario, data, 0600); err != nil {
				t.Fatal(err)
			}
		}
		// The e2e image installs claude-hook-fixture as `claude`: hook admission
		// finds the provider in the caller's ancestry by that process name.
		fake := w.restoreProgram("claude", restoreScriptedClaudeSource)
		script := "#!/bin/sh\nexec " + shellWord(fake) + " " + shellWord(w.rt.executable) + " " + shellWord(scenario) + " " + shellWord(report) + "\n"
		if err := os.WriteFile(filepath.Join(w.wrapperDir, "claude"), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		for _, launch := range []struct {
			source string
			args   []string
		}{
			{"startup", []string{"run", "-s", "Snapshot Runner", "claude"}},
			{"resume", []string{"resume", "Snapshot Runner"}},
		} {
			writeScenario(launch.source)
			_ = os.Remove(checkpoint)
			_ = os.Remove(report)
			status := filepath.Join(w.root, launch.source+".status")
			// The fixture's panes lack the wrapper dir on PATH; pass the
			// private PATH so claude resolves to the scripted parent.
			w.submitForeground(pane, launch.args, status, "HOME="+home, "PATH="+w.paneEnv)
			if got := w.waitForFileContent(checkpoint, launch.source+" provider ready"); got != "ready" {
				t.Fatalf("checkpoint = %q", got)
			}
			// The scripted child holds before any CLI callback. Wait for the native
			// launch admission independently, as the normal hook parent would do.
			w.waitFor(5*time.Second, launch.source+" native launch admitted", func() bool {
				rows := w.tableRows("SELECT runtime_state FROM bindings WHERE pane_id = ?", pane)
				return len(rows) == 1 && rows[0]["runtime_state"] == "running"
			})
			// No hook parent has captured yet: this is the pre-spawn launch event.
			identity, _ := w.snapshotPane(pane)["identity"].(map[string]any)
			wantSession := any(nil)
			if launch.source == "resume" {
				wantSession = session
			}
			if identity["name"] != "Snapshot Runner" || identity["lifetime"] != "saved" || identity["session"] != wantSession {
				t.Fatalf("%s launch identity = %v", launch.source, identity)
			}
			if err := os.WriteFile(checkpoint, []byte("continue"), 0600); err != nil {
				t.Fatal(err)
			}
			// Six finite CLI calls run after the checkpoint, including four
			// admitted workers with their two-second work budgets.
			if got := w.waitForFileContent(status, launch.source+" provider exit"); got != "0" {
				t.Fatalf("%s status = %q", launch.source, got)
			}
			var results []struct {
				Code           int
				Stdout, Stderr string
			}
			if err := json.Unmarshal(w.readFile(report), &results); err != nil || len(results) != 6 {
				t.Fatalf("report = %s (%v)", w.readFile(report), err)
			}
			for index, result := range results {
				if result.Code != 0 || result.Stderr != "" {
					t.Fatalf("%s step %d = %+v", launch.source, index, result)
				}
			}
			var whoami struct{ ID string }
			if err := json.Unmarshal([]byte(results[2].Stdout), &whoami); err != nil || whoami.ID == "" {
				t.Fatalf("whoami = %q", results[2].Stdout)
			}
			hook := func(index int) map[string]any {
				var value map[string]any
				if err := json.Unmarshal([]byte(results[index].Stdout), &value); err != nil {
					t.Fatalf("hook %d stdout = %q", index, results[index].Stdout)
				}
				return value
			}
			var context struct {
				HookSpecificOutput struct{ AdditionalContext string }
			}
			start, _ := hook(1)["context"].(string)
			if err := json.Unmarshal([]byte(start), &context); err != nil || !strings.Contains(context.HookSpecificOutput.AdditionalContext, whoami.ID) {
				t.Fatalf("SessionStart context = %q", start)
			}
			if hook(5)["context"] != "" {
				t.Fatalf("SessionEnd context = %v", hook(5)["context"])
			}
			for _, index := range []int{1, 3, 4, 5} {
				workspace, _ := hook(index)["workspace"].(map[string]any)
				if workspace["socket"] != w.socket || workspace["pid"] != float64(w.serverPID) {
					t.Fatalf("%s hook %d workspace = %v", launch.source, index, workspace)
				}
			}
			// Completion capture independently reflects the durable hook session.
			identity, _ = w.snapshotPane(pane)["identity"].(map[string]any)
			if identity["id"] != whoami.ID || identity["harness"] != "claude" || identity["session"] != session {
				t.Fatalf("%s completion identity = %v", launch.source, identity)
			}
		}
	})
}
