//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"maps"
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
		// Clap's ArgumentConflict, MissingRequiredArgument and InvalidValue: one
		// row per transcribed native constraint.
		"bad shell":                         {"completion", "bogusshell"},
		"conflict json":                     {"resume", "--new", "--move", "Worker", "--json"},
		"conflict new move":                 {"resume", "--new", "--move", "Worker"},
		"conflict saved temp":               {"ls", "--saved", "--temp"},
		"missing json":                      {"talk", "Worker", "--json"},
		"missing message":                   {"talk", "Worker"},
		"missing pane":                      {"add"},
		"missing request":                   {"x", "show"},
		"requires detected":                 {"ls", "--host", "tmux"},
		"requires expect":                   {"add", "%1", "--identity", "w"},
		"k hook bad provider":               {"__hook", "bogus"},
		"k digest missing source":           {"__digest-hook", "claude"},
		"k digest both sources":             {"__digest-hook", "claude", "--launch", "x", "--discover-launch"},
		"k digest budget needs worker":      {"__digest-hook", "claude", "--launch", "x", "--work-budget-ms", "5"},
		"k digest bad provider":             {"__digest-hook", "bogus", "--launch", "x"},
		"k allowance bad provider":          {"__allowance", "bogus"},
		"k flush missing":                   {"__flush"},
		"k upgrade-ext plan yes":            {"__native-upgrade-extensions", "--plan", "--yes"},
		"k upgrade-ext missing":             {"__native-upgrade-extensions"},
		"k learn topic needs skill":         {"learn", "topic"},
		"k learn topics needs skill":        {"learn", "--topics"},
		"k learn topics topic":              {"learn", "--skill", "tmt", "--topics", "x"},
		"k learn bad skill":                 {"learn", "--skill", "bogus"},
		"k completion script bad shell":     {"__completion-script", "bogus"},
		"k run model resume":                {"run", "--model", "m", "--resume", "claude"},
		"k run effort resume":               {"run", "--effort", "e", "--resume", "claude"},
		"k run channel no-channel":          {"run", "--channel", "--no-channel", "claude"},
		"k run missing argv":                {"run"},
		"k run bad host":                    {"run", "--host", "bogus", "claude"},
		"k channel target binding":          {"channel", "inspect", "w", "--binding", "b"},
		"k channel missing enrollment":      {"channel", "inspect"},
		"k channel recover generation":      {"channel", "recover", "w"},
		"k pty member-pid":                  {"__pty-serve", "--member-pid", "1", "d", "i", "1", "1", "prog"},
		"k pty member-start":                {"__pty-serve", "--member-start", "1", "d", "i", "1", "1", "prog"},
		"k pty created-ms":                  {"__pty-serve", "--created-ms", "1", "d", "i", "1", "1", "prog"},
		"k pty terminal-directory":          {"__pty-serve", "--terminal-directory", "/x", "d", "i", "1", "1", "prog"},
		"k pty missing":                     {"__pty-serve"},
		"k pty size cols bad":               {"__pty-serve", "d", "i", "abc", "80", "/bin/false"},
		"k pty size rows bad":               {"__pty-serve", "d", "i", "80", "3x", "/bin/false"},
		"k pty size empty":                  {"__pty-serve", "d", "i", "", "80", "/bin/false"},
		"k pty size u16 overflow json":      {"__pty-serve", "--json", "d", "i", "80", "65536", "/bin/false"},
		"k pty size i64 overflow":           {"__pty-serve", "d", "i", "9223372036854775808", "80", "/bin/false"},
		"k pty size first invalid":          {"__pty-serve", "d", "i", "abc", "65536", "/bin/false"},
		"k pty size worker zero":            {"__pty-serve", "d", "i", "0", "24", "/bin/false"},
		"k pty size worker u16 max":         {"__pty-serve", "d", "i", "80", "65535", "/bin/false"},
		"k pty number bad pid":              {"__pty-serve", "--terminal-owner", "o", "--member-pid", "bad", "d", "i", "80", "24", "/bin/false"},
		"k pty number empty":                {"__pty-serve", "--terminal-owner", "o", "--created-ms=", "d", "i", "80", "24", "/bin/false"},
		"k pty number negative json":        {"__pty-serve", "--json", "--terminal-owner", "o", "--member-pid=-1", "d", "i", "80", "24", "/bin/false"},
		"k pty number overflow":             {"__pty-serve", "--terminal-owner", "o", "--created-ms", "18446744073709551616", "d", "i", "80", "24", "/bin/false"},
		"k pty number first invalid":        {"__pty-serve", "--terminal-owner", "o", "--created-ms", "bad", "--member-pid", "wrong", "d", "i", "80", "24", "/bin/false"},
		"k pty number before requires":      {"__pty-serve", "--member-pid", "bad", "d", "i", "80", "24", "/bin/false"},
		"k resume driver needs name":        {"resume", "--driver", "claude"},
		"k resume move needs name":          {"resume", "--move"},
		"k resume bad host":                 {"resume", "--host", "bogus", "w"},
		"k resume driver forget":            {"resume", "--driver", "claude", "--forget", "w"},
		"k resume driver forget-launch":     {"resume", "--driver", "claude", "--forget-launch", "w"},
		"k resume driver show":              {"resume", "--driver", "claude", "--show", "w"},
		"k resume move forget":              {"resume", "--move", "--forget", "w"},
		"k resume move forget-launch":       {"resume", "--move", "--forget-launch", "w"},
		"k resume move show":                {"resume", "--move", "--show", "w"},
		"k resume new driver":               {"resume", "--new", "--driver", "claude", "w"},
		"k resume new move":                 {"resume", "--new", "--move", "w"},
		"k resume new retry":                {"resume", "--new", "--retry", "w"},
		"k resume new forget":               {"resume", "--new", "--forget", "w"},
		"k resume new forget-launch":        {"resume", "--new", "--forget-launch", "w"},
		"k resume new show":                 {"resume", "--new", "--show", "w"},
		"k resume retry forget":             {"resume", "--retry", "--forget", "w"},
		"k resume show forget":              {"resume", "--show", "--forget", "w"},
		"k resume show forget-launch":       {"resume", "--show", "--forget-launch", "w"},
		"k resume show retry":               {"resume", "--show", "--retry", "w"},
		"k resume show channel":             {"resume", "--show", "--channel", "w"},
		"k resume show no-channel":          {"resume", "--show", "--no-channel", "w"},
		"k resume show model":               {"resume", "--show", "--model", "m", "w"},
		"k resume show effort":              {"resume", "--show", "--effort", "e", "w"},
		"k resume forget-launch forget":     {"resume", "--forget-launch", "--forget", "w"},
		"k resume forget-launch retry":      {"resume", "--forget-launch", "--retry", "w"},
		"k resume forget-launch channel":    {"resume", "--forget-launch", "--channel", "w"},
		"k resume forget-launch no-channel": {"resume", "--forget-launch", "--no-channel", "w"},
		"k resume forget-launch model":      {"resume", "--forget-launch", "--model", "m", "w"},
		"k resume forget-launch effort":     {"resume", "--forget-launch", "--effort", "e", "w"},
		"k resume model forget":             {"resume", "--model", "m", "--forget", "w"},
		"k resume effort forget":            {"resume", "--effort", "e", "--forget", "w"},
		"k resume host show":                {"resume", "--host", "tmux", "--show", "w"},
		"k resume host forget":              {"resume", "--host", "tmux", "--forget", "w"},
		"k resume host forget-launch":       {"resume", "--host", "tmux", "--forget-launch", "w"},
		"k resume channel no-channel":       {"resume", "--channel", "--no-channel", "w"},
		"k resume channel forget":           {"resume", "--channel", "--forget", "w"},
		"k resume no-channel forget":        {"resume", "--no-channel", "--forget", "w"},
		"k ls target room":                  {"ls", "w", "--room", "r"},
		"k ls target saved":                 {"ls", "w", "--saved"},
		"k ls target temp":                  {"ls", "w", "--temp"},
		"k ls target here":                  {"ls", "w", "--here"},
		"k ls target all":                   {"ls", "w", "--all"},
		"k ls target detected":              {"ls", "w", "--detected"},
		"k ls detected room":                {"ls", "--detected", "--room", "r"},
		"k ls detected here":                {"ls", "--detected", "--here"},
		"k ls socket needs detected":        {"ls", "--socket", "s"},
		"k add missing name":                {"add", "%1"},
		"k add name identity":               {"add", "%1", "w", "--identity", "x", "--expect", "d"},
		"k add socket needs expect":         {"add", "%1", "w", "--socket", "s"},
		"k add missing":                     {"add"},
		"k focus missing":                   {"focus"},
		"k focus target client":             {"focus", "w", "--client"},
		"k focus into client":               {"focus", "--into", "left", "--client"},
		"k focus bad into":                  {"focus", "w", "--into", "bogus"},
		"k x ack revision":                  {"x", "ack", "req"},
		"k x withdraw reason":               {"x", "withdraw", "req"},
		"k reply receipt":                   {"reply", "req"},
		"k orch job import missing":         {"orch", "job", "import"},
		"k orch job add file":               {"orch", "job", "add"},
		"k orch job edit file":              {"orch", "job", "edit", "j1"},
		"k orch preview file":               {"orch", "preview"},
		"k orch bad range":                  {"orch", "--range", "bogus"},
		"k orch preview bad range":          {"orch", "preview", "--range", "bogus", "--file", "f"},
		"k ext to archive":                  {"extension", "install", "ops", "--to", "1", "--archive", "a"},
		"k ext to manifest":                 {"extension", "install", "ops", "--to", "1", "--manifest", "m"},
		"k ext to repair":                   {"extension", "install", "ops", "--to", "1", "--repair"},
		"k ext repair channel":              {"extension", "install", "ops", "--repair", "--channel", "stable"},
		"k ext archive needs manifest":      {"extension", "install", "ops", "--archive", "a"},
		"k ext manifest needs archive":      {"extension", "install", "ops", "--manifest", "m"},
		"k ext upgrade unpin to":            {"extension", "upgrade", "ops", "--to", "1", "--unpin"},
		"k mcp identity":                    {"mcp"},
		"k orch plan add file":              {"orch", "plan", "add"},
		"k orch plan set file":              {"orch", "plan", "set", "p1"},
		"k ws show host socket":             {"workspace", "show", "--host", "pty", "--socket", "s"},
		"k ws restore host socket":          {"workspace", "restore", "--host", "pty", "--socket", "s"},
		"k ws save host socket":             {"workspace", "save", "n", "--host", "pty", "--socket", "s"},
		"k ws ls host socket":               {"workspace", "ls", "--host", "pty", "--socket", "s"},
		"k ws rm host socket":               {"workspace", "rm", "n", "--host", "pty", "--socket", "s"},
		"k upgrade unpin to":                {"upgrade", "--to", "1", "--unpin"},
		"k setup status usage":              {"setup", "--status", "--usage"},
		"k setup status no-usage":           {"setup", "--status", "--no-usage"},
		"k setup status remove":             {"setup", "claude", "--status", "--remove"},
		"k setup status yes":                {"setup", "--status", "--yes"},
		"k setup usage no-usage":            {"setup", "claude", "--usage", "--no-usage"},
		"k setup usage remove":              {"setup", "claude", "--usage", "--remove"},
		"k setup no-usage remove":           {"setup", "claude", "--no-usage", "--remove"},
		"k setup remove needs provider":     {"setup", "--remove"},
		"k setup bad provider":              {"setup", "bogus"},
		"k hook caller needs worker":        {"__hook", "claude", "--caller-session"},
		"k hook caller activity":            {"__hook", "claude", "--caller-session", "--worker", "--activity-only"},
		"k hook budget needs worker":        {"__hook", "claude", "--work-budget-ms", "5"},
		"k digest activity launch":          {"__digest-hook", "claude", "--activity-only", "--launch", "x"},
		"k digest discover activity":        {"__digest-hook", "claude", "--discover-launch", "--activity-only"},
		"k native-install handoff archive":  {"__native-install", "--handoff-version", "1", "--archive", "a"},
		"k native-install probe":            {"__native-install", "--probe"},
		"k native-install missing":          {"__native-install"},
		"k native-install bad handoff":      {"__native-install", "--handoff-version", "9"},
		"k native-install bad product":      {"__native-install", "--product", "bogus"},
		"k native-install pin unpin":        {"__native-install", "--archive", "a", "--manifest", "m", "--prefix", "p", "--channel", "stable", "--pin", "--unpin"},
		"k install bad agent":               {"install", "bogus"},
		"k orch empty range":                {"orch", "--range="},
		"k mcp empty identity":              {"mcp", "--identity="},
		"k mcp bad name":                    {"mcp", "--identity=a b"},
		"k mcp pane":                        {"mcp", "--identity=%1"},
		"k mcp long":                        {"mcp", "--identity=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
		"k mcp unknown":                     {"mcp", "--identity=nobody"},
		"k json conflict":                   {"ls", "w", "--room", "r", "--json"},
		"k json missing":                    {"x", "ack", "req", "--json"},
		"k json requires":                   {"learn", "--topics", "--json"},
		"k json value":                      {"focus", "w", "--into", "bogus", "--json"},
		"k json group":                      {"channel", "inspect", "--json"},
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
		// Native execute(worker=true) fails a spent budget with exit 1 and the
		// lifecycle line; the budget parser caps at MAXIMUM_HOOK_WORK_BUDGET_MS.
		"hook worker spent budget": {"__hook", "pi", "--worker", "--work-budget-ms", "0"},
		// Native observe: a payload no decoder admits is Err (here empty stdin).
		"hook worker undecodable": {"__hook", "claude", "--worker"},
		"hook worker over budget": {"__hook", "claude", "--worker", "--work-budget-ms", "2001"},
		"hook worker budget text": {"__hook", "claude", "--worker", "--work-budget-ms", "+5"},
	}
	// Go-only rows run only in Go: native panics on a bare `tmt workspace`
	// (status 101, parser.rs:997, #7153), and a valid caller-session line that
	// reaches Go's unported marker would run native's real discovery worker.
	goOnlyCases := map[string][]string{
		"workspace bare":               {"workspace"},
		"unported hook caller session": {"__hook", "claude", "--caller-session", "--worker"},
	}
	goOnly := map[string]string{
		"workspace bare":               "status=1 error: '<tmt> workspace' requires a subcommand but one was not provided\\n  [subcommands: show, restore, save, ls, list, rm]\\n\\nUsage: <tmt> workspace [OPTIONS] [COMMAND]",
		"unported hook caller session": "status=2 error: Command '__hook --caller-session' is not yet ported",
	}
	results := map[string]map[string]string{}
	for _, rt := range runtimes {
		rows := maps.Clone(cases)
		if rt.name == "go" {
			maps.Copy(rows, goOnlyCases)
		}
		world := t.TempDir()
		root := storagetest.Seed(t, filepath.Join(world, "state"))
		env := clitest.RequireEnvironment(t, []string{"HOME=" + world, "XDG_CONFIG_HOME=" + filepath.Join(world, "config"),
			rt.rootKey + "=" + root.Dir, flavor.EnvHome + "=" + root.Dir, "PATH=" + clitest.ToolPath})
		results[rt.name] = map[string]string{}
		for name, args := range rows {
			cmd := exec.CommandContext(ctx, rt.executable, args...)
			cmd.Env = env
			if strings.HasPrefix(name, "k pty size ") || strings.HasPrefix(name, "k pty number ") {
				cmd.Dir = world
			}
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
	for name, want := range goOnly {
		if got := results["go"][name]; got != want {
			t.Fatalf("Go %s = %s, want %s", name, got, want)
		}
	}
	for name, got := range results["go"] {
		if _, ok := goOnly[name]; ok {
			continue
		}
		if strings.HasPrefix(got, "status=0") {
			t.Fatalf("Go %s was accepted: %s", name, got)
		}
		if native, ok := results["native"]; ok && native[name] != got {
			t.Fatalf("%s\nGo:     %s\nnative: %s", name, got, native[name])
		}
	}
}
