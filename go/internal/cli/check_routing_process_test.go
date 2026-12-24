package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// diagnosticPane is check-routing.e2e seedDiagnostic: a caller whose own
// pane, a new window, prints marker and then runs cat, so later deliveries
// land as plain input instead of shell commands. Nothing is typed into a
// shell; the pane is ready once cat runs with marker on screen.
func (w *cliProcessWorld) diagnosticPane(marker string) (*cliProcessWorld, *tmuxtest.Server, string) {
	w.t.Helper()
	base, server := w.paneCaller()
	caller := base.windowProgram(server, "/bin/sh", "-c", `printf '%s\n' "$1"; exec cat`, "diagnostic", marker)
	pane := caller.env["TMUX_PANE"]
	waitPaneText(w.t, server, pane, marker+"\n")
	return caller, server, pane
}

// windowProgram is the caller moved to a new window of server that runs
// argv directly and has reached cat. argv must be more than one word: tmux
// runs a single word through its default shell, and on Linux CI such a pane
// never reported cat (run 49532893218), while argv panes did.
func (w *cliProcessWorld) windowProgram(server *tmuxtest.Server, argv ...string) *cliProcessWorld {
	w.t.Helper()
	if len(argv) < 2 {
		w.t.Fatalf("windowProgram needs an argv, got %q", argv)
	}
	caller := *w
	caller.env = maps.Clone(w.env)
	pane := strings.TrimSpace(server.Run(append([]string{"new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:"}, argv...)...))
	caller.env["TMUX_PANE"] = pane
	waitForPrivateFake(w.t, w.ctx, func() (bool, error) {
		return strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pane_current_command}")) == "cat", nil
	})
	return &caller
}

// waitPaneText waits until the pane's visible screen contains text.
func waitPaneText(t *testing.T, server *tmuxtest.Server, pane, text string) {
	t.Helper()
	waitForPrivateFake(t, t.Context(), func() (bool, error) {
		return strings.Contains(server.Run("capture-pane", "-p", "-t", pane), text), nil
	})
}

// tmuxTrace is the e2e installTmuxTrace wrapper: every tmux call the caller
// makes is recorded as "<command>\t<argv>" before the real tmux runs. With
// TMT_TEST_CAPTURE_FAULT or TMT_TEST_TRANSPORT_FAULT it injects the e2e
// harness's capture-pane and transport faults; TMT_TEST_METADATA_BARRIER
// (with _PHASE and _OPERATION) holds agent-marker writes, and
// TMT_TEST_DENY_WORD refuses calls naming one argument.
type tmuxTrace struct {
	t    *testing.T
	path string
}

func traceTmux(t *testing.T, caller *cliProcessWorld) (*cliProcessWorld, *tmuxTrace) {
	t.Helper()
	real, ok := invoke.FindExecutable("tmux", caller.env["PATH"])
	if !ok {
		t.Fatal("no tmux on PATH")
	}
	dir := filepath.Join(t.TempDir(), "trace")
	trace := &tmuxTrace{t: t, path: filepath.Join(dir, "trace.log")}
	script := `#!/bin/sh
skip=
command=
count=0
last=
for word; do
	if [ -n "$command" ]; then count=$((count + 1)); last=$word; continue; fi
	if [ -n "$skip" ]; then skip=; continue; fi
	case "$word" in
		-S|-L|-f|-c|-T) skip=1 ;;
		-*) ;;
		*) command=$word ;;
	esac
done
args="$*"
# TMT types only into a pane without a tmux mode: the typing command is the
# last word of an if-shell. The trace and the faults name that command.
typed() { command=$1; count=$(($# - 1)); args="$*"; for last; do :; done; }
case "$command $args" in if-shell*"#{pane_in_mode}"*) eval "typed $last" ;; esac
trace() { printf '%s\t%s\n' "$1" "$(printf '%s' "$2" | /usr/bin/tr '\n' ' ')" >> ` + shellWord(trace.path) + `; }
trace "$command" "$args"
if [ "$command" = capture-pane ]; then
	case "${TMT_TEST_CAPTURE_FAULT-}" in
		exit) exit 97 ;;
		overflow) exec /usr/bin/head -c 4194305 /dev/zero ;;
		timeout) exec /bin/sleep 5 ;;
	esac
fi
# TMT_TEST_DENY_WORD refuses (exit 1) a call with that exact argument when
# TMT_TEST_DENY_COMMAND is empty or names its command, and appends "denied"
# to TMT_TEST_DENY_LOG, like the e2e wrapper's denial edits.
if [ -n "${TMT_TEST_DENY_WORD-}" ] && { [ -z "${TMT_TEST_DENY_COMMAND-}" ] || [ "$command" = "$TMT_TEST_DENY_COMMAND" ]; }; then
	for word; do
		if [ "$word" = "$TMT_TEST_DENY_WORD" ]; then printf 'denied\n' >> "$TMT_TEST_DENY_LOG"; exit 1; fi
	done
fi
# TMT_TEST_METADATA_BARRIER (a directory) holds a pane agent-marker write,
# like the e2e metadata barrier. TMT_TEST_METADATA_BARRIER_OPERATION picks
# publish (default) or clear; TMT_TEST_METADATA_BARRIER_PHASE=before
# (default) holds the write before it runs and creates entered, after runs
# it first and creates applied. Both then wait for release.
marker=
if [ -n "${TMT_TEST_METADATA_BARRIER-}" ]; then
	operation=publish
	case "$command" in
	set-option)
		pane_option=; unset_option=; agent=
		for word; do
			case "$word" in -p) pane_option=1 ;; -u) unset_option=1 ;; -pu|-up) pane_option=1; unset_option=1 ;; @*.agent) agent=1 ;; esac
		done
		[ -n "$unset_option" ] && operation=clear
		[ -n "$pane_option" ] && [ -n "$agent" ] && marker=1 ;;
	# A conditional publication or clear runs the marker write inside if-shell.
	if-shell)
		case "$*" in
		*"set-option -p -t "*".agent "*) marker=1 ;;
		*"set-option -pu -t "*".agent"*|*"set-option -p -u -t "*".agent"*) marker=1; operation=clear ;;
		esac ;;
	esac
	[ "$operation" = "${TMT_TEST_METADATA_BARRIER_OPERATION:-publish}" ] || marker=
fi
hold() {
	: > "$TMT_TEST_METADATA_BARRIER/$1"
	n=0
	while [ ! -e "$TMT_TEST_METADATA_BARRIER/release" ]; do
		n=$((n + 1)); [ "$n" -le 1000 ] || exit 124
		/bin/sleep 0.01
	done
}
[ -n "$marker" ] && [ "${TMT_TEST_METADATA_BARRIER_PHASE:-before}" = before ] && hold entered
# TMT_TEST_TRANSPORT_FAULT=set-buffer fails the buffer load before it runs,
# like the e2e wrapper's fault-before stage.
if [ "$command:${TMT_TEST_TRANSPORT_FAULT-}" = set-buffer:set-buffer ]; then trace fault-before "$*"; exit 98; fi
if [ -n "${TMT_TEST_SOCKET-}" ]; then
	` + shellWord(real) + ` -S "$TMT_TEST_SOCKET" "$@"
else
	` + shellWord(real) + ` "$@"
fi
status=$?
[ -n "$marker" ] && [ "${TMT_TEST_METADATA_BARRIER_PHASE:-before}" = after ] && hold applied
# TMT_TEST_TRANSPORT_FAULT reports a failure after a paste or the submit
# Enter took effect, like the e2e wrapper's fault-after stages.
case "$status:$command:${TMT_TEST_TRANSPORT_FAULT-}" in
	0:paste-buffer:paste) trace fault-after "$args"; exit 98 ;;
	0:send-keys:submit) if [ "$count" -eq 3 ] && [ "$last" = Enter ]; then trace fault-after "$args"; exit 98; fi ;;
esac
exit "$status"
`
	linkFixtureScript(t, filepath.Join(dir, "tmux"), script)
	traced := *caller
	traced.env = maps.Clone(caller.env)
	traced.env["PATH"] = dir + string(os.PathListSeparator) + caller.env["PATH"]
	trace.clear()
	return &traced, trace
}

func (tr *tmuxTrace) clear() {
	tr.t.Helper()
	if err := os.WriteFile(tr.path, nil, 0o600); err != nil {
		tr.t.Fatal(err)
	}
}

func (tr *tmuxTrace) invocations() []string {
	tr.t.Helper()
	data, err := os.ReadFile(tr.path)
	if err != nil {
		tr.t.Fatal(err)
	}
	return strings.FieldsFunc(string(data), func(r rune) bool { return r == '\n' })
}

func (tr *tmuxTrace) count(command string) int {
	n := 0
	for _, line := range tr.invocations() {
		if name, _, _ := strings.Cut(line, "\t"); name == command {
			n++
		}
	}
	return n
}

// requireNoTransport fails when a refused selector reached the pane.
func (tr *tmuxTrace) requireNoTransport() {
	tr.t.Helper()
	for _, command := range []string{"capture-pane", "send-keys", "paste-buffer"} {
		if n := tr.count(command); n != 0 {
			tr.t.Fatalf("%s ran %d times: %q", command, n, tr.invocations())
		}
	}
}

// serverIDOption is the arm's tmux server UUID option, as agentOption.
func (w *cliProcessWorld) serverIDOption() string {
	if w.binary == "tmt" {
		return "@tmt.server-id"
	}
	return tmux.ServerIDOption
}

// outside is the caller without its tmux context.
func (w *cliProcessWorld) outside() *cliProcessWorld {
	out := *w
	out.env = maps.Clone(w.env)
	delete(out.env, "TMUX")
	delete(out.env, "TMUX_PANE")
	return &out
}

// Ported: pins a capture-only UUID and refuses a renamed or retired name
// before capture.
func TestCheckRoutingProcessPinnedCapture(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, _, pane := w.diagnosticPane("pinned-capture-marker")
		id := caller.jsonCommand("name", "-s", "Alice")["id"].(string)
		if shown := caller.jsonCommand("identity", "show", "Alice"); field(shown, "identity.id") != id {
			t.Fatalf("show %v", shown)
		}
		traced, trace := traceTmux(t, caller)
		capture := func(name string) map[string]any {
			return traced.jsonCommand("read", id, "--capture-only", "--expect-name", name, "--lines=0")
		}
		got := capture("aLiCe")
		requireSubset(t, got, map[string]any{"target": id, "pane": pane, "lines": float64(0)})
		if !strings.Contains(got["output"].(string), "pinned-capture-marker") || trace.count("capture-pane") != 1 {
			t.Fatalf("capture %v, trace %q", got, trace.invocations())
		}
		caller.jsonCommand("mv", "Alice", "Reviewer")
		caller.jsonCommand("identity", "create", "Alice")
		refused := func() {
			t.Helper()
			trace.clear()
			traced.preflightError(5, "IDENTITY_CHANGED", "read", id, "--capture-only", "--expect-name", "Alice", "--lines=0")
			trace.requireNoTransport()
		}
		refused()
		requireSubset(t, capture("Reviewer"), map[string]any{"pane": pane, "identity.name": "Reviewer"})
		caller.jsonCommand("rm", "--force", "Reviewer")
		trace.clear()
		traced.preflightError(5, "IDENTITY_CHANGED", "read", id, "--capture-only", "--expect-name", "Reviewer", "--lines=0")
		trace.requireNoTransport()
	})
}

// Ported: captures names, stable panes and tmux targets with configured and
// explicit line counts.
func TestCheckRoutingProcessTargets(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		const marker = "native-check-causal-marker"
		caller, server, pane := w.diagnosticPane(marker)
		if got := caller.jsonCommand("name", "Alice"); got["bound"] != true {
			t.Fatalf("name %v", got)
		}
		writeFixture(t, w.config, `{"defaults":{"captureLines":0}}`)
		metadata := w.paneMarker(server, pane)
		target := strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{session_name}:#{window_index}.#{pane_index}"))
		for _, selector := range []string{"aLiCe", pane, target} {
			got := caller.jsonCommand("check", selector)
			requireSubset(t, got, map[string]any{"target": selector, "pane": pane, "lines": float64(0),
				"identity": map[string]any{"name": "Alice", "canonicalName": "alice"}})
			if keys := slices.Sorted(maps.Keys(got)); !reflect.DeepEqual(keys, []string{"identity", "lines", "output", "pane", "target"}) ||
				!strings.Contains(got["output"].(string), marker) {
				t.Fatalf("check %s: %v", selector, got)
			}
		}
		maximum := caller.jsonCommand("read", "Alice", "--lines=2147483647")
		if maximum["lines"] != float64(2147483647) || !strings.Contains(maximum["output"].(string), marker) {
			t.Fatalf("maximum %v", maximum)
		}
		if got := w.paneMarker(server, pane); got != metadata {
			t.Fatalf("metadata %q, was %q", got, metadata)
		}
		human := caller.run("check", "Alice", "--lines", "0")
		if out := string(human.Stdout); human.ExitCode != 0 || len(human.Stderr) != 0 ||
			!strings.Contains(out, "OUTPUT Alice "+pane+"\n") || !strings.Contains(out, marker) {
			t.Fatalf("human check %+v %q %q", human, human.Stdout, human.Stderr)
		}
		caller.jsonCommand("unbind")
		unbound := caller.jsonCommand("read", pane, "0")
		if _, has := unbound["identity"]; has || unbound["pane"] != pane || !strings.Contains(unbound["output"].(string), marker) {
			t.Fatalf("unbound %v", unbound)
		}
		caller.preflightError(3, "PANE_NOT_FOUND", "check", "%999999")
	})
}

// Ported: reports typed storage denial after bound-caller preflight without
// launching or rebinding.
func TestCheckRoutingProcessStorageDenial(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, server := w.paneCaller()
		pane := caller.env["TMUX_PANE"]
		caller.jsonCommand("name", "-s", "Existing")
		before := w.durableIdentityState()
		metadata := w.paneMarker(server, pane)
		marker := filepath.Join(w.sandbox, "must-not-launch")
		if err := os.Chmod(w.root, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(w.root, 0o700) })
		for _, args := range [][]string{{"whoami"}, {"name", "NewIdentity"}} {
			caller.preflightError(1, "STORAGE_NOT_WRITABLE", args...)
		}
		launch := caller.run("run", "NewIdentity", "/bin/sh", "-c", "touch "+shellWord(marker))
		if stderr := string(launch.Stderr); launch.ExitCode != 1 || len(launch.Stdout) != 0 ||
			!strings.Contains(stderr, w.root) || !strings.Contains(stderr, "No command was launched") {
			t.Fatalf("run %+v stdout %q stderr %q", launch, launch.Stdout, launch.Stderr)
		}
		requireMissing(t, marker)
		if got := w.paneMarker(server, pane); got != metadata {
			t.Fatalf("metadata %q, was %q", got, metadata)
		}
		if err := os.Chmod(w.root, 0o700); err != nil {
			t.Fatal(err)
		}
		requireJSONEqual(t, "durable state", w.durableIdentityState(), before)
		caller.jsonCommand("whoami")
	})
}

// Ported edge: the C-locale UTF-8 capture is TestDirectCheckOutsideTmux
// PreservesCLocaleCaptureMatchesNative; this adds the real socket denial
// under the C locale, which stores nothing and recovers.
func TestCheckRoutingProcessSocketDenial(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		const marker = "UTF-8: 日本語 café 🦀"
		caller, server, pane := w.diagnosticPane(marker)
		caller.env["LANG"], caller.env["LC_ALL"] = "C", "C"
		baseline := caller.jsonCommand("check", pane, "0")
		if !strings.Contains(baseline["output"].(string), marker) {
			t.Fatalf("baseline %v", baseline)
		}
		before := w.durableIdentityState()
		info, err := os.Stat(server.Socket)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(server.Socket, 0); err != nil {
			t.Fatal(err)
		}
		denied := caller.run("name", "DeniedSocket", "--json")
		if err := os.Chmod(server.Socket, info.Mode().Perm()); err != nil {
			t.Fatal(err)
		}
		var doc struct{ Error struct{ Code string } }
		if denied.ExitCode != 1 || len(denied.Stderr) != 0 || json.Unmarshal(denied.Stdout, &doc) != nil || doc.Error.Code != "TMUX_PERMISSION_DENIED" {
			t.Fatalf("denied %+v stdout %q stderr %q", denied, denied.Stdout, denied.Stderr)
		}
		requireJSONEqual(t, "durable state", w.durableIdentityState(), before)
		requireJSONEqual(t, "recovered", caller.jsonCommand("check", pane, "0"), baseline)
	})
}

// Ported: routes the recorded socket rather than an equal local pane ID,
// with and without a copied server UUID.
func TestCheckRoutingProcessRecordedSocket(t *testing.T) {
	t.Parallel()
	for _, copyUUID := range []bool{false, true} {
		t.Run(fmt.Sprintf("copied-uuid-%t", copyUUID), func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				first, firstServer, pane := w.diagnosticPane("recorded-socket-only")
				id := first.jsonCommand("name", "Foreign")["id"].(string)
				second, secondServer := w.catCaller()
				if second.env["TMUX_PANE"] != pane {
					t.Fatalf("second pane %s, first %s", second.env["TMUX_PANE"], pane)
				}
				if copyUUID {
					metadata := jsonValue(t, []byte(w.paneMarker(firstServer, pane))).(map[string]any)
					secondServer.Run("set-option", "-s", w.serverIDOption(), field(metadata, "globalIdentity.serverId").(string))
				}
				requireSubset(t, second.jsonCommand("list", "Foreign"), map[string]any{"identity.name": "Foreign", "presence": "active"})
				before := w.durableIdentityState()
				traced, trace := traceTmux(t, second.outside())
				for _, argv := range [][]string{{"check", "Foreign"}, {"check", id, "--capture-only", "--expect-name", "foreign"}} {
					trace.clear()
					got := traced.jsonCommand(argv...)
					if got["pane"] != pane || !strings.Contains(got["output"].(string), "recorded-socket-only") {
						t.Fatalf("%q: %v", argv, got)
					}
					var captures []string
					for _, line := range trace.invocations() {
						if strings.HasPrefix(line, "capture-pane\t") {
							captures = append(captures, line)
						}
					}
					if len(captures) != 1 || !strings.Contains(captures[0], firstServer.Socket) || strings.Contains(captures[0], secondServer.Socket) {
						t.Fatalf("%q captures %q", argv, captures)
					}
				}
				after := w.durableIdentityState()
				// Reconciliation may refresh only the binding's observation time.
				for i, binding := range after["bindings"].([]map[string]any) {
					previous := before["bindings"].([]map[string]any)[i]
					was, errWas := time.Parse(time.RFC3339Nano, fmt.Sprint(previous["last_verified_at"]))
					now, errNow := time.Parse(time.RFC3339Nano, fmt.Sprint(binding["last_verified_at"]))
					if errWas != nil || errNow != nil || now.Before(was) {
						t.Fatalf("verification time went back: %v -> %v (%v, %v)", previous, binding, errWas, errNow)
					}
					binding["last_verified_at"] = previous["last_verified_at"]
				}
				requireJSONEqual(t, "durable state", after, before)
				second.jsonCommand("talk", "Foreign", "recorded-recipient", "--detach")
				waitPaneText(t, firstServer, pane, "recorded-recipient")
				if got := w.paneMarker(secondServer, pane); got != "" {
					t.Fatalf("second pane metadata %q", got)
				}
			})
		})
	}
}

// Ported: keeps selected-name inspection bounded among unrelated unbound panes.
func TestCheckRoutingProcessBoundedInspection(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, server, pane := w.diagnosticPane("scoped-native-check")
		caller.jsonCommand("name", "Scoped")
		traced, trace := traceTmux(t, caller.outside())
		capture := func() []string {
			t.Helper()
			trace.clear()
			if got := traced.jsonCommand("check", "Scoped"); !strings.Contains(got["output"].(string), "scoped-native-check") {
				t.Fatalf("check %v", got)
			}
			return trace.invocations()
		}
		small := capture()
		for index := range 30 {
			server.Run("new-window", "-d", "-t", "t:", "-n", fmt.Sprintf("unbound-%d", index), "sleep 300")
		}
		large := capture()
		if len(small) != 2 || len(large) != len(small) || trace.count("capture-pane") != 1 || trace.count("list-panes") != 1 {
			t.Fatalf("small %q\nlarge %q", small, large)
		}
		for _, line := range large {
			if strings.HasPrefix(line, "list-panes\t") && (!strings.Contains(line, " -f ") || !strings.Contains(line, pane)) {
				t.Fatalf("unscoped pane query %q", line)
			}
		}
	})
}

// Ported: returns failure without partial output after a capture exit,
// overflow or timeout.
func TestCheckRoutingProcessCaptureFault(t *testing.T) {
	t.Parallel()
	for _, fault := range []string{"exit", "overflow", "timeout"} {
		t.Run(fault, func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				caller, server := w.paneCaller()
				pane := caller.env["TMUX_PANE"]
				traced, _ := traceTmux(t, caller)
				traced.env["TMT_TEST_CAPTURE_FAULT"] = fault
				result := traced.run("check", pane, "--json")
				var doc map[string]any
				if result.ExitCode != 1 || len(result.Stderr) != 0 || json.Unmarshal(result.Stdout, &doc) != nil ||
					field(doc, "error.code") != "ERROR" || doc["output"] != nil || strings.Contains(string(result.Stdout), "\x00") {
					t.Fatalf("%s: %+v stdout %.200q stderr %q", fault, result, result.Stdout, result.Stderr)
				}
				if got := w.paneMarker(server, pane); got != "" {
					t.Fatalf("metadata %q", got)
				}
			})
		})
	}
}

// Ported edge: TestImplicitExternalCallerAttributesSenderMatchesNative runs
// this driver against an offline recipient; here an external host caller
// with no tmux context checks and talks to a recorded tmux recipient.
func TestCheckRoutingProcessExternalCaller(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, server, pane := w.diagnosticPane("reverse-host-capture")
		caller.jsonCommand("name", "Reverse")
		dir := filepath.Join(w.sandbox, "external-caller-driver")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		write := func(name, content string) { writeFixture(t, filepath.Join(dir, name), content) }
		socket := filepath.Join(dir, "herdr.sock")
		write("capabilities", `{"ok":{"protocols":[1],"kind":"host","name":"herdr","version":"0.0.0-test","ops":["caller","server","resolve-target","snapshot","publish","clear"],"paneId":{"prefix":"herdr-"},"target":"h{n}","callerEnv":["FIXTURE_HERDR_PANE"]}}`)
		write("caller", fmt.Sprintf(`{"ok":{"pane":{"id":"herdr-1","socket":%q,"shellPid":%d}}}`, socket, os.Getpid()))
		write("server", fmt.Sprintf(`{"ok":{"server":{"socket":%q,"pid":%d,"startTime":"opaque"}}}`, socket, os.Getpid()))
		write("snapshot", fmt.Sprintf(`{"ok":{"panes":[{"id":"herdr-1","panePid":%d,"command":"sh","target":"h1","cwd":null,"agentName":null,"suggestedName":null,"marker":__MARKER__}]}}`, os.Getpid()))
		write("marker", "null")
		driver := filepath.Join(dir, "tmt-driver-herdr")
		linkFixtureScript(t, driver, herdrFixtureDriver+"\n# "+driver+"\n")
		w.jsonCommand("driver", "install", driver, "--yes")
		external := caller.outside()
		external.env["FIXTURE_HERDR_PANE"] = "herdr-1"
		got := external.jsonCommand("check", "Reverse")
		if got["pane"] != pane || !strings.Contains(got["output"].(string), "reverse-host-capture") {
			t.Fatalf("check %v", got)
		}
		external.jsonCommand("talk", "Reverse", "reverse-host-send", "--detach")
		waitPaneText(t, server, pane, "reverse-host-send")
		if calls := string(mustRead(t, filepath.Join(dir, "calls"))); !strings.Contains(calls, "caller") {
			t.Fatalf("driver calls %q", calls)
		}
	})
}
