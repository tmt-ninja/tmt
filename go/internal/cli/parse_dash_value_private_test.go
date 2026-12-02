//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// GO1-15 step 6 (PORTING (6)): a value option followed by a token that starts
// with '-'. Native clap parses that token as the next argument, so an unknown
// one is "unexpected argument", while a known flag leaves the option without
// its value ("a value is required for '--x <x>' but none was supplied", with
// the grammar's value_name). Options that allow hyphen values take the token.
// A user types these directly, so both runtimes must answer alike on several
// commands.
func TestOptionValueStartingWithDashMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	cases := map[string][]string{
		"inbox -1":      {"inbox", "--identity", "worker", "--limit", "-1"},
		"inbox -x":      {"inbox", "--identity", "worker", "--limit", "-x"},
		"inbox -h":      {"inbox", "--identity", "worker", "--limit", "-h"},
		"inbox --bogus": {"inbox", "--identity", "worker", "--limit", "--bogus"},
		"inbox --json":  {"inbox", "--identity", "worker", "--limit", "--json"},
		"inbox last":    {"inbox", "--identity", "worker", "--limit"},
		"inbox =-1":     {"inbox", "--identity", "worker", "--limit=-1"},
		"talk -5":       {"talk", "--timeout", "-5", "Worker", "hello"},
		"plain --bogus": {"inbox", "--identity", "worker", "--bogus"},
		"plain -x":      {"inbox", "--identity", "worker", "-x"},
		"bare --bogus":  {"inbox", "--bogus"},
		"talk last":     {"talk", "Worker", "hello", "--timeout"},
		"talk --detach": {"talk", "--timeout", "--detach", "Worker", "hello"},
		// Hyphen-accepting options (native grammar.rs option(): config,
		// delay, timeout, lines, team) take the token as their value.
		"talk delay -1": {"talk", "--delay", "-1", "Worker", "hello"},
		// Status --for is an ordinary value option in native (Go accepted a
		// hyphen value there before; same USAGE_ERROR and status, new text).
		"status for -5m":  {"identity", "status", "set", "--identity", "worker", "--for", "-5m", "working"},
		"status for -s":   {"identity", "status", "set", "--identity", "worker", "--for", "-s", "working"},
		"status for json": {"identity", "status", "set", "--identity", "worker", "--for", "-5m", "working", "--json"},
		// clap value_name overrides in the native grammar.
		"discover host":    {"discover", "--host"},
		"discover socket":  {"discover", "--socket", "-q"},
		"ls socket":        {"ls", "--socket"},
		"add expect":       {"add", "%1", "--expect"},
		"resume driver":    {"resume", "--driver", "--json"},
		"run model -x":     {"run", "--model", "-x", "Worker", "claude"},
		"run model --save": {"run", "--model", "--save", "Worker", "claude"},
		// Part 2: clap's usage line, tips and hint after unknown arguments.
		"typo limit":                           {"inbox", "--identity", "worker", "--limt", "5"},
		"typo bare":                            {"inbox", "--idnetity", "worker"},
		"talk operand":                         {"talk", "Worker", "--bogus", "hello"},
		"talk used flag":                       {"talk", "--detach", "Worker", "--bogus", "hello"},
		"status set":                           {"identity", "status", "set", "--mood", "ok", "--bogus", "working"},
		"run trailing":                         {"run", "--save", "--bogus", "Worker", "claude"},
		"resume bogus":                         {"resume", "--bogus"},
		"x show bogus":                         {"x", "show", "--bogus", "req_1"},
		"root bogus":                           {"--bogus"},
		"root short":                           {"-x"},
		"json used":                            {"inbox", "--json", "--bogus"},
		"json bogus":                           {"--json", "inbox", "--bogus"},
		"extra operand":                        {"inbox", "--identity", "worker", "extra"},
		"hidden used":                          {"talk", "--config", "c", "--bogus", "Worker", "hello"},
		"add used":                             {"add", "%1", "--identity", "w", "--bogus"},
		"setup bogus":                          {"setup", "--bogus"},
		"typo talk timeout":                    {"talk", "Worker", "hello", "--timout", "5"},
		"typo json":                            {"--json", "inbox", "--limt", "5"},
		"short cluster":                        {"talk", "-sx", "Worker", "hello"},
		"several used":                         {"talk", "--detach", "--urgent", "--timeout", "5", "Worker", "--bogus", "hello"},
		"equals value":                         {"inbox", "--bogus=1"},
		"json after":                           {"inbox", "--bogus", "--json"},
		"subcommand flag":                      {"--limt", "5", "inbox"},
		"group inspect":                        {"channel", "inspect", "--bogus"},
		"group used":                           {"channel", "recover", "--generation", "2", "--bogus", "t"},
		"group binding":                        {"channel", "recover", "--binding", "b", "--bogus"},
		"hidden command":                       {"__digest-hook", "claude", "--bogus"},
		"hidden team":                          {"team", "--bogus"},
		"hidden __consumption-sample":          {"__consumption-sample", "--bogus"},
		"hidden __native-compact-database":     {"__native-compact-database", "--bogus"},
		"hidden __native-install":              {"__native-install", "--bogus"},
		"hidden __native-refresh-integrations": {"__native-refresh-integrations", "--bogus"},
		"hidden __native-refresh-skills":       {"__native-refresh-skills", "--bogus"},
		"hidden __native-rename-database":      {"__native-rename-database", "--bogus"},
		"hidden __native-schema":               {"__native-schema", "--bogus"},
		"hidden __native-upgrade-extensions":   {"__native-upgrade-extensions", "--bogus"},
		"hidden __allowance":                   {"__allowance", "--bogus"},
		"hidden __flush":                       {"__flush", "--bogus"},
		"hidden __pty-serve":                   {"__pty-serve", "--bogus"},
		"hidden __reply-notice-worker":         {"__reply-notice-worker", "--bogus"},
		"hidden __request-observer":            {"__request-observer", "--bogus"},
		"hidden __completion-script":           {"__completion-script", "--bogus"},
		"hidden __complete":                    {"__complete", "--bogus"},
		"hidden __channel-server":              {"__channel-server", "--bogus"},
		"hidden __hook":                        {"__hook", "--bogus"},
		"hidden __digest-hook":                 {"__digest-hook", "--bogus"},
		"nested extra":                         {"x", "show", "req_1", "extra"},
		"optional operand":                     {"resume", "Worker", "--bogus"},
		"typo value option":                    {"talk", "Worker", "hello", "--timeout", "--detch"},
		// Clap's TooManyValues, MissingSubcommand and InvalidSubcommand.
		"flag value json":             {"inbox", "--json=1", "--json"},
		"sub missing json":            {"identity", "--json"},
		"sub typo json":               {"identity", "shw", "--json"},
		"sub bogus json":              {"room", "bogus", "--json"},
		"mcp bogus":                   {"mcp", "--bogus"},
		"mcp used":                    {"mcp", "--identity", "w", "--bogus"},
		"sub missing extension":       {"extension"},
		"sub bogus extension":         {"extension", "bogus"},
		"sub typo extension":          {"extension", "hookx"},
		"sub missing extension hooks": {"extension", "hooks"},
		"sub bogus extension hooks":   {"extension", "hooks", "bogus"},
		"sub typo extension hooks":    {"extension", "hooks", "enablx"},
		"sub missing driver":          {"driver"},
		"sub bogus driver":            {"driver", "bogus"},
		"sub typo driver":             {"driver", "instalx"},
		"sub missing host":            {"host"},
		"sub bogus host":              {"host", "bogus"},
		"sub typo host":               {"host", "templatex"},
		"sub bogus config":            {"config", "bogus"},
		"sub typo config":             {"config", "shox"},
		"sub missing identity":        {"identity"},
		"sub bogus identity":          {"identity", "bogus"},
		"sub typo identity":           {"identity", "creatx"},
		"sub missing identity status": {"identity", "status"},
		"sub bogus identity status":   {"identity", "status", "bogus"},
		"sub typo identity status":    {"identity", "status", "shox"},
		"sub missing identity meta":   {"identity", "meta"},
		"sub bogus identity meta":     {"identity", "meta", "bogus"},
		"sub typo identity meta":      {"identity", "meta", "applx"},
		"sub missing notes":           {"notes"},
		"sub bogus notes":             {"notes", "bogus"},
		"sub typo notes":              {"notes", "patx"},
		"sub missing role":            {"role"},
		"sub bogus role":              {"role", "bogus"},
		"sub typo role":               {"role", "shox"},
		"sub bogus preamble":          {"preamble", "bogus"},
		"sub typo preamble":           {"preamble", "shox"},
		"sub missing channel":         {"channel"},
		"sub bogus channel":           {"channel", "bogus"},
		"sub typo channel":            {"channel", "inspecx"},
		"sub missing room":            {"room"},
		"sub bogus room":              {"room", "bogus"},
		"sub typo room":               {"room", "creatx"},
		"sub bogus x":                 {"x", "bogus"},
		"sub typo x":                  {"x", "flox"},
		"sub bogus orch":              {"orch", "bogus"},
		"sub typo orch":               {"orch", "focux"},
		"sub missing orch job":        {"orch", "job"},
		"sub bogus orch job":          {"orch", "job", "bogus"},
		"sub typo orch job":           {"orch", "job", "adx"},
		"sub missing orch leads":      {"orch", "leads"},
		"sub bogus orch leads":        {"orch", "leads", "bogus"},
		"sub typo orch leads":         {"orch", "leads", "sex"},
		"sub missing orch plan":       {"orch", "plan"},
		"sub bogus orch plan":         {"orch", "plan", "bogus"},
		"sub typo orch plan":          {"orch", "plan", "adx"},
		"sub missing orch route":      {"orch", "route"},
		"sub bogus orch route":        {"orch", "route", "bogus"},
		"sub typo orch route":         {"orch", "route", "allox"},
		"sub bogus orch talks":        {"orch", "talks", "bogus"},
		"sub typo orch talks":         {"orch", "talks", "resumx"},
		"sub bogus tick":              {"tick", "bogus"},
		"sub typo tick":               {"tick", "rux"},
		"sub bogus tick timer":        {"tick", "timer", "bogus"},
		"sub typo tick timer":         {"tick", "timer", "instalx"},
		"sub bogus workspace":         {"workspace", "bogus"},
		"sub typo workspace":          {"workspace", "restorx"},
		"repeat value":                {"inbox", "--limit", "1", "--limit", "2"},
		"repeat flag":                 {"talk", "--detach", "--detach", "Worker", "hello"},
		"missing schema opts":         {"__native-schema"},
		"flag with value":             {"inbox", "--json=1"},
		"flag with value talk":        {"talk", "--detach=yes", "Worker", "hello"},
		"unknown sub":                 {"identity", "bogus"},
		"typo sub":                    {"identty"},
		"typo nested sub":             {"identity", "shw"},
		"missing sub":                 {"identity"},
		"missing x sub":               {"x", "bogus"},
		"focus no target":             {"focus"},
		"limit not number":            {"inbox", "--limit", "abc"},
		"repeat json":                 {"inbox", "--limit", "1", "--limit", "2", "--json"},
	}
	results := map[string]map[string]string{}
	for _, rt := range runtimes {
		world := t.TempDir()
		root := storagetest.Seed(t, filepath.Join(world, "state"))
		env := clitest.RequireEnvironment(t, []string{"HOME=" + world, "XDG_CONFIG_HOME=" + filepath.Join(world, "config"),
			rt.rootKey + "=" + root.Dir, flavor.EnvHome + "=" + root.Dir, "PATH=" + clitest.ToolPath})
		results[rt.name] = map[string]string{}
		for name, args := range cases {
			cmd := exec.CommandContext(ctx, rt.executable, args...)
			cmd.Env = env
			out, err := clitest.CombinedOutput(cmd)
			status := 0
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				status = exit.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			text := strings.ReplaceAll(strings.TrimSpace(string(out)), filepath.Base(rt.executable)+" ", "<tmt> ")
			results[rt.name][name] = "status=" + strconv.Itoa(status) + " " + strings.ReplaceAll(text, "\n", "\\n")
			t.Logf("%s %s: %s", rt.name, name, results[rt.name][name])
		}
	}
	for name, got := range results["go"] {
		if strings.HasPrefix(got, "status=0") {
			t.Fatalf("Go %s was accepted: %s", name, got)
		}
		if native, ok := results["native"]; ok && native[name] != got {
			t.Fatalf("%s\nGo:     %s\nnative: %s", name, got, native[name])
		}
	}
}
