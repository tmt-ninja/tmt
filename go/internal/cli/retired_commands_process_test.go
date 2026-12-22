package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var (
	retiredCommands = [][]string{{"migrate"}, {"migrate", "--dry-run"}, {"migrate", "--cleanup"}, {"migrate", "--dry-run", "--cleanup"}}
	legacyUpdate    = []string{"update", "SharedIdentity", "--pane", "%999", "--remark", "must not update"}
	helpNeighbors   = []string{"help", "init", "ls", "add", "name", "rm", "mv", "talk", "check", "whoami", "unbind", "config",
		"preamble", "x", "identity", "role", "reply", "result", "install", "completion", "upgrade", "learn"}
	visibleHelpAliases = [][2]string{{"name", "this"}, {"talk", "send"}, {"check", "read"}, {"upgrade", "update"}}
	unknownCommand     = regexp.MustCompile(`(?i)unknown command|unrecognized subcommand`)
	legacyArgument     = regexp.MustCompile(`(?i)unexpected argument|unknown option`)
)

// requireUsage checks a refused command: human mode writes only stderr,
// JSON mode writes exactly one USAGE_ERROR document.
func (w *cliProcessWorld) requireUsage(result ports.Bounded, jsonMode bool, message *regexp.Regexp) {
	w.t.Helper()
	if result.ExitCode != 1 {
		w.t.Fatalf("exit %d stdout %q stderr %q", result.ExitCode, result.Stdout, result.Stderr)
	}
	if !jsonMode {
		if len(result.Stdout) != 0 || !message.Match(result.Stderr) {
			w.t.Fatalf("human stdout %q stderr %q", result.Stdout, result.Stderr)
		}
		return
	}
	var doc struct {
		Error map[string]string `json:"error"`
	}
	if len(result.Stderr) != 0 || json.Unmarshal(result.Stdout, &doc) != nil || len(doc.Error) != 2 ||
		doc.Error["code"] != "USAGE_ERROR" || !message.MatchString(doc.Error["message"]) {
		w.t.Fatalf("json stdout %q stderr %q", result.Stdout, result.Stderr)
	}
}

func (w *cliProcessWorld) durableSnapshot() map[string]any {
	w.t.Helper()
	return map[string]any{
		"identities": w.rows("SELECT * FROM identities ORDER BY canonical_name"),
		"bindings":   w.rows("SELECT * FROM bindings ORDER BY id"),
		"profiles":   w.rows("SELECT * FROM role_profiles ORDER BY identity_id"),
		"migrations": w.rows("SELECT * FROM _migrations ORDER BY version"),
	}
}

// Ported: retired legacy registry commands (retired-commands.e2e).
func TestRetiredCommandsProcess(t *testing.T) {
	t.Parallel()
	// Ported: rejects every retired command and flag before opening resources.
	t.Run("rejected before resources", func(t *testing.T) {
		t.Parallel()
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			for _, args := range retiredCommands {
				w.requireUsage(w.run(args...), false, unknownCommand)
			}
			w.requireNoDatabase()
		})
	})
	t.Run("legacy update arguments rejected before resources", func(t *testing.T) {
		t.Parallel()
		requireHostedUpdateRows(t)
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.requireUsage(w.run(legacyUpdate...), false, legacyArgument)
			w.requireNoDatabase()
		})
	})

	// Ported: rejects retired commands in human and JSON modes without
	// changing legacy, metadata, or SQLite state.
	stateKept := func(t *testing.T, rows [][]string, message *regexp.Regexp) {
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, base := w.agentWorld(nil)
			server, pane := self.server, self.pane
			peer := w.mockAgent(base, server, nil)
			caller.jsonCommand("name", "SharedIdentity")
			caller.jsonCommand("add", peer.pane, "PeerIdentity")
			caller.jsonCommand("role", "set", "Shared profile")
			caller.jsonCommand("role", "set", "Peer profile", "--identity", "PeerIdentity")
			metadata := jsonValue(t, []byte(w.paneMarker(server, pane))).(map[string]any)
			metadata["workspaces"] = map[string]any{w.sandbox: map[string]any{"name": "SharedIdentity", "remark": "workspace metadata"}}
			data, err := json.Marshal(metadata)
			if err != nil {
				t.Fatal(err)
			}
			server.Run("set-option", "-p", "-t", pane, w.agentOption(), string(data))
			legacy := filepath.Join(w.sandbox, "tmux-team.json")
			legacyBytes := "{\n  \"SharedIdentity\": {\"pane\": \"" + pane + "\", \"remark\": \"legacy JSON\"}\n}\n"
			writeFixture(t, legacy, legacyBytes)
			selfBefore, peerBefore := w.paneMarker(server, pane), w.paneMarker(server, peer.pane)
			durableBefore := w.durableSnapshot()
			for _, args := range rows {
				caller.requireUsage(caller.run(args...), false, message)
				caller.requireUsage(caller.run(append(slices.Clone(args), "--json")...), true, message)
			}
			if string(mustRead(t, legacy)) != legacyBytes || w.paneMarker(server, pane) != selfBefore || w.paneMarker(server, peer.pane) != peerBefore {
				t.Fatal("refusals changed legacy JSON or pane metadata")
			}
			requireJSONEqual(t, "durable state", w.durableSnapshot(), durableBefore)
			const message = "update remove rm migrate --dry-run --cleanup remain message data"
			talk := caller.run("--json", "talk", "SharedIdentity", "--timeout", "8", "--", message)
			if talk.ExitCode != 0 || len(talk.Stderr) != 0 {
				t.Fatalf("talk %+v %q", talk, talk.Stderr)
			}
			result := w.documentOf(talk, nil)
			id, _ := result["requestId"].(string)
			requireSubset(t, result, map[string]any{"pane": pane, "identity.name": "SharedIdentity", "status": "completed"})
			if !strings.Contains(result["response"].(string), "mock-agent response: "+message) {
				t.Fatalf("talk %v", result)
			}
			self.waitEvent("submitted", id)
			if self.file(id+".message") != message || peer.has("request", "") {
				t.Fatalf("delivered %q; peer events %q", self.file(id+".message"), peer.events())
			}
		})
	}
	t.Run("rejected without state change", func(t *testing.T) {
		t.Parallel()
		stateKept(t, retiredCommands, unknownCommand)
	})
	t.Run("legacy update arguments rejected without state change", func(t *testing.T) {
		t.Parallel()
		requireHostedUpdateRows(t)
		stateKept(t, [][]string{legacyUpdate}, legacyArgument)
	})

	// Ported: omits retired names and flags from help and shell completion
	// while retaining neighboring commands.
	t.Run("help and completion", func(t *testing.T) {
		t.Parallel()
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			// Completion functions are named after the program, with "-" as "__".
			ident := strings.ReplaceAll(w.binary, "-", "__")
			retiredAbsent := func(output, shell string) {
				t.Helper()
				for _, flag := range []string{"--pane", "--remark", "--dry-run", "--cleanup"} {
					if strings.Contains(output, flag) {
						t.Fatalf("%s output has %s", shell, flag)
					}
				}
				switch shell {
				case "help":
					if regexp.MustCompile(`(?m)^\s+migrate\b`).MatchString(output) {
						t.Fatal("help lists migrate")
					}
				case "zsh":
					top := regexp.MustCompile(`(?ms)^_` + regexp.QuoteMeta(ident) + `_static_commands\(\) \{\n(.*?)^\}`).FindStringSubmatch(output)
					if top == nil || strings.Contains(top[1], "'migrate:") || strings.Contains(output, "_"+ident+"_static__subcmd__migrate_commands") {
						t.Fatalf("zsh top level %v", top)
					}
				case "bash":
					if slices.Contains(bashCommands(t, output, ident), "migrate") || strings.Contains(output, ident+",migrate)") ||
						strings.Contains(output, ident+"__subcmd__migrate)") {
						t.Fatal("bash completion offers migrate")
					}
				}
			}
			neighborsPresent := func(output, shell string) {
				t.Helper()
				names := slices.Clone(helpNeighbors)
				if shell != "help" {
					for _, alias := range visibleHelpAliases {
						names = append(names, alias[1])
					}
				}
				var bash []string
				if shell == "bash" {
					bash = bashCommands(t, output, ident)
				}
				for _, name := range names {
					var ok bool
					switch shell {
					case "help":
						ok = regexp.MustCompile(`(?m)^\s+` + name + `\b`).MatchString(output)
					case "zsh":
						ok = strings.Contains(output, "'"+name+":")
					case "bash":
						ok = slices.Contains(bash, name)
					}
					if !ok {
						t.Fatalf("%s lacks %s", shell, name)
					}
				}
			}
			help := w.run("help")
			if help.ExitCode != 0 {
				t.Fatalf("help %+v", help)
			}
			text := string(help.Stdout)
			neighborsPresent(text, "help")
			for _, alias := range visibleHelpAliases {
				if !regexp.MustCompile(`(?m)^\s+` + alias[0] + `\b[^\n]*\[alias: ` + alias[1] + `\]`).MatchString(text) {
					t.Fatalf("help lacks %s alias %s", alias[0], alias[1])
				}
			}
			// Accepted long spellings are hidden from help.
			for _, alias := range []string{"list", "rename", "remove"} {
				if regexp.MustCompile(`(?m)^\s+`+alias+`\b`).MatchString(text) || regexp.MustCompile(`\[alias(?:es)?:[^\]\n]*\b`+alias+`\b`).MatchString(text) {
					t.Fatalf("help shows %s", alias)
				}
			}
			retiredAbsent(text, "help")
			for _, shell := range []string{"bash", "zsh"} {
				completion := w.run("__completion-script", shell)
				if completion.ExitCode != 0 {
					t.Fatalf("%s completion %+v", shell, completion)
				}
				neighborsPresent(string(completion.Stdout), shell)
				retiredAbsent(withoutRunDryRun(t, string(completion.Stdout)), shell)
			}
		})
	})
}

// bashCommands is the top-level command list of a bash completion script.
func bashCommands(t *testing.T, output, ident string) []string {
	t.Helper()
	match := regexp.MustCompile(`(?m)^\s+` + regexp.QuoteMeta(ident) + `\)\n\s+opts="([^"\n]+)"`).FindStringSubmatch(output)
	if match == nil {
		t.Fatal("bash completion has no top-level options")
	}
	return strings.Fields(match[1])
}

// requireHostedUpdateRows skips rows that run "update": clitest refuses any
// update argv outside GitHub Actions (a hosted-only row), even a refused
// legacy spelling, so these rows run in hosted CI only.
func requireHostedUpdateRows(t *testing.T) {
	t.Helper()
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (update): clitest refuses update argv outside GitHub Actions")
	}
}
