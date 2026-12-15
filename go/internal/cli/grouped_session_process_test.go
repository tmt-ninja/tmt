//go:build darwin || linux

package cli

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

type paneTargetRow struct {
	id, target string
	attached   int
}

func paneTargetRows(t *testing.T, server *tmuxtest.Server, pane string) []paneTargetRow {
	t.Helper()
	var rows []paneTargetRow
	for line := range strings.SplitSeq(strings.TrimSpace(server.Run("list-panes", "-a", "-F",
		"#{pane_id}|#{session_name}:#{window_index}.#{pane_index}|#{session_attached}")), "\n") {
		fields := strings.Split(line, "|")
		if len(fields) != 3 || fields[0] != pane {
			continue
		}
		attached, err := strconv.Atoi(fields[2])
		if err != nil {
			t.Fatalf("pane row %q", line)
		}
		rows = append(rows, paneTargetRow{fields[0], fields[1], attached})
	}
	return rows
}

// repeatedTargets requires pane to be listed at two or more targets.
func repeatedTargets(t *testing.T, server *tmuxtest.Server, pane string) []paneTargetRow {
	t.Helper()
	rows := paneTargetRows(t, server, pane)
	targets := map[string]bool{}
	for _, row := range rows {
		targets[row.target] = true
	}
	if len(rows) < 2 || len(targets) < 2 {
		t.Fatalf("pane %s is not repeated: %v", pane, rows)
	}
	return rows
}

func attachedTarget(t *testing.T, server *tmuxtest.Server, pane string) string {
	t.Helper()
	var attached []string
	for _, row := range repeatedTargets(t, server, pane) {
		if row.attached > 0 {
			attached = append(attached, row.target)
		}
	}
	if len(attached) != 1 {
		t.Fatalf("attached targets of %s: %v", pane, attached)
	}
	return attached[0]
}

// attachClient attaches an interactive client to session on a pseudo
// terminal, through the focus tests' client.
func attachClient(t *testing.T, server *tmuxtest.Server, session string) {
	t.Helper()
	script, err := exec.LookPath("script")
	if err != nil {
		t.Skip("script is required for a private interactive client")
	}
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	focusWorld{t: t, server: server, tmux: tmux, script: script}.attach(session)
}

// defaultCatCaller is catCaller on the default socket of a private
// TMUX_TMPDIR namespace: a cold stripped descendant finds its server only
// there, as in Docker.
func (w *cliProcessWorld) defaultCatCaller() (*cliProcessWorld, *tmuxtest.Server) {
	w.t.Helper()
	base, server := w.defaultPaneCaller()
	return base.windowProgram(server, "/bin/sh", "-c", "exec cat"), server
}

// defaultPaneCaller is paneCaller on the default socket of a private
// TMUX_TMPDIR namespace, which outside callers also reach.
func (w *cliProcessWorld) defaultPaneCaller() (*cliProcessWorld, *tmuxtest.Server) {
	w.t.Helper()
	server := tmuxtest.StartDefault(w.t)
	base, _ := w.paneCallerOn(server)
	base.env["TMUX_TMPDIR"] = filepath.Dir(filepath.Dir(server.Socket))
	return base, server
}

// realCLI is a CLI process started inside a pane, as the pane's descendant.
type realCLI struct {
	t         *testing.T
	dir, pane string
}

// realCLIPane opens a window in session whose shell waits for release, then
// runs the CLI with args (callers pass --json themselves) and keeps the pane
// open. REAL_CLI_STRIP in extra removes TMUX_PANE ("pane"), TMUX ("tmux")
// or both ("both"); REAL_CLI_PANE replaces TMUX_PANE.
func (w *cliProcessWorld) realCLIPane(base *cliProcessWorld, server *tmuxtest.Server, session string, extra map[string]string, args ...string) *realCLI {
	w.t.Helper()
	dir := w.t.TempDir()
	env := maps.Clone(base.env)
	delete(env, "TMUX")
	delete(env, "TMUX_PANE")
	maps.Copy(env, extra)
	var private []string
	for _, key := range slices.Sorted(maps.Keys(env)) {
		private = append(private, key+"="+env[key])
	}
	const script = `n=0
while [ ! -e release ]; do
	n=$((n + 1)); [ "$n" -le 3000 ] || exit 124
	/bin/sleep 0.01
done
# env -i: the CLI sees only the private environment, never the host
# variables the tmux server inherited.
case "${REAL_CLI_STRIP-}" in
both) set -- /usr/bin/env -i "$@" ;;
pane) set -- /usr/bin/env -i "TMUX=$TMUX" "$@" ;;
tmux) set -- /usr/bin/env -i "TMUX_PANE=$TMUX_PANE" "$@" ;;
*) set -- /usr/bin/env -i "TMUX=$TMUX" "TMUX_PANE=${REAL_CLI_PANE:-$TMUX_PANE}" "$@" ;;
esac
"$@" > stdout 2> stderr
printf '%s' "$?" > exit.tmp && mv exit.tmp exit
exec cat`
	command := []string{"new-window", "-d", "-P", "-F", "#{pane_id}", "-t", session + ":", "-c", dir}
	for _, key := range slices.Sorted(maps.Keys(env)) {
		command = append(command, "-e", key+"="+env[key])
	}
	command = append(command, "/bin/sh", "-c", script, "real-cli")
	command = append(append(command, private...), w.executable)
	pane := strings.TrimSpace(server.Run(append(command, args...)...))
	return &realCLI{t: w.t, dir: dir, pane: pane}
}

// run releases the CLI and returns its exit code, document and stderr.
func (r *realCLI) run() (int, map[string]any, string) {
	r.t.Helper()
	code, stdout, stderr := r.runText()
	var doc map[string]any
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		r.t.Fatalf("stdout %q: %v", stdout, err)
	}
	return code, doc, stderr
}

// runText releases the CLI and returns its exit code, stdout and stderr.
func (r *realCLI) runText() (int, string, string) {
	r.t.Helper()
	writeFixture(r.t, filepath.Join(r.dir, "release"), "")
	waitForPrivateFake(r.t, r.t.Context(), func() (bool, error) {
		_, err := os.Stat(filepath.Join(r.dir, "exit"))
		return err == nil, nil
	})
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(r.dir, name))
		if err != nil {
			r.t.Fatal(err)
		}
		return string(data)
	}
	code, err := strconv.Atoi(read("exit"))
	if err != nil {
		r.t.Fatal(err)
	}
	return code, read("stdout"), read("stderr")
}

func (w *cliProcessWorld) identityIDNamed(name string) string {
	w.t.Helper()
	rows := w.rows("SELECT id FROM identities WHERE retired_at_ms IS NULL AND canonical_name = '" + strings.ToLower(name) + "'")
	if len(rows) != 1 {
		w.t.Fatalf("identity %s: %v", name, rows)
	}
	return rows[0]["id"].(string)
}

// realName binds name from a CLI inside a new pane, optionally linking its
// window into another session before the CLI runs.
func (w *cliProcessWorld) realName(base *cliProcessWorld, server *tmuxtest.Server, name string, strip bool, linkTo string) string {
	w.t.Helper()
	extra := map[string]string{}
	if strip {
		extra["REAL_CLI_STRIP"] = "both"
	}
	real := w.realCLIPane(base, server, "t", extra, "--json", "name", name)
	if linkTo != "" {
		window := paneTarget(server, real.pane)
		server.Run("link-window", "-s", window[:strings.LastIndex(window, ".")], "-t", linkTo+":")
	}
	repeatedTargets(w.t, server, real.pane)
	code, doc, stderr := real.run()
	if code != 0 || stderr != "" {
		w.t.Fatalf("real name: exit %d %v %q", code, doc, stderr)
	}
	requireJSONEqual(w.t, "real name", doc, map[string]any{"bound": true, "session": map[string]any{"unbound": nil},
		"id": w.identityIDNamed(name), "name": name, "pane": real.pane, "lifetime": "temporary"})
	return real.pane
}

// exerciseBoundPane binds name to the agent's pane, which carries opaque
// metadata, and checks scoped whoami, list, a refused conflict and a
// durable talk.
func (w *cliProcessWorld) exerciseBoundPane(base *cliProcessWorld, agent *mockAgent, name, peerName, peerPane, prefix string) {
	t, server, pane := w.t, agent.server, agent.pane
	t.Helper()
	opaque := map[string]any{"version": float64(1), "unrelated": "preserve grouped-session evidence",
		"nested": map[string]any{"source": "e2e", "enabled": true}}
	encoded, _ := json.Marshal(opaque)
	server.Run("set-option", "-p", "-t", pane, w.agentOption(), string(encoded))
	peerBefore := w.paneMarker(server, peerPane)

	added := base.jsonCommand("add", pane, name)
	id, peerID := w.identityIDNamed(name), w.identityIDNamed(peerName)
	requireJSONEqual(t, "add", added, map[string]any{"bound": true, "session": map[string]any{"unbound": nil},
		"id": id, "name": name, "pane": pane, "lifetime": "temporary"})
	afterAdd := w.paneMarker(server, pane)
	var marker map[string]any
	if err := json.Unmarshal([]byte(afterAdd), &marker); err != nil {
		t.Fatalf("marker %q: %v", afterAdd, err)
	}
	for key, value := range opaque {
		requireJSONEqual(t, "opaque "+key, marker[key], value)
	}

	// whoami runs inside a pane, so its process ancestry (the caller-kind
	// evidence) is the pane's and not the test runner's.
	traced, trace := traceTmux(t, base)
	// The process world marks every CLI as an agent (TMT_AGENT); the e2e
	// caller had no such mark.
	delete(traced.env, "TMT_AGENT")
	code, whoami, stderr := w.realCLIPane(traced, server, "t", map[string]string{"REAL_CLI_PANE": pane}, "--json", "whoami").run()
	// The native oracle predates callerKind (#7421); the Go CLI must say human.
	kind, hasKind := whoami["callerKind"]
	if code != 0 || stderr != "" || (hasKind && kind != "human") || (!hasKind && !strings.HasSuffix(t.Name(), "/native")) {
		t.Fatalf("whoami exit %d %v %q", code, whoami, stderr)
	}
	delete(whoami, "callerKind")
	requireJSONEqual(t, "whoami", whoami, map[string]any{"interfaceKind": "container", "sessionState": "unknown",
		"bound": true, "session": map[string]any{"unbound": nil}, "id": id, "name": name, "pane": pane, "lifetime": "temporary"})
	var paneQueries []string
	for _, invocation := range trace.invocations() {
		if strings.HasPrefix(invocation, "list-panes\t") {
			paneQueries = append(paneQueries, invocation)
		}
		if strings.HasPrefix(invocation, "show-options\t") && strings.Contains(invocation, " -p ") {
			t.Fatalf("scoped whoami read pane options: %q", invocation)
		}
	}
	if len(paneQueries) != 1 || !strings.Contains(paneQueries[0], " -f ") {
		t.Fatalf("scoped whoami pane queries %q", paneQueries)
	}

	listed := map[string]map[string]any{}
	for _, item := range base.jsonCommand("list")["identities"].([]any) {
		row := item.(map[string]any)
		listed[row["name"].(string)] = row
	}
	if len(listed) != 2 {
		t.Fatalf("list %v", listed)
	}
	requireSubset(t, listed[name], map[string]any{"id": id, "canonicalName": strings.ToLower(name), "lifetime": "temporary", "pane": pane})
	requireSubset(t, listed[peerName], map[string]any{"id": peerID, "lifetime": "temporary", "pane": peerPane})

	target := paneTarget(server, pane)
	focused := base.jsonCommand("list", target)
	requireSubset(t, focused, map[string]any{"target": target, "identity.id": id, "identity.name": name,
		"identity.canonicalName": strings.ToLower(name), "identity.lifetime": "temporary", "pane.id": pane})
	observed := false
	for _, row := range paneTargetRows(t, server, pane) {
		observed = observed || row.target == field(focused, "pane.target")
	}
	if !observed {
		t.Fatalf("focused target %v is not a listed target", field(focused, "pane.target"))
	}

	before, markerBefore := w.durableIdentityState(), w.paneMarker(server, pane)
	conflict := base.run("add", pane, "ConflictingName", "--json")
	if conflict.ExitCode != 5 {
		t.Fatalf("conflict %+v", conflict)
	}
	requireJSONEqual(t, "conflict", w.documentOf(conflict, nil), map[string]any{"error": map[string]any{
		"code": "PANE_ALREADY_BOUND", "message": "Pane is already bound to another name."}})
	after := w.durableIdentityState()
	if w.paneMarker(server, pane) != markerBefore || markerBefore != afterAdd || w.paneMarker(server, peerPane) != peerBefore {
		t.Fatal("conflict changed pane metadata")
	}
	requireJSONEqual(t, "bindings", after["bindings"], before["bindings"])
	requireJSONEqual(t, "profiles", after["profiles"], before["profiles"])

	message := prefix + " exact durable reply"
	talk := base.jsonCommand("talk", name, message, "--no-preamble", "--timeout", "10")
	requestID, _ := talk["requestId"].(string)
	if talk["status"] != "completed" || !requestIDShape.MatchString(requestID) || talk["response"] != "mock-agent response: "+message {
		t.Fatalf("talk %v", talk)
	}
	agent.waitEvent("submitted", requestID)
	if agent.file(requestID+".message") != message || agent.file(requestID+".body") != "mock-agent response: "+message {
		t.Fatalf("delivered %q", agent.file(requestID+".message"))
	}
	requireSubset(t, w.jsonCommand("result", requestID), map[string]any{"status": "completed", "requestId": requestID,
		"response": "mock-agent response: " + message})
}

// requireAttachedTarget checks that focused and full list report the one
// attached target of the agent's pane.
func (w *cliProcessWorld) requireAttachedTarget(base *cliProcessWorld, server *tmuxtest.Server, pane, name string) {
	w.t.Helper()
	attached := attachedTarget(w.t, server, pane)
	if got := field(base.jsonCommand("list", paneTarget(server, pane)), "pane.target"); got != attached {
		w.t.Fatalf("focused target %v, attached %s", got, attached)
	}
	for _, item := range base.jsonCommand("list")["identities"].([]any) {
		if row := item.(map[string]any); row["name"] == name && row["target"] != attached {
			w.t.Fatalf("listed target %v, attached %s", row["target"], attached)
		}
	}
}

// Ported: grouped and linked tmux pane identity evidence
// (grouped-session.e2e). The e2e harness's own cleanup check is not ported.
func TestGroupedSessionProcess(t *testing.T) {
	t.Parallel()
	// Ported: deduplicates grouped-session caller evidence for a cold
	// stripped descendant.
	t.Run("grouped session", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			base, server := w.defaultCatCaller()
			server.Run("new-session", "-d", "-t", "t", "-s", "grouped")
			attachClient(t, server, "t")
			repeatedTargets(t, server, base.env["TMUX_PANE"])
			descendant := w.realName(base, server, "GroupedDescendant", true, "")
			explicit := w.mockAgent(base, server, nil)
			repeatedTargets(t, server, explicit.pane)
			w.exerciseBoundPane(base, explicit, "GroupedExplicit", "GroupedDescendant", descendant, "grouped")
			w.requireAttachedTarget(base, server, explicit.pane, "GroupedExplicit")
			if descendant == explicit.pane {
				t.Fatal("descendant bound the explicit pane")
			}
		})
	})

	// Ported: keeps linked-window duplicate rows stable with complete caller
	// context.
	t.Run("linked window", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			base, server := w.catCaller()
			explicit := w.mockAgent(base, server, nil)
			server.Run("new-session", "-d", "-s", "independent", "-n", "placeholder", "/bin/sh", "-c", "exec cat")
			window := paneTarget(server, explicit.pane)
			server.Run("link-window", "-s", window[:strings.LastIndex(window, ".")], "-t", "independent:")
			attachClient(t, server, "independent")
			for _, row := range repeatedTargets(t, server, explicit.pane) {
				if strings.HasPrefix(row.target, "t:") && row.attached != 0 {
					t.Fatalf("unattached session reports a client: %v", row)
				}
			}
			descendant := w.realName(base, server, "LinkedDescendant", false, "independent")
			w.exerciseBoundPane(base, explicit, "LinkedExplicit", "LinkedDescendant", descendant, "linked")
			w.requireAttachedTarget(base, server, explicit.pane, "LinkedExplicit")
			if descendant == explicit.pane {
				t.Fatal("descendant bound the explicit pane")
			}
			repeatedTargets(t, server, explicit.pane)
		})
	})
}
