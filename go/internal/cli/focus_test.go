//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

const focusWorkerEnv = "TMT_GO_FOCUS_TEST_WORKER"

type focusCall struct {
	Args   []string
	Tmux   *string
	NoPane bool
}

type focusResult struct {
	Code     int
	Out, Err string
}

type focusWorld struct {
	t                                      *testing.T
	server                                 *tmuxtest.Server
	world, state, tmux, script, executable string
}

func newFocusWorld(t *testing.T) focusWorld {
	t.Helper()
	// tmuxtest verifies the socket is private before every setup command.
	server := tmuxtest.Start(t)
	script, err := exec.LookPath("script")
	if err != nil {
		t.Skip("script is required for a private interactive client")
	}
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	world := t.TempDir()
	// The timed work starts with the real add, after schema preparation.
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	if err := os.WriteFile(root.Config, []byte(`{"ui":{"paneBadge":"off"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	return focusWorld{t, server, world, root.Dir, tmux, script, executable}
}

func (w focusWorld) tmuxText(args ...string) string {
	w.t.Helper()
	return strings.TrimSpace(w.server.Run(args...))
}

func (w focusWorld) newSession(name string) string {
	w.t.Helper()
	return w.tmuxText("new-session", "-d", "-s", name, "-P", "-F", "#{pane_id}", "cat")
}

func (w focusWorld) attach(session string) string {
	w.t.Helper()
	before := w.views()
	args := []string{w.tmux, "-S", w.server.Socket, "attach-session", "-t", "=" + session + ":"}
	ctx, cancel := context.WithCancel(w.t.Context())
	envForClient := append(tmuxtest.Env(), "TERM=xterm-256color")
	if err := tmuxtest.CheckCommand(args[1:], envForClient); err != nil {
		w.t.Fatal(err)
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		cmd = exec.CommandContext(ctx, w.script, append([]string{"-q", "/dev/null"}, args...)...)
	} else {
		for i, arg := range args {
			args[i] = core.CommandWord(arg)
		}
		cmd = exec.CommandContext(ctx, w.script, "-q", "-c", strings.Join(args, " "), "/dev/null")
	}
	cmd.Env = envForClient
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		w.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		_ = in.Close()
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() {
		_ = in.Close()
		cancel()
		_ = cmd.Wait()
	})
	var client string
	waitForPrivateFake(w.t, ctx, func() (bool, error) {
		for line := range strings.SplitSeq(w.tmuxText("list-clients", "-F", "#{session_name}|#{client_name}"), "\n") {
			if name, ok := strings.CutPrefix(line, session+"|"); ok {
				if _, existed := before[name]; !existed {
					client = name
					return true, nil
				}
			}
		}
		return false, nil
	})
	return client
}

type focusWorker struct{ dir, pane string }

func (w focusWorld) worker(pane string) focusWorker {
	w.t.Helper()
	dir := w.t.TempDir()
	bin := w.t.TempDir()
	if err := os.Symlink(w.tmux, filepath.Join(bin, "tmux")); err != nil {
		w.t.Fatal(err)
	}
	env := clitest.RequireEnvironment(w.t, []string{
		"TMPDIR=" + os.TempDir(), "PATH=" + bin + ":/usr/bin:/bin", "HOME=" + w.world,
		home.EnvHome + "=" + w.state, focusWorkerEnv + "=" + dir,
	})
	args := append([]string{"/usr/bin/env"}, env...)
	args = append(args, w.executable, "-test.run=^TestFocusWorker$")
	for i, arg := range args {
		args[i] = core.CommandWord(arg)
	}
	w.server.Run("respawn-pane", "-k", "-t", pane, "exec "+strings.Join(args, " "))
	return focusWorker{dir, pane}
}

func (w focusWorld) call(worker focusWorker, req focusCall) focusResult {
	w.t.Helper()
	req.Args = append(req.Args, "--json")
	data, err := json.Marshal(req)
	if err != nil {
		w.t.Fatal(err)
	}
	path := filepath.Join(worker.dir, "request")
	if err := writeFocusFile(path, data); err != nil {
		w.t.Fatal(err)
	}
	// Opening the first SQLite writer in a race-instrumented pane worker
	// takes longer than the ordinary pane read deadline.
	ctx, cancel := context.WithTimeout(w.t.Context(), 30*time.Second)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	result := filepath.Join(worker.dir, "response")
	for {
		raw, err := os.ReadFile(result)
		if err == nil {
			var res focusResult
			if err := json.Unmarshal(raw, &res); err != nil {
				w.t.Fatal(err)
			}
			if err := os.Remove(result); err != nil {
				w.t.Fatal(err)
			}
			return res
		}
		if !os.IsNotExist(err) {
			w.t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			w.t.Fatalf("focus worker %s did not answer %q: %v", worker.pane, req.Args, ctx.Err())
		case <-tick.C:
		}
	}
}

func writeFocusFile(path string, data []byte) error {
	staging := path + ".tmp"
	if err := os.WriteFile(staging, data, 0600); err != nil {
		return err
	}
	return os.Rename(staging, path)
}

func TestFocusWorker(t *testing.T) {
	dir := os.Getenv(focusWorkerEnv)
	if dir == "" {
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	reqPath := filepath.Join(dir, "request")
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		raw, err := os.ReadFile(reqPath)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		var request focusCall
		if err := json.Unmarshal(raw, &request); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(reqPath); err != nil {
			t.Fatal(err)
		}
		app := systemApplication()
		env := app.caller.lookup
		app.caller.lookup = func(key string) (string, bool) {
			if key == "TMUX_PANE" && request.NoPane {
				return "", false
			}
			if key == "TMUX" && request.Tmux != nil {
				return *request.Tmux, true
			}
			return env(key)
		}
		var stdout, stderr bytes.Buffer
		code := app.run(ctx, request.Args, &stdout, &stderr)
		response, err := json.Marshal(focusResult{code, stdout.String(), stderr.String()})
		if err != nil {
			t.Fatal(err)
		}
		if err := writeFocusFile(filepath.Join(dir, "response"), response); err != nil {
			t.Fatal(err)
		}
	}
}

func focusSuccess(t *testing.T, result focusResult, want string) {
	t.Helper()
	var actual, expected any
	if result.Code != 0 || result.Err != "" || json.Unmarshal([]byte(result.Out), &actual) != nil ||
		json.Unmarshal([]byte(want), &expected) != nil {
		t.Fatalf("focus result = %+v, want %s", result, want)
	}
	a, _ := json.Marshal(actual)
	b, _ := json.Marshal(expected)
	if !bytes.Equal(a, b) {
		t.Fatalf("focus result = %s, want %s", a, b)
	}
}

func focusError(t *testing.T, result focusResult, codes ...string) {
	t.Helper()
	var doc struct{ Error struct{ Code string } }
	if result.Code == 0 || result.Err != "" || json.Unmarshal([]byte(result.Out), &doc) != nil ||
		!slices.Contains(codes, doc.Error.Code) {
		t.Fatalf("focus result = %+v, want error %v", result, codes)
	}
}

func focusJSON(value string) string { return strconv.Quote(value) }

func TestFocusSwapGeometryMatchesNative(t *testing.T) {
	for _, side := range []struct {
		direction string
		split     []string
	}{
		{"left", []string{"-h", "-b"}}, {"right", []string{"-h"}},
		{"up", []string{"-v", "-b"}}, {"down", []string{"-v"}},
	} {
		t.Run(side.direction, func(t *testing.T) {
			w := newFocusWorld(t)
			caller := w.tmuxText("display-message", "-p", "-t", "=t:", "#{pane_id}")
			neighbour := w.tmuxText(append([]string{"split-window", "-d", "-P", "-F", "#{pane_id}", "-t", caller}, append(side.split, "cat")...)...)
			target := w.newSession("swap-target")
			worker := w.worker(caller)
			w.server.Run("select-pane", "-t", caller)
			w.attach("t")
			w.add(worker, target, "swap-worker")
			frame := func(pane string) string {
				return w.tmuxText("display-message", "-p", "-t", pane, "#{window_id}|#{pane_left}|#{pane_top}|#{pane_width}|#{pane_height}")
			}
			all := func() []string {
				panes := strings.Split(w.tmuxText("list-panes", "-a", "-F", "#{pane_id}|#{pane_pid}"), "\n")
				slices.Sort(panes)
				return panes
			}
			views := func() string { return w.tmuxText("list-clients", "-F", "#{client_name}|#{session_name}/#{pane_id}") }
			panes, startViews := all(), views()
			callerFrame, neighbourFrame, targetFrame := frame(caller), frame(neighbour), frame(target)
			swap := focusCall{Args: []string{"focus", "swap-worker", "--into", side.direction}}
			focusSuccess(t, w.call(worker, swap), `{"swapped":{"pane":`+focusJSON(target)+`},"with":{"pane":`+focusJSON(neighbour)+`}}`)
			if frame(target) != neighbourFrame || frame(neighbour) != targetFrame || frame(caller) != callerFrame || !slices.Equal(all(), panes) || views() != startViews {
				t.Fatalf("swap changed geometry, a pane process or the client view")
			}
			focusSuccess(t, w.call(worker, swap), `{"swapped":null,"with":{"pane":`+focusJSON(target)+`},"already":true}`)
			if frame(target) != neighbourFrame || !slices.Equal(all(), panes) || views() != startViews {
				t.Fatal("already-beside changed geometry, a pane process or the client view")
			}
		})
	}
}

func (w focusWorld) views() map[string]string {
	w.t.Helper()
	views := map[string]string{}
	for line := range strings.SplitSeq(w.tmuxText("list-clients", "-F", "#{client_name}|#{session_name}/#{pane_id}"), "\n") {
		if client, pane, ok := strings.Cut(line, "|"); ok {
			views[client] = pane
		}
	}
	return views
}

func (w focusWorld) add(worker focusWorker, pane, name string) {
	w.t.Helper()
	if result := w.call(worker, focusCall{Args: []string{"add", pane, name}}); result.Code != 0 || result.Err != "" {
		w.t.Fatalf("cannot add %s: %+v", name, result)
	}
}

func (w focusWorld) initialPane() string {
	w.t.Helper()
	return w.tmuxText("display-message", "-p", "-t", "=t:", "#{pane_id}")
}

func (w focusWorld) assertView(client, want string) {
	w.t.Helper()
	if got := w.views()[client]; got != want {
		w.t.Fatalf("client %q sees %q, want %q", client, got, want)
	}
}

func TestFocusCrossSessionMatchesNative(t *testing.T) {
	w := newFocusWorld(t)
	caller := w.initialPane()
	member := w.newSession("crew")
	// Keep the capture's dimensions fixed as a real TTY enters and leaves
	// the member's session. The native fixture uses a control-mode client.
	w.server.Run("set-option", "-w", "-t", "crew:", "window-size", "manual")
	w.newSession("other")
	from, to := w.worker(caller), w.worker(member)
	w.add(from, member, "member")
	client, other := w.attach("t"), w.attach("other")
	otherBefore := w.views()[other]
	capture := func() string { return w.server.Run("capture-pane", "-p", "-t", member, "-S", "-20") }
	beforeScreen := capture()
	report := func(target, prior string) string {
		return `{"focused":{"pane":` + focusJSON(target) + `},"from":{"pane":` + focusJSON(prior) + `},"client":` + focusJSON(client) + `}`
	}
	focusSuccess(t, w.call(from, focusCall{Args: []string{"focus", "member"}}), report(member, caller))
	w.assertView(client, "crew/"+member)
	w.assertView(other, otherBefore)
	before := w.views()
	view := `{"client":` + focusJSON(client) + `,"pane":` + focusJSON(member) + `}`
	focusSuccess(t, w.call(to, focusCall{Args: []string{"focus", "--client"}}), view)
	if !maps.Equal(w.views(), before) {
		t.Fatal("focus --client moved an attached client")
	}
	focusSuccess(t, w.call(to, focusCall{Args: []string{"focus", "--client"}, NoPane: true}), view)
	focusError(t, w.call(to, focusCall{Args: []string{"focus", "member", "--client"}}), "USAGE_ERROR")
	if !maps.Equal(w.views(), before) {
		t.Fatal("key-job or invalid focus moved an attached client")
	}
	focusSuccess(t, w.call(to, focusCall{Args: []string{"focus", caller}}), report(caller, member))
	w.assertView(client, "t/"+caller)
	w.assertView(other, otherBefore)
	if afterScreen := capture(); afterScreen != beforeScreen {
		t.Fatalf("focus changed the member pane screen: before %q, after %q", beforeScreen, afterScreen)
	}
}

func TestFocusSwapRefusalsMatchNative(t *testing.T) {
	w := newFocusWorld(t)
	caller := w.initialPane()
	target := w.newSession("swap-refusals")
	worker := w.worker(caller)
	w.attach("t")
	before := w.views()
	panes := func() string { return w.server.Run("list-panes", "-a", "-F", "#{pane_id}|#{window_id}|#{pane_pid}") }
	beforePanes := panes()
	for _, target := range []string{target, "%99999"} {
		focusError(t, w.call(worker, focusCall{Args: []string{"focus", target, "--into", "left"}}), "PANE_NOT_FOUND")
	}
	focusError(t, w.call(worker, focusCall{Args: []string{"focus", caller, "--into", "right"}}), "HOST_UNSUPPORTED")
	focusError(t, w.call(worker, focusCall{Args: []string{"focus", target, "--into", "right"}, NoPane: true}), "HOST_UNSUPPORTED")
	if !maps.Equal(w.views(), before) || panes() != beforePanes {
		t.Fatal("a refused swap changed a client view or pane")
	}
	w.server.Run("split-window", "-h", "-d", "-t", caller, "cat")
	w.server.Run("select-pane", "-t", caller)
	w.server.Run("resize-pane", "-Z", "-t", caller)
	focusError(t, w.call(worker, focusCall{Args: []string{"focus", target, "--into", "right"}}), "PANE_NOT_FOUND")
	if w.tmuxText("display-message", "-p", "-t", caller, "#{window_zoomed_flag}") != "1" || !maps.Equal(w.views(), before) {
		t.Fatal("refused swap changed zoom or a client view")
	}
	w.server.Run("kill-pane", "-t", target)
	focusError(t, w.call(worker, focusCall{Args: []string{"focus", target, "--into", "right"}}), "PANE_NOT_FOUND")
	if !maps.Equal(w.views(), before) {
		t.Fatal("gone target changed a client view")
	}
}

// A missing pane observed on the unchanged server retires a temporary target
// before refusing the action. The process runner supplies evidence without tmux.
func TestFocusReconcilesMissingTargetBeforeRefusal(t *testing.T) {
	for _, tc := range []struct {
		name           string
		lifetime       core.Lifetime
		serverID       string
		failure        string
		present, bound bool
	}{
		{"temporary", core.LifetimeTemporary, "11111111-1111-4111-8111-111111111111", "was not found.", false, false},
		{"saved", core.LifetimeSaved, "11111111-1111-4111-8111-111111111111", "is not active.", true, false},
		{"unverified server", core.LifetimeTemporary, "22222222-2222-4222-8222-222222222222", "", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			world := t.TempDir()
			store, err := storage.Open(ctx, storagetest.Seed(t, filepath.Join(world, "state")))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			server := core.ServerEvidence{Host: "tmux", ID: "11111111-1111-4111-8111-111111111111", Socket: filepath.Join(world, "private.sock"), PID: 432, StartTime: "124"}
			member := core.Identity{ID: "33333333-3333-4333-8333-333333333333", Name: "worker", CanonicalName: "worker", Lifetime: tc.lifetime}
			start := "fixture-start"
			binding := core.Binding{ID: "44444444-4444-4444-8444-444444444444", IdentityID: member.ID, Server: server,
				PaneID: "%9", PanePID: 433, PaneIncarnation: &start}
			reservation := core.BindingReservation{Target: binding,
				Publisher: core.ProcessIncarnation{PID: binding.PanePID, StartIdentity: start}, CreatedAtMs: 100, ExpiresAtMs: 1000}
			if err := store.Write(ctx, func(tx ports.StoreTx) error {
				if err := tx.Identities().Insert(member, 100); err != nil {
					return err
				}
				if ok, err := tx.Bindings().Reserve(reservation, nil); err != nil || !ok {
					return fmt.Errorf("reserve the fixture binding: %t, %v", ok, err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := store.Write(ctx, func(tx ports.StoreTx) error {
				if bound, err := tx.Bindings().Activate(reservation, nil, 101); err != nil || bound == nil {
					return fmt.Errorf("activate the fixture binding: %v", err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			client := tmux.Client{Path: "/fixture/tmux", Process: checkPaneLookupRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if len(spec.Args) < 4 || !slices.Equal(spec.Args[:3], []string{"-u", "-S", server.Socket}) {
					t.Fatalf("unexpected host command: %v", spec.Args)
				}
				switch spec.Args[3] {
				case "list-panes":
					if !strings.Contains(strings.Join(spec.Args, " "), binding.PaneID) {
						t.Fatalf("lookup was not scoped to %s: %v", binding.PaneID, spec.Args)
					}
					return ports.Bounded{}, nil
				case "display-message":
					text := fmt.Sprintf("%s\t%s\t%d\t%s\n", server.Socket, tc.serverID, server.PID, server.StartTime)
					return ports.Bounded{Stdout: []byte(text)}, nil
				default:
					t.Fatalf("a refused focus attempted a host effect: %v", spec.Args)
					return ports.Bounded{}, nil
				}
			})}
			selector := string(member.ID)
			entry, direct, failure := focusSelection(ctx, store, selector)
			if failure != nil || direct || entry.binding == nil {
				t.Fatalf("fixture target was not resolved by UUID: %+v, %t, %+v", entry, direct, failure)
			}
			_, failure = focusTarget(ctx, store, client, server.Socket, selector, entry, false)
			want := focusChanged()
			if tc.failure != "" {
				want = bindingFailure("NAME_NOT_FOUND", "Identity '"+selector+"' "+tc.failure, 3)
			}
			if failure == nil || failure.Code != want.Code || failure.Message != want.Message || failure.Status != want.Status {
				t.Errorf("refusal = %+v, want %+v", failure, want)
			}
			if err := store.Read(ctx, func(tx ports.StoreTx) error {
				remaining, err := tx.Identities().FindByID(member.ID)
				if err != nil {
					return err
				}
				endpoint, err := tx.Bindings().FindByIdentity(member.ID)
				if err != nil {
					return err
				}
				retired, err := tx.Identities().IsRetired(member.ID)
				if err == nil && ((remaining != nil) != tc.present || (endpoint != nil) != tc.bound || retired == tc.present) {
					t.Errorf("persisted identity = %v, binding = %v, retired = %t; want presence %t, %t", remaining, endpoint, retired, tc.present, tc.bound)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFocusRefusesStaleOrUnattachedAsNative(t *testing.T) {
	w := newFocusWorld(t)
	caller := w.initialPane()
	member := w.newSession("crew")
	worker := w.worker(caller)
	w.add(worker, member, "member")
	focusError(t, w.call(worker, focusCall{Args: []string{"focus", "member"}}), "HOST_UNSUPPORTED")
	focusError(t, w.call(worker, focusCall{Args: []string{"focus", "--client"}}), "HOST_UNSUPPORTED")
	// Native resolves the target before the invoking client: a pane that
	// does not exist is reported as such while no client is attached.
	focusError(t, w.call(worker, focusCall{Args: []string{"focus", "%9999"}}), "PANE_NOT_FOUND")
	w.attach("t")
	before := w.views()
	focusError(t, w.call(worker, focusCall{Args: []string{"focus", "%9999"}}), "PANE_NOT_FOUND")
	session := strings.TrimPrefix(w.tmuxText("display-message", "-p", "-t", member, "#{session_id}"), "$")
	pid := w.tmuxText("display-message", "-p", "-t", member, "#{pid}")
	crewJob := w.server.Socket + "," + pid + "," + session
	focusError(t, w.call(worker, focusCall{Args: []string{"focus", "member"}, Tmux: &crewJob, NoPane: true}), "HOST_UNSUPPORTED")
	w.server.Run("respawn-pane", "-k", "-t", member, "cat")
	focusError(t, w.call(worker, focusCall{Args: []string{"focus", "member"}}), "NAME_NOT_FOUND", "RECONCILIATION_FAILED")
	focusError(t, w.call(worker, focusCall{Args: []string{"focus", "member", "--into", "left"}}), "NAME_NOT_FOUND", "RECONCILIATION_FAILED")
	if !maps.Equal(w.views(), before) {
		t.Fatal("missing or stale target changed a client view")
	}
	w.attach("t")
	before = w.views()
	// Native selects the most recently active client in this session, with
	// the last row winning ties. Reporting it must leave both views intact.
	var client, pane string
	var latest uint64
	for line := range strings.SplitSeq(w.tmuxText("list-clients", "-t", "t", "-F", "#{client_name}|#{pane_id}|#{client_activity}"), "\n") {
		fields := strings.Split(line, "|")
		if len(fields) != 3 {
			t.Fatalf("invalid client evidence: %q", line)
		}
		activity, _ := strconv.ParseUint(fields[2], 10, 64)
		if client == "" || activity >= latest {
			client, pane, latest = fields[0], fields[1], activity
		}
	}
	if len(before) != 2 || client == "" || pane == "" {
		t.Fatalf("want two attached clients and a selected pane: views=%v client=%q pane=%q", before, client, pane)
	}
	focusSuccess(t, w.call(worker, focusCall{Args: []string{"focus", "--client"}, NoPane: true}),
		`{"client":`+focusJSON(client)+`,"pane":`+focusJSON(pane)+`}`)
	if !maps.Equal(w.views(), before) {
		t.Fatal("reporting the invoking client changed a client view")
	}
}

func TestFocusRefusesForeignServerAsNative(t *testing.T) {
	owner := newFocusWorld(t)
	target := owner.newSession("crew")
	owner.add(owner.worker(owner.initialPane()), target, "member")
	foreign := newFocusWorld(t)
	foreign.world, foreign.state = owner.world, owner.state
	caller := foreign.worker(foreign.initialPane())
	foreign.attach("t")
	before := foreign.views()
	focusError(t, foreign.call(caller, focusCall{Args: []string{"focus", "member"}}), "HOST_UNSUPPORTED")
	focusError(t, foreign.call(caller, focusCall{Args: []string{"focus", "member", "--into", "left"}}), "HOST_UNSUPPORTED")
	if !maps.Equal(foreign.views(), before) {
		t.Fatal("foreign target changed the caller client")
	}
	if _, err := os.Stat(owner.world); err != nil {
		t.Fatalf("owner home changed: %v", err)
	}
}

// Cases from Rust parser/tests/identity.rs.
func TestFocusParserMatchesNativeForms(t *testing.T) {
	for _, target := range []string{"auth-fix", "%2"} {
		parsed, failure := parse([]string{"focus", target, "--json"})
		if failure != nil || !slices.Equal(parsed.path, []string{"focus"}) || !slices.Equal(parsed.operands, []string{target}) || !parsed.json ||
			parsed.has("into") || parsed.has("client") {
			t.Fatalf("focus %q parsed as %+v, failure %+v", target, parsed, failure)
		}
	}
	parsed, failure := parse([]string{"focus", "--client", "--json"})
	if failure != nil || !slices.Equal(parsed.path, []string{"focus"}) || !parsed.has("client") ||
		len(parsed.operands) != 0 || !parsed.json {
		t.Fatalf("focus --client parsed as %+v, failure %+v", parsed, failure)
	}
	for _, direction := range []string{"left", "right", "up", "down"} {
		parsed, failure := parse([]string{"focus", "worker", "--into", direction, "--json"})
		if failure != nil || !slices.Equal(parsed.operands, []string{"worker"}) || parsed.options["into"] != direction || !parsed.json {
			t.Fatalf("focus --into %q parsed as %+v, failure %+v", direction, parsed, failure)
		}
	}
	for _, args := range [][]string{
		{"focus"}, {"focus", "auth-fix", "--client"}, {"focus", "worker", "--into", "diagonal"},
		{"focus", "--client", "--into", "left"}, {"focus", "--into", "left"},
	} {
		if _, failure := parse(args); failure == nil || failure.Code != "USAGE_ERROR" {
			t.Fatalf("%v should fail usage, got %+v", args, failure)
		}
	}
}

func TestFocusUsageMatchesNativeDiagnostics(t *testing.T) {
	for _, test := range []struct {
		args []string
		want string
	}{
		{
			[]string{"%1", "--client", "--json"},
			"error: the argument '[target]' cannot be used with '--client'\n\nUsage: " + flavor.Binary + " focus --json <target>\n",
		},
		{
			[]string{"--client", "%1", "--json"},
			"error: the argument '--client' cannot be used with '[target]'\n\nUsage: " + flavor.Binary + " focus --client --json [target]\n",
		},
		{
			[]string{"--json", "--client", "%1", "--into", "left"},
			"error: the argument '--client' cannot be used with:\n  [target]\n  --into <into>\n\nUsage: " + flavor.Binary + " focus --json --client [target]\n",
		},
		{
			[]string{"%1", "--into", "diagonal", "--json"},
			"error: invalid value 'diagonal' for '--into <into>'\n  [possible values: left, right, up, down]\n\n  tip: a similar value exists: 'down'\n",
		},
	} {
		_, failure := parse(append([]string{"focus"}, test.args...))
		if failure == nil || failure.Message != test.want {
			t.Errorf("focus %v = %v, want %q", test.args, failure, test.want)
		}
	}
}

func TestFocusCallerKeepsTmuxSessionWithOrWithoutPane(t *testing.T) {
	for _, pane := range []string{"%2", ""} {
		caller, ok := focusCaller(func(key string) (string, bool) {
			switch key {
			case "TMUX":
				return "/private/fixture.sock,123,7", true
			case "TMUX_PANE":
				return pane, pane != ""
			default:
				return "", false
			}
		})
		if !ok || caller.Socket != "/private/fixture.sock" || caller.ServerPID != 123 ||
			caller.PaneID != pane || caller.SessionID != "$7" {
			t.Fatalf("pane %q: caller = %+v, verified claim = %t", pane, caller, ok)
		}
	}
}

// TestFocusTmuxCommandsAgainstNative uses go-2's traced private-server pair.
// It pins the native command order on both arms, including the target
// checks before the switch, and verifies the switch reaches the exact view.
func TestFocusTmuxCommandsAgainstNative(t *testing.T) {
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if !flavor.NativeCompatible || native == "" {
		t.Skip("nativecompat oracle not configured")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	launcher := cachedFixtureBuild(ctx, "../../cmd/tmt-go")
	if launcher.err != nil {
		t.Fatal(launcher.err)
	}
	bound := []string{"list-panes", "list-panes", "display-message", "display-message", "list-clients", "switch-client"}
	warm := []string{"display-message", "show-options", "list-panes", "display-message", "display-message", "list-clients", "switch-client"}
	// With no previous workspace generation, both CLIs run a due topology
	// refresh after the focus result (native main.rs -> workspace_command.rs).
	cold := []string{"display-message", "show-options", "set-option", "show-options", "list-panes", "display-message",
		"display-message", "list-clients", "switch-client", "list-panes"}
	arms := []struct{ name, executable string }{{"Go", launcher.path}, {"Rust", native}}
	for _, arm := range arms {
		for _, firstUse := range []bool{false, true} {
			name := arm.name
			if firstUse {
				name += " first use"
			}
			t.Run(name, func(t *testing.T) {
				w := newFocusWorld(t)
				bin := filepath.Join(w.world, "traced-bin")
				if err := os.Mkdir(bin, 0o700); err != nil {
					t.Fatal(err)
				}
				trace := tmuxtest.TraceWrapper(t, bin)
				caller := w.initialPane()
				member := w.newSession("crew")
				spare := w.newSession("spare")
				serverPID := w.tmuxText("display-message", "-p", "-t", caller, "#{pid}")
				session := strings.TrimPrefix(w.tmuxText("display-message", "-p", "-t", caller, "#{session_id}"), "$")
				nativeRoot, goRoot := filepath.Join(w.world, "unused-native"), w.state
				if flavor.NativeCompatible {
					nativeRoot, goRoot = w.state, filepath.Join(w.world, "unused-go")
				}
				run := func(args ...string) string {
					t.Helper()
					result, err := clitest.RunSpec(ctx, ports.ProcessSpec{
						Path: arm.executable, Args: args, Dir: w.world, Timeout: 20 * time.Second, MaxOut: 16 << 10, MaxStderr: 4096,
						Env: []string{"HOME=" + w.world, "XDG_CONFIG_HOME=" + filepath.Join(w.world, "config"),
							"TMT_HOME=" + nativeRoot, "TMT_GO_HOME=" + goRoot, "PATH=" + bin + ":" + clitest.ToolPath,
							"TMUX=" + w.server.Socket + "," + serverPID + "," + session, "TMUX_PANE=" + caller},
					})
					if err != nil || result.Truncated || result.ExitCode != 0 {
						t.Fatalf("%s %v: exit %d, %v\n%s\n%s", arm.name, args, result.ExitCode, err, result.Stdout, result.Stderr)
					}
					return string(result.Stdout)
				}
				// Untraced: the member, which is also this arm's first use of the
				// server, so its one-time writes are in no traced row.
				if !firstUse {
					run("add", member, "member", "--json")
				}
				client := w.attach("t")
				traced := func(row string, want []string, viewer, pane string, args ...string) {
					t.Helper()
					if err := os.WriteFile(trace, nil, 0o600); err != nil {
						t.Fatal(err)
					}
					out := run(args...)
					data, err := os.ReadFile(trace)
					if err != nil {
						t.Fatal(err)
					}
					issued := tmuxtest.TraceCommands(data)
					// The whole lists, verbatim, also when they are as expected.
					fmt.Fprintf(os.Stdout, "FOCUS_TMUX_COMMANDS %s %s (%d): %s\n", arm.name, row, len(issued), strings.Join(issued, " "))
					if !slices.Equal(issued, want) {
						t.Fatalf("%s %s issued %d tmux commands:\n%s\nwant %d:\n%s\ntrace:\n%s\ndocument: %s", arm.name, row,
							len(issued), strings.Join(issued, " "), len(want), strings.Join(want, " "), data, out)
					}
					wantAction := []string{"switch-client", "-c", viewer, "-t", pane, ";",
						"select-window", "-t", pane, ";", "select-pane", "-t", pane}
					traceLines := strings.Split(strings.TrimSpace(string(data)), "\n")
					action := strings.Fields(traceLines[slices.Index(want, "switch-client")])
					if len(action) < 4 || !slices.Equal(action[:3], []string{"-u", "-S", w.server.Socket}) ||
						!slices.Equal(action[3:], wantAction) {
						t.Errorf("%s %s action = %q, want %q", arm.name, row, action, wantAction)
					}
					if firstUse {
						refresh := strings.Fields(traceLines[len(traceLines)-1])
						if len(refresh) != 7 || !slices.Equal(refresh[:6], []string{"-u", "-S", w.server.Socket, "list-panes", "-a", "-F"}) ||
							!strings.HasPrefix(refresh[6], "#{@tmt.server-id}__TMT_FIELD_4f1c__#{socket_path}") ||
							!strings.Contains(refresh[6], "#{window_layout}") {
							t.Errorf("%s %s workspace refresh = %q", arm.name, row, refresh)
						}
					}
				}
				if firstUse {
					// No command of this arm has reached the server yet.
					traced("unbound pane, first use", cold, client, spare, "focus", spare, "--json")
					if view := w.views()[client]; !strings.Contains(view, spare) {
						t.Errorf("%s: the client did not move to the pane %s: %s", arm.name, spare, view)
					}
					return
				}
				traced("bound member", bound, client, member, "focus", "member", "--json")
				if view := w.views()[client]; !strings.Contains(view, member) {
					t.Errorf("%s: the client did not move to the member's pane %s: %s", arm.name, member, view)
				}
				// The client goes back to the caller's session: the invoker's
				// client is the one showing that session.
				w.tmuxText("switch-client", "-c", client, "-t", "=t:")
				traced("unbound pane", warm, client, spare, "focus", spare, "--json")
				if view := w.views()[client]; !strings.Contains(view, spare) {
					t.Errorf("%s: the client did not move to the pane %s: %s", arm.name, spare, view)
				}

				// Link a different window to a second session. The caller's
				// window remains unlinked so client selection is unambiguous.
				w.tmuxText("switch-client", "-c", client, "-t", "=t:")
				shared := w.tmuxText("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "=t:")
				window := w.tmuxText("display-message", "-p", "-t", shared, "#{window_id}")
				w.tmuxText("link-window", "-s", window, "-t", "=spare:10")
				traced("linked window", warm, client, shared, "focus", shared, "--json")
				if view := w.views()[client]; !strings.HasSuffix(view, "/"+shared) {
					t.Errorf("%s: the client did not move to the linked pane %s: %s", arm.name, shared, view)
				}

				// Both real clients start on the caller's current window.
				w.tmuxText("switch-client", "-c", client, "-t", "=t:")
				w.tmuxText("select-window", "-t", caller)
				other := w.attach("t")
				w.assertView(client, "t/"+caller)
				w.assertView(other, "t/"+caller)
				viewer := ""
				destination := w.tmuxText("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "=t:")
				var recent uint64
				for line := range strings.SplitSeq(w.tmuxText("list-clients", "-t", "t", "-F", "#{client_name}|#{client_activity}"), "\n") {
					name, raw, ok := strings.Cut(line, "|")
					activity, err := strconv.ParseUint(raw, 10, 64)
					if !ok || err != nil {
						t.Fatalf("invalid fixture client evidence: %q", line)
					}
					if viewer == "" || activity >= recent {
						viewer, recent = name, activity
					}
				}
				if viewer != client && viewer != other {
					t.Fatalf("selected client %q is outside the two-client fixture", viewer)
				}
				traced("two viewers, one session", warm, viewer, destination, "focus", destination, "--json")
				w.assertView(client, "t/"+destination)
				w.assertView(other, "t/"+destination)
			})
		}
	}
}
