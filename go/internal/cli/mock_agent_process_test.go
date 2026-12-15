package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// mockAgentScript is the e2e mock-agent.mjs as a pane program: it reads the
// pane's input, answers each framed request through the public reply
// command and records what it saw under $MOCK_DIR. Notices and the frame's
// guidance line are input, never a prompt. Each request is answered in its
// own background subshell, so same-pane requests stay independent.
//
// Settings (environment):
//
//	MOCK_MODE     respond (default), silent, fake-marker, virtualized (a
//	              202-line body; the pane shows only its last three lines)
//	MOCK_INPUT    stdin (default) or message: how the body reaches reply
//	MOCK_BODY     a file whose exact bytes are every reply's body; default
//	              "mock-agent response: <message>"
//	MOCK_GATE     1: wait for $MOCK_DIR/<id>.release (or release, which
//	              opens the gate for every request) before replying
//	MOCK_HOLD     1: after a committed reply, wait for <id>.closed before
//	              recording "submitted", like a reply child held open
//	MOCK_AFTER    retry (identical second reply), conflict (different
//	              second body) or wrong-id (reply to <id>-wrong only)
//
// Files: input (every line read), events (one "<event> <id>" line each),
// <id>.message, <id>.receipt, <id>.frame (its opening line), <id>.command
// (the frame's reply line), <id>.body,
// <id>.guidance, <id>.reply[.err] and <id>.<after>[.err] (reply output).
const mockAgentScript = `#!/bin/sh
d=$MOCK_DIR
event() { printf '%s %s\n' "$1" "$2" >> "$d/events"; }
reply() { # reply <file> <request> <receipt> <body file>
	if [ "${MOCK_INPUT:-stdin}" = message ]; then
		body=$(cat "$4"; printf x)
		"$MOCK_TMT" reply "$2" --receipt "$3" --message "${body%x}" --json > "$d/$1" 2> "$d/$1.err"
	else
		"$MOCK_TMT" reply "$2" --receipt "$3" --stdin --json < "$4" > "$d/$1" 2> "$d/$1.err"
	fi
}
await() { # await <file> [<file>]: bounded wait for a test-owned release file
	n=0
	while [ ! -e "$1" ] && [ ! -e "${2:-$1}" ]; do
		n=$((n + 1)); [ "$n" -le 1000 ] || { event timeout "$1"; exit 1; }
		sleep 0.01
	done
}
answer() { # answer <request> <receipt>, after <id>.message exists
	id=$1
	event request "$id"
	case "${MOCK_MODE:-respond}" in
	silent) event silent "$id"; return ;;
	fake-marker) printf 'RESPONSE-END-%s\n' "$id"; event fake-marker "$id"; return ;;
	esac
	message=$(cat "$d/$id.message")
	if [ "${MOCK_MODE:-respond}" = virtualized ]; then
		{
			printf 'VIRTUALIZED-BEGIN:%s\n' "$message"
			n=1
			while [ "$n" -le 200 ]; do printf 'VIRTUALIZED-LINE-%03d:%s\n' "$n" "$message"; n=$((n + 1)); done
			printf 'VIRTUALIZED-END:%s' "$message"
		} > "$d/$id.body"
		# Render only the tail, as a virtualized terminal UI does.
		printf '\033[2J\033[3J\033[H%s\nRESPONSE-END-%s\n' "$(tail -n 3 "$d/$id.body")" "$id"
	elif [ -n "${MOCK_BODY-}" ]; then cp "$MOCK_BODY" "$d/$id.body"
	else { printf 'mock-agent response: '; cat "$d/$id.message"; } > "$d/$id.body"; fi
	[ "${MOCK_GATE-}" = 1 ] && await "$d/$id.release" "$d/release"
	target=$id; [ "${MOCK_AFTER-}" = wrong-id ] && target=$id-wrong
	if ! reply "$id.reply" "$target" "$2" "$d/$id.body"; then event failure "$id"; return; fi
	[ "${MOCK_HOLD-}" = 1 ] && { event committed "$id"; await "$d/$id.closed"; }
	event submitted "$id"
	printf 'mock-agent summary: %s\n' "$message"
	event summary "$id"
	case "${MOCK_AFTER-}" in
	retry) reply "$id.retry" "$id" "$2" "$d/$id.body" && event retry "$id" ;;
	conflict)
		{ cat "$d/$id.body"; printf '\nconflict'; } > "$d/$id.conflict-body"
		reply "$id.conflict" "$id" "$2" "$d/$id.conflict-body" || event conflict "$id" ;;
	esac
}
message=
frame=
guidance=
event ready $$
while IFS= read -r line; do
	printf '%s\n' "$line" >> "$d/input"
	if [ -n "$guidance" ]; then
		printf '%s' "$line" > "$d/$guidance.guidance"; guidance=; continue
	fi
	if [ -n "$frame" ]; then
		[ "$line" = '</tmt-reply>' ] || { command=$line; continue; }
		opening=$frame
		frame=
		set -f; set -- $command; set +f
		if [ "$#" -ne 7 ] || [ "$2" != reply ] || [ "$4" != --receipt ]; then event failure frame; continue; fi
		printf '%s' "$message" > "$d/$3.message"
		printf '%s' "$5" > "$d/$3.receipt"
		printf '%s' "$command" > "$d/$3.command"
		printf '%s' "$opening" > "$d/$3.frame"
		message=
		guidance=$3
		answer "$3" "$5" &
		continue
	fi
	case "$line" in
	'<tmt-reply from="'*'">') frame=$line; command= ;;
	'▚ '*|'[tmt] '*|'  ✓ '*) event notice - ;;
	'') ;;
	*) message=${message:+$message
}$line ;;
	esac
done
wait
`

// mockAgent is one mock-agent pane of the caller's private server.
type mockAgent struct {
	t      *testing.T
	dir    string
	pane   string
	server *tmuxtest.Server
}

// mockAgent starts the script in a new window of the caller's server. The
// pane's environment is the caller's private one; tmux supplies its own
// TMUX and TMUX_PANE.
func (w *cliProcessWorld) mockAgent(caller *cliProcessWorld, server *tmuxtest.Server, settings map[string]string) *mockAgent {
	w.t.Helper()
	return w.mockAgentIn(w.sandbox, caller, server, settings)
}

// mockAgentIn is mockAgent with the pane started in dir.
func (w *cliProcessWorld) mockAgentIn(cwd string, caller *cliProcessWorld, server *tmuxtest.Server, settings map[string]string) *mockAgent {
	w.t.Helper()
	return w.startMockAgent([]string{"new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:", "-c", cwd}, "", caller, server, settings)
}

// mockAgentAt replaces the program of an existing pane with the mock, so the
// pane keeps its ID.
func (w *cliProcessWorld) mockAgentAt(pane string, caller *cliProcessWorld, server *tmuxtest.Server, settings map[string]string) *mockAgent {
	w.t.Helper()
	return w.startMockAgent([]string{"respawn-pane", "-k", "-t", pane, "-c", w.sandbox}, pane, caller, server, settings)
}

// startMockAgent runs the mock through command (new-window prints the new
// pane's ID; otherwise pane names it).
func (w *cliProcessWorld) startMockAgent(command []string, pane string, caller *cliProcessWorld, server *tmuxtest.Server, settings map[string]string) *mockAgent {
	w.t.Helper()
	dir := filepath.Join(w.t.TempDir(), "mock-agent")
	if err := os.Mkdir(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	script := filepath.Join(filepath.Dir(dir), "bin", "mock-agent")
	linkFixtureScript(w.t, script, mockAgentScript)
	env := maps.Clone(caller.env)
	delete(env, "TMUX")
	delete(env, "TMUX_PANE")
	maps.Copy(env, settings)
	env["MOCK_DIR"], env["MOCK_TMT"] = dir, w.executable
	args := slices.Clone(command)
	for _, key := range slices.Sorted(maps.Keys(env)) {
		args = append(args, "-e", key+"="+env[key])
	}
	agent := &mockAgent{t: w.t, dir: dir, server: server, pane: pane}
	if printed := strings.TrimSpace(server.Run(append(args, "/bin/sh", script)...)); pane == "" {
		agent.pane = printed
	}
	agent.waitEvent("ready", "")
	return agent
}

// events is the recorded "<event> <id>" lines, in order.
func (m *mockAgent) events() []string {
	m.t.Helper()
	data, err := os.ReadFile(filepath.Join(m.dir, "events"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		m.t.Fatal(err)
	}
	return strings.FieldsFunc(string(data), func(r rune) bool { return r == '\n' })
}

// has reports whether event was recorded for id ("" matches any id).
func (m *mockAgent) has(event, id string) bool {
	for _, line := range m.events() {
		name, rest, _ := strings.Cut(line, " ")
		if name == event && (id == "" || rest == id) {
			return true
		}
	}
	return false
}

func (m *mockAgent) count(event, id string) int {
	n := 0
	for _, line := range m.events() {
		if name, rest, _ := strings.Cut(line, " "); name == event && rest == id {
			n++
		}
	}
	return n
}

func (m *mockAgent) waitEvent(event, id string) {
	m.t.Helper()
	waitForPrivateFake(m.t, m.t.Context(), func() (bool, error) { return m.has(event, id), nil })
}

// requestFor waits for the request whose message is message and returns
// its ID.
func (m *mockAgent) requestFor(message string) string {
	m.t.Helper()
	var id string
	waitForPrivateFake(m.t, m.t.Context(), func() (bool, error) {
		for _, line := range m.events() {
			name, rest, _ := strings.Cut(line, " ")
			if name == "request" && m.file(rest+".message") == message {
				id = rest
				return true, nil
			}
		}
		return false, nil
	})
	return id
}

func (m *mockAgent) file(name string) string {
	data, err := os.ReadFile(filepath.Join(m.dir, name))
	if err != nil {
		return ""
	}
	return string(data)
}

// replyDocument is the JSON the mock's reply command printed into name.
func (m *mockAgent) replyDocument(name string) map[string]any {
	m.t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(m.file(name)), &doc); err != nil {
		m.t.Fatalf("%s: %q stderr %q (%v)", name, m.file(name), m.file(name+".err"), err)
	}
	return doc
}

// inputLines counts input lines equal to line.
func (m *mockAgent) inputLines(line string) int {
	n := 0
	for _, got := range strings.Split(m.file("input"), "\n") {
		if got == line {
			n++
		}
	}
	return n
}

func (m *mockAgent) release(name string) {
	m.t.Helper()
	writeFixture(m.t, filepath.Join(m.dir, name), "")
}

// agentWorld is the e2e fixture's own pane: a mock agent on a fresh private
// server, and a caller whose pane is that agent, so commands run "inside"
// it as the e2e runCli does. base is the server's first pane, running cat.
func (w *cliProcessWorld) agentWorld(settings map[string]string) (inPane *cliProcessWorld, agent *mockAgent, base *cliProcessWorld) {
	w.t.Helper()
	base, server := w.catCaller()
	agent = w.mockAgent(base, server, settings)
	return agent.caller(base), agent, base
}

// caller is base moved into the agent's pane.
func (m *mockAgent) caller(base *cliProcessWorld) *cliProcessWorld {
	in := *base
	in.env = maps.Clone(base.env)
	in.env["TMUX_PANE"] = m.pane
	return &in
}
