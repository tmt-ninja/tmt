package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

func TestGrammarRecognizesAliasesAndDataBoundaries(t *testing.T) {
	tests := []struct {
		args, path, operands []string
		option, value        string
		json                 bool
	}{
		{args: []string{"--timeout", "30", "send", "peer", "hello", "--json"}, path: []string{"talk"}, operands: []string{"peer", "hello"}, option: "timeout", value: "30", json: true},
		{args: []string{"this", "-s", "worker"}, path: []string{"name"}, operands: []string{"worker"}, option: "save"},
		{args: []string{"attach", "-d", "--", "worker"}, path: []string{"attach"}, operands: []string{"worker"}, option: "detach-others"},
		{args: []string{"x", "--identity", "worker", "list"}, path: []string{"x", "ls"}, option: "identity", value: "worker"},
		{args: []string{"reply", "req", "--receipt", "token", "--message=--json"}, path: []string{"reply"}, operands: []string{"req"}, option: "message", value: "--json"},
		{args: []string{"talk", "peer", "--", "--help"}, path: []string{"talk"}, operands: []string{"peer", "--help"}},
		{args: []string{"run", "--json", "--host", "rex", "--session", "Team", "worker", "claude", "--session", "provider", "--session-id=x"}, path: []string{"run"}, operands: []string{"worker", "claude", "--session", "provider", "--session-id=x"}, option: "session", value: "Team", json: true},
		{args: []string{"run", "-s", "worker", "fake-provider", "--json", "--help", "--"}, path: []string{"run"}, operands: []string{"worker", "fake-provider", "--json", "--help", "--"}, option: "save"},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			got, failure := parse(tt.args)
			if failure != nil {
				t.Fatal(failure)
			}
			if !slices.Equal(got.path, tt.path) || !slices.Equal(got.operands, tt.operands) || got.json != tt.json || got.help {
				t.Fatalf("got %+v", got)
			}
			if tt.option != "" && (!got.has(tt.option) || got.options[tt.option] != tt.value) {
				t.Fatalf("option %s: got %q, want %q", tt.option, got.options[tt.option], tt.value)
			}
		})
	}
}

func TestGrammarRejectsInvalidOptionsBeforeExecution(t *testing.T) {
	tests := []struct {
		args, want []string
		code       string
		json       bool
	}{
		{args: []string{"--identity", "worker", "talk", "peer", "hello"}, want: []string{"--identity"}, code: "USAGE_ERROR"},
		{args: []string{"--lines", "50", "talk", "peer", "hello"}, want: []string{"lines", "talk"}, code: "USAGE_ERROR"},
		{args: []string{"talk", "peer", "hello", "--wait"}, want: []string{"retired"}, code: "USAGE_ERROR"},
		{args: []string{"--json", "--team", "legacy", "list"}, want: []string{"Team workflows"}, code: "UNSUPPORTED_TEAM", json: true},
		{args: []string{"--json", "talk", "peer"}, want: []string{"message"}, code: "USAGE_ERROR", json: true},
		{args: []string{"talk", "peer", "hi", "--unknown", "--json"}, want: []string{"--unknown"}, code: "USAGE_ERROR", json: true},
		{args: []string{"talk", "--config", "--json", "peer", "hi"}, want: []string{"config"}, code: "USAGE_ERROR"},
		{args: []string{"talk", "peer", "hi", "--detach", "--timeout", "1s"}, want: []string{"--detach", "--timeout"}, code: "USAGE_ERROR"},
		{args: []string{"x", "--limit", "2", "listen"}, want: []string{"limit", "listen"}, code: "USAGE_ERROR"},
		{args: []string{"reply", "req", "--receipt", "token", "--message=", "--stdin"}, want: []string{"exactly one"}, code: "USAGE_ERROR"},
		{args: []string{"run", "--session", "Team", "worker", "claude"}, want: []string{"--host tmux", "--host rex"}, code: "USAGE_ERROR"},
		{args: []string{"run", "--host", "pty", "--session", "Team", "worker", "claude"}, want: []string{"without --session"}, code: "USAGE_ERROR"},
		{args: []string{"run", "--host", "herdr", "--session", "Team", "worker", "claude"}, want: []string{"Herdr pane"}, code: "USAGE_ERROR"},
		{args: []string{"run", "--host", "tmux", "--session", "a.b", "worker", "claude"}, want: []string{"another name"}, code: "USAGE_ERROR"},
		{args: []string{"run", "--host", "tmux", "--session", "a:b", "worker", "claude"}, want: []string{"another name"}, code: "USAGE_ERROR"},
		{args: []string{"run", "--json", "worker"}, want: []string{"--json"}, code: "JSON_UNSUPPORTED", json: true},
		{args: []string{"role", "show", "--timeout", "1s"}, want: []string{"Usage: " + flavor.Binary + " role show [OPTIONS]", "Try `" + flavor.Binary + " help role show`"}, code: "USAGE_ERROR"},
		{args: []string{"role", "show", "--timeout", "1s", "--json"}, want: []string{"Usage: " + flavor.Binary + " role show [OPTIONS]", "Try `" + flavor.Binary + " help role show`"}, code: "USAGE_ERROR", json: true},
		{args: []string{"name", "--help", "--json"}, want: []string{"--json"}, code: "JSON_UNSUPPORTED", json: true},
		{args: []string{"attach", "--detach-others", "worker"}, want: []string{"--detach-others"}, code: "USAGE_ERROR"},
		{args: []string{"--version", "--json"}, want: []string{"--json"}, code: "JSON_UNSUPPORTED", json: true},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			got, failure := parse(tt.args)
			if failure == nil || failure.Code != tt.code || got.json != tt.json {
				t.Fatalf("got %+v and %+v, want %s (json=%t)", got, failure, tt.code, tt.json)
			}
			for _, fragment := range tt.want {
				if !strings.Contains(failure.Message, fragment) {
					t.Errorf("message %q does not contain %q", failure.Message, fragment)
				}
			}
		})
	}
}

func TestHelpAndVersionUseNoDataRoot(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv(flavor.EnvHome, t.TempDir())
	for _, args := range [][]string{{"send", "-h"}, {"help", "send"}} {
		var stdout, stderr bytes.Buffer
		status := Main(args, &stdout, &stderr)
		if status != 0 || stderr.Len() != 0 {
			t.Fatalf("exit %d, stderr %q", status, &stderr)
		}
		page := stdout.String()
		for _, text := range []string{"Usage: " + flavor.Binary + " talk", "--detach", "--identity"} {
			if !strings.Contains(page, text) {
				t.Errorf("help missing %q", text)
			}
		}
		for _, text := range []string{"--wait", "--lines", "--version", "--config"} {
			if strings.Contains(page, text) {
				t.Errorf("help exposed %q", text)
			}
		}
	}
	var stdout, stderr bytes.Buffer
	if status := Main([]string{"-V"}, &stdout, &stderr); status != 0 || stdout.String() != Version+"\n" || stderr.Len() != 0 {
		t.Fatalf("exit %d, stdout %q, stderr %q", status, &stdout, &stderr)
	}
}

func TestBareRootHelpSharesExtensionInventory(t *testing.T) {
	world := t.TempDir()
	env := installProviderFixture(t, world)
	env["TMT_GO_HOME"] = filepath.Join(world, "unused-go")
	for key, value := range env {
		t.Setenv(key, value)
	}
	fakeOps := filepath.Join(env["PATH"], "tmt-ops")
	if err := os.WriteFile(fakeOps, []byte("#!/bin/sh\n: > \"$HOME/extension-executed\"\nexit 99\n"), 0700); err != nil {
		t.Fatal(err)
	}
	before := snapshotInstallFixture(t, world)
	check := func(t *testing.T, binary string, run func(...string) string) string {
		t.Helper()
		var inventory extensionListReport
		if err := json.Unmarshal([]byte(run("extension", "ls", "--json")), &inventory); err != nil {
			t.Fatal(err)
		}
		lines := []string{"Start here:"}
		exploresOps := false
		for _, action := range inventory.Guidance.Actions {
			lines = append(lines, "  "+extensionCommand(action.Args)+"  — "+action.Description)
			exploresOps = exploresOps || slices.Equal(action.Args, []string{binary, "ops", "--help"})
		}
		bare := run()
		block, _, found := strings.Cut(bare, "\n\n")
		if !found || block != strings.Join(lines, "\n") || !exploresOps ||
			!strings.Contains(bare, "Usage:") || strings.Contains(block, "tmt ops ui") {
			t.Fatalf("bare guidance differs from the local inventory: %q / %v", bare, lines)
		}
		for _, args := range [][]string{{"--help"}, {"help"}, {"help", "setup"}} {
			if stdout := run(args...); strings.Contains(stdout, "Start here:") {
				t.Fatalf("explicit help %v included bare guidance: %q", args, stdout)
			}
		}
		if after := snapshotInstallFixture(t, world); !reflect.DeepEqual(before, after) {
			t.Fatal("inventory or help changed the private namespace")
		}
		return block
	}
	check(t, flavor.Binary, func(args ...string) string {
		var stdout, stderr bytes.Buffer
		if status := (application{}).run(t.Context(), args, &stdout, &stderr); status != 0 || stderr.Len() != 0 {
			t.Fatalf("Go %v exit=%d stderr=%q", args, status, &stderr)
		}
		return stdout.String()
	})
}

func TestHiddenNamesAreReservedButAbsentFromHelp(t *testing.T) {
	for _, name := range []string{"__complete", "__rule-hook", "__digest-hook", "__focus-hook", "__native-install", "team"} {
		child := grammar.child(name)
		if child == nil || !child.hidden {
			t.Fatalf("hidden name %q was not reserved", name)
		}
		if _, failure := parse([]string{"help", name}); failure == nil || failure.Code != "USAGE_ERROR" {
			t.Fatalf("hidden name %q was available as a help topic", name)
		}
	}
}

func TestParseFailureOutputStreams(t *testing.T) {
	for _, args := range [][]string{
		{"role", "set", "body", "--file=--json"},
		{"list", "--", "--json", "extra"},
		{"learn", "--config", "--json"},
	} {
		parsed, failure := parse(args)
		if failure == nil || failure.Status != 1 || failure.Code != "USAGE_ERROR" || parsed.json {
			t.Errorf("%q: parsed JSON=%t, failure %+v", args, parsed.json, failure)
		}
	}
	for _, args := range [][]string{
		{"list", "--identity", "caller", "--json"},
		{"--identity", "caller", "talk", "peer", "hello", "--json"},
		{"talk", "peer", "--identity", "--json", "hello"},
		{"talk", "peer", "--identity", "--json", "hello", "--nope"},
		{"no-command", "talk", "peer", "--identity", "--json", "--nope"},
	} {
		parsed, failure := parse(args)
		if failure == nil || failure.Status != 1 || failure.Code != "USAGE_ERROR" || !parsed.json {
			t.Errorf("%q: parsed JSON=%t, failure %+v", args, parsed.json, failure)
		}
	}
	var stdout, stderr bytes.Buffer
	if status := Main([]string{"name", "--json"}, &stdout, &stderr); status != 1 || stderr.Len() != 0 {
		t.Fatalf("exit %d, stderr %q", status, &stderr)
	}
	var failure struct {
		Error struct{ Code string }
	}
	if err := json.Unmarshal(stdout.Bytes(), &failure); err != nil || failure.Error.Code != "USAGE_ERROR" {
		t.Fatalf("stdout %q, JSON error %v", &stdout, err)
	}
	stdout.Reset()
	if status := Main([]string{"name"}, &stdout, &stderr); status != 1 || stdout.Len() != 0 || !strings.HasPrefix(stderr.String(), "error: ") {
		t.Fatalf("exit %d, stdout %q, stderr %q", status, &stdout, &stderr)
	}
}

func TestRunSeparatesLaunchOptionsFromProviderArguments(t *testing.T) {
	args := []string{"run", "--save", "codex", "--json", "--help", "--", string([]byte{0xff})}
	inv, failure := parse(args)
	if failure != nil || !inv.has("save") || inv.json || inv.help || !slices.Equal(inv.operands, args[2:]) {
		t.Fatalf("provider launch = %+v, %v", inv, failure)
	}
	for _, option := range []string{"-s", "--save", "--resume", "--help", "-", "--"} {
		_, failure := parse([]string{"run", "Worker", option})
		if failure == nil || failure.Code != "USAGE_ERROR" || !strings.Contains(failure.Message, "TMT options go before the name") {
			t.Fatalf("misplaced %q: failure = %+v", option, failure)
		}
	}
	_, failure = parse([]string{"run", "--resume", "Worker", "codex"})
	if failure == nil || failure.Code != "USAGE_ERROR" || !strings.Contains(failure.Message, "do not combine") {
		t.Fatalf("resume with explicit command: failure = %+v", failure)
	}
	_, failure = parse([]string{"run", string([]byte{0xff}), "codex"})
	if failure == nil || failure.Code != "USAGE_ERROR" || failure.Message != "Identity name must be valid UTF-8." {
		t.Fatalf("invalid name: failure = %+v", failure)
	}
}

func TestProviderHookIsHiddenAndDispatchesSilently(t *testing.T) {
	t.Setenv(flavor.EnvHome, t.TempDir())
	t.Setenv(hookLaunchEnv, "")
	inv, failure := parse([]string{"__hook", "claude", "--activity-only"})
	if failure != nil || !slices.Equal(inv.path, []string{"__hook"}) || !inv.has("activity-only") {
		t.Fatalf("hidden hook = %+v, %v", inv, failure)
	}
	if _, failure := parse([]string{"help", "__hook"}); failure == nil || failure.Code != "USAGE_ERROR" {
		t.Fatalf("hidden hook help = %+v", failure)
	}
	if _, failure := parse([]string{"__hook", "gemini"}); failure == nil || failure.Code != "USAGE_ERROR" {
		t.Fatalf("unsupported hook provider = %+v", failure)
	}
	// Native execute: an empty payload decodes as no event, which is Err for
	// every provider (provider_hook_command.rs observe 1484-1491): the
	// provider-facing hook still exits 0 and prints only the lifecycle line.
	for _, fixture := range []struct{ provider, diagnostic string }{
		{"claude", flavor.Binary + ": lifecycle context unavailable; continuing without context.\n"},
		{"codex", flavor.Binary + ": lifecycle context unavailable; continuing without context.\n"},
	} {
		stdin, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		defer stdin.Close()
		app := systemApplication()
		app.stdin = stdin
		app.hookStarted = time.Now() // the callback budget counts from this callback, not the test binary
		var stdout, stderr bytes.Buffer
		status := app.run(t.Context(), []string{"__hook", fixture.provider}, &stdout, &stderr)
		if status != 0 || stdout.Len() != 0 || stderr.String() != fixture.diagnostic {
			t.Fatalf("%s hook exit = %d, stdout = %q, stderr = %q", fixture.provider, status, &stdout, &stderr)
		}
	}
}

// Port the baked hook invocations and worker constraints from parser/tests/setup.rs.
func TestDigestHookGrammarMatchesNative(t *testing.T) {
	for _, command := range []string{"__digest-hook", "__focus-hook"} {
		for _, fixture := range []struct {
			provider string
			tail     []string
		}{
			{"claude", []string{"--launch", `{"identity_id":"pinned-scope"}`}},
			{"codex", []string{"--discover-launch"}},
			{"agy", []string{"--discover-launch"}},
			{"claude", []string{"--launch", "__focus-hook"}},
		} {
			for _, budget := range []string{"", "0", "999", "2000"} {
				args := append([]string{command, fixture.provider}, fixture.tail...)
				if budget != "" {
					args = append(args, "--worker", "--work-budget-ms", budget)
				}
				inv, failure := parse(args)
				if failure != nil || !slices.Equal(inv.path, []string{"__digest-hook"}) ||
					!slices.Equal(inv.operands, []string{fixture.provider}) {
					t.Fatalf("parse %q = %+v, %v", args, inv, failure)
				}
				if inv.legacyDigest != (command == "__focus-hook") || inv.has("worker") != (budget != "") || inv.has("work-budget-ms") != (budget != "") ||
					inv.options["work-budget-ms"] != budget {
					t.Fatalf("parse %q lost worker option presence: %+v", args, inv)
				}
				if len(fixture.tail) == 2 {
					if inv.options["launch"] != fixture.tail[1] || inv.has("discover-launch") {
						t.Fatalf("parse %q lost the exact launch value: %+v", args, inv)
					}
				} else if inv.has("launch") || !inv.has("discover-launch") {
					t.Fatalf("parse %q did not preserve discovery mode: %+v", args, inv)
				}
			}
		}
	}
	if inv, failure := parse([]string{"__digest-hook", "claude", "--launch", "{}", "--worker"}); failure != nil ||
		!inv.has("worker") || inv.has("work-budget-ms") {
		t.Fatalf("worker without explicit budget = %+v, %v", inv, failure)
	}
}

func TestDigestHookGrammarRejectsInvalidSourcesAndBudgets(t *testing.T) {
	reject := func(args ...string) {
		t.Helper()
		if _, failure := parse(args); failure == nil || failure.Code != "USAGE_ERROR" {
			t.Fatalf("parse %q = %v, want usage error", args, failure)
		}
	}
	reject("__digest-hook")
	reject("__digest-hook", "claude")
	reject("__digest-hook", "claude", "--launch", "{}", "--discover-launch")
	reject("__digest-hook", "claude", "--launch", "{}", "--launch", "{}")
	reject("__digest-hook", "claude", "--launch", "{}", "--activity-only")
	reject("__digest-hook", "claude", "--discover-launch", "--activity-only")
	reject("__digest-hook", "gemini", "--discover-launch")
	for _, command := range []string{"__digest-hook", "__focus-hook"} {
		reject(command, "pi", "--discover-launch")
		reject(command, "pi", "--discover-launch", "--worker", "--work-budget-ms", "999")
	}
	reject("__digest-hook", "codex", "--discover-launch", "--work-budget-ms", "1")
	for _, budget := range []string{"", "-1", "+1", "1.5", "1s", "2001", "18446744073709551616"} {
		reject("__digest-hook", "codex", "--discover-launch", "--worker", "--work-budget-ms="+budget)
	}
}

// Port the passthrough constraints from parser/tests/messaging.rs; Remote's
// --remote and --expect-name left talk with the Remote relay (#7263).
func TestTalkAdmissionMatchesNativePassthroughOptions(t *testing.T) {
	const id = "7f0c2f2e-2b1a-4c1e-9d2a-0a1b2c3d4e5f"
	for _, args := range [][]string{
		{"talk", "peer", "hello", "--passthrough", "--detach", "--urgent", "--identity", "ben"},
	} {
		if _, failure := parse(args); failure != nil {
			t.Fatalf("%q: %v", args, failure)
		}
	}
	reject := func(want string, args ...string) {
		t.Helper()
		if _, failure := parse(args); failure == nil || failure.Code != "USAGE_ERROR" || !strings.Contains(failure.Message, want) {
			t.Fatalf("%q: %v, want usage diagnostic containing %q", args, failure, want)
		}
	}
	for _, removed := range [][]string{{"--remote", "bob"}, {"--expect-name", "reviewer"}} {
		reject("unexpected argument", append([]string{"talk", id, "hello"}, removed...)...)
	}
	for _, option := range [][]string{{"--timeout", "5"}, {"--room", "design"}, {"--no-preamble"}} {
		reject("--passthrough sends the message as typed", append([]string{"talk", "peer", "hello", "--passthrough"}, option...)...)
	}
}

func TestExchangeListenValidatesNativeTimingOptions(t *testing.T) {
	arguments := []string{"x", "listen", "--timeout", "1.5m", "--debounce", "250MS"}
	if inv, failure := parse(arguments); failure != nil ||
		inv.options["timeout"] != "1.5m" || inv.options["debounce"] != "250MS" {
		t.Fatalf("parse %q = %+v, %v", arguments, inv, failure)
	}
	for _, option := range []string{"--timeout", "--debounce"} {
		for _, value := range []string{"0", "86400.1s", "NaN", "1h"} {
			args := []string{"x", "listen", option, value}
			_, failure := parse(args)
			if failure == nil || failure.Code != "USAGE_ERROR" {
				t.Fatalf("parse %q = %v, want usage error", args, failure)
			}
		}
	}
}

func TestDriverCallMarkerAllowsOnlyHelpAndVersion(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", filepath.Join(world, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "xdg"))
	t.Setenv("TMT_HOME", filepath.Join(world, "native"))
	root := filepath.Join(world, "state")
	t.Setenv(flavor.EnvHome, root)
	t.Setenv(driverprotocol.CallEnv, "")
	app := application{}
	want := map[string]any{"error": map[string]any{
		"code":    "DRIVER_CALL_REFUSED",
		"message": flavor.Binary + " runs no command for a host driver; a driver gets what it needs in its request.",
	}}
	for _, args := range [][]string{
		{"ls", "--json"},
		{"room", "create", "Nested", "--json"},
		{"identity", "create", "Nested", "--json"},
		{"api", "--session", "--json"},
	} {
		assertResponse(t, app, args, 1, want)
	}
	for _, args := range [][]string{{"--version"}, {"help", "ls"}, {"api", "--help"}, {"help", "api"}} {
		var out, diagnostic bytes.Buffer
		if status := app.run(t.Context(), args, &out, &diagnostic); status != 0 || diagnostic.Len() != 0 || out.Len() == 0 {
			t.Fatalf("%q -> exit %d, stdout %q, stderr %q", args, status, &out, &diagnostic)
		}
	}
	var out, diagnostic bytes.Buffer
	if status := app.run(t.Context(), []string{"talk", "peer", "--", "--json"}, &out, &diagnostic); status != 1 ||
		out.Len() != 0 || !strings.Contains(diagnostic.String(), "runs no command for a host driver") {
		t.Fatalf("literal --json -> exit %d, stdout %q, stderr %q", status, &out, &diagnostic)
	}
	out.Reset()
	diagnostic.Reset()
	if status := app.run(t.Context(), []string{"help", "external-fixture", "--json"}, &out, &diagnostic); status != 1 ||
		out.Len() != 0 || !strings.Contains(diagnostic.String(), "runs no command for a host driver") {
		t.Fatalf("external help through driver marker -> exit %d, stdout %q, stderr %q", status, &out, &diagnostic)
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatalf("driver invocation created state: %v", err)
	}
}

// Other tools read standard input for "-"; these commands sent it as the text
// and lost what was piped.
func TestLoneDashIsNoMessage(t *testing.T) {
	for _, tt := range []struct {
		args []string
		next string
	}{
		{[]string{"talk", "peer", "-"}, flavor.Binary + ` talk NAME "TEXT"`},
		{[]string{"send", "--detach", "peer", "--", "-"}, flavor.Binary + ` talk NAME "TEXT"`},
		{[]string{"talk", "--passthrough", "peer", "-"}, flavor.Binary + ` talk NAME "TEXT"`},
		{[]string{"room", "send", "ops", "-"}, flavor.Binary + ` room send ROOM "TEXT"`},
		{[]string{"room", "broadcast", "ops", "-"}, flavor.Binary + ` room broadcast ROOM "TEXT"`},
		{[]string{"terminal", "send", "tmt/terminal/x", "-"}, flavor.Binary + ` terminal send TERMINAL "TEXT"`},
		{[]string{"reply", "req", "--receipt", "token", "--message", "-"}, "use --stdin"},
		{[]string{"answer", "peer", "-"}, "use --stdin"},
		{[]string{"answer", "--request", "req", "-"}, "use --stdin"},
	} {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			_, failure := parse(tt.args)
			if failure == nil || failure.Code != "USAGE_ERROR" || !strings.HasPrefix(failure.Message, "Nothing was sent: ") || !strings.Contains(failure.Message, tt.next) {
				t.Fatalf("got %+v, want a refusal that names %s", failure, tt.next)
			}
		})
	}
	for _, args := range [][]string{
		{"talk", "peer", "--", "- item"}, {"talk", "peer", "--", "--"}, {"talk", "-", "hello"},
		{"reply", "req", "--receipt", "token", "--stdin"}, {"answer", "peer", "--stdin"},
	} {
		if _, failure := parse(args); failure != nil {
			t.Errorf("%q refused: %+v", args, failure)
		}
	}
}
