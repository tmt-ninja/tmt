package cli

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type invocation struct {
	path         []string
	legacyDigest bool
	options      map[string]string
	repeated     map[string][]string
	operands     []string
	json         bool
	help         bool
	version      bool
	flow         exchangeFlowOptions
	// headless: --host headless, which is the built-in host without a screen.
	headless bool
}

type argumentScan struct {
	invocation
	helpPath         []string
	focusArgs        []string
	helpFound        bool
	problem          string
	problemHint      string
	used             []string
	present          []string
	chain            []*commandSpec
	rootExternalAt   int
	rootExternalJSON bool
}

func (s *argumentScan) reject(format string, args ...any) {
	if s.problem == "" {
		s.problem = fmt.Sprintf(format, args...)
	}
}

func findOption(chain []*commandSpec, name string, short rune) *optionSpec {
	for i := range options {
		opt := &options[i]
		if (short != 0 && opt.short != short) || (short == 0 && (opt.shortOnly || opt.name != name)) {
			continue
		}
		leaf := chain[len(chain)-1]
		if slices.Contains(rootOptions, opt.name) || leaf.accepts(opt.name) {
			if opt.name == "plan" && leaf.name == "restore" {
				return &restorePlanOption
			}
			if opt.name == "plan" && leaf.name == "__native-upgrade-extensions" {
				return &extensionUpgradePlanOption
			}
			extensionInstall := len(chain) == 3 && chain[1].name == "extension" && leaf.name == "install"
			if opt.name == "channel" && (leaf.name == "upgrade" || leaf.name == "__native-install" || extensionInstall) {
				return &upgradeChannelOption
			}
			return opt
		}
		// Only x's explicit selector and cursor options are inherited here.
		if len(chain) > 2 && chain[1].name == "x" && slices.Contains(chain[1].options, opt.name) {
			return opt
		}
		return nil
	}
	return nil
}

func (s *argumentScan) option(chain []*commandSpec, opt *optionSpec, value string, supplied bool, tail []string) int {
	if chain[len(chain)-1].name == "__digest-hook" && s.has(opt.name) {
		s.reject("Option '--%s' cannot be used multiple times.", opt.name)
	}
	if !opt.value {
		if supplied {
			s.tooManyValues(chain, opt, value)
			return 0
		}
		s.options[opt.name] = ""
		s.markUsed(opt)
		if opt.name == "help" && !s.helpFound {
			s.helpFound = true
			s.helpPath = slices.Clone(s.path)
		}
		return 0
	}
	if supplied {
		s.setValue(chain, opt, value)
		return 0
	}
	if len(tail) > 0 && tail[0] != "--" && (opt.hyphen || tail[0] == "-" || !strings.HasPrefix(tail[0], "-")) {
		s.setValue(chain, opt, tail[0])
		return 1
	}
	if opt.defaultValue != "" {
		s.setValue(chain, opt, opt.defaultValue)
		return 0
	}
	// Clap parses a following '-' token as the next argument: an unknown one
	// is the refusal, while a known flag leaves this option without a value.
	if len(tail) > 0 && tail[0] != "--" {
		next := tail[0]
		if strings.HasPrefix(next, "--") {
			if name, _, _ := strings.Cut(next[2:], "="); findOption(chain, name, 0) == nil {
				s.unknownArgument(chain, "--"+name, clapLong, tail[1:])
				return 0
			}
		} else if short := []rune(next[1:])[0]; findOption(chain, "", short) == nil {
			s.unknownArgument(chain, "-"+string(short), clapShort, nil)
			return 0
		}
	}
	s.valueRequired(chain, opt)
	return 0
}

// markUsed keeps clap's matcher order of the leaf command's arguments:
// present holds them all, used the visible ones its smart usage lists.
func (s *argumentScan) markUsed(opt *optionSpec) {
	if !slices.Contains(s.present, opt.name) {
		s.present = append(s.present, opt.name)
	}
	if !opt.hidden && !slices.Contains(s.used, opt.name) {
		s.used = append(s.used, opt.name)
	}
}

// addOperands records operands and the positionals they fill, in clap's
// matcher order, checking each against its possible values.
func (s *argumentScan) addOperands(chain []*commandSpec, values ...string) {
	command := chain[len(chain)-1]
	for _, value := range values {
		// Clap refuses excess operands even after the option terminator.
		if command.summary != "" && !command.trailing && !command.variadic && len(s.operands) >= len(command.operands) {
			s.unknownArgument(chain, value, clapValue, nil)
		}
		if index := min(len(s.operands), len(command.operands)-1); index >= 0 {
			name := command.operands[index].name
			if !slices.Contains(s.present, name) {
				s.present = append(s.present, name)
			}
			s.invalidValue(chain, name, value)
		}
		s.operands = append(s.operands, value)
	}
}

func (s *argumentScan) setValue(chain []*commandSpec, opt *optionSpec, value string) {
	s.markUsed(opt)
	s.invalidValue(chain, opt.name, value)
	s.options[opt.name] = value
	if opt.repeat {
		if s.repeated == nil {
			s.repeated = make(map[string][]string)
		}
		s.repeated[opt.name] = append(s.repeated[opt.name], value)
	}
}

// ptyProgramStarts matches clap's hyphen-valued trailing program operand.
func ptyProgramStarts(chain []*commandSpec, token string) bool {
	switch {
	case token == "--":
		return false
	case strings.HasPrefix(token, "--"):
		name, _, _ := strings.Cut(token[2:], "=")
		return findOption(chain, name, 0) == nil
	case strings.HasPrefix(token, "-") && token != "-":
		return strings.ContainsFunc(token[1:], func(short rune) bool {
			return findOption(chain, "", short) == nil
		})
	default:
		return true
	}
}

func scanArguments(args []string) (argumentScan, *commandSpec) {
	scan := argumentScan{invocation: invocation{options: make(map[string]string)}}
	command := &grammar
	chain := []*commandSpec{command}
	for i := 0; i < len(args); i++ {
		token := args[i]
		if command.name == "__pty-serve" && len(scan.operands) == len(command.operands)-1 && ptyProgramStarts(chain, token) {
			scan.addOperands(chain, args[i:]...)
			break
		}
		switch {
		case token == "--":
			if command.name == "focus" && len(scan.operands) == 0 && i+1 < len(args) {
				scan.focusArgs = append(scan.focusArgs, "target")
			}
			rest := args[i+1:]
			// Clap refuses a value past the last operand after -- too.
			if command.summary != "" && !command.trailing && !command.variadic {
				for j, value := range rest {
					if len(scan.operands)+j >= len(command.operands) {
						scan.addOperands(chain, rest[:j]...)
						scan.unknownArgument(chain, value, clapValue, nil)
						rest = nil
						break
					}
				}
			}
			scan.addOperands(chain, rest...)
			i = len(args)
		case strings.HasPrefix(token, "--"):
			name, value, supplied := strings.Cut(token[2:], "=")
			opt := findOption(chain, name, 0)
			if opt == nil {
				scan.unknownArgument(chain, "--"+name, clapLong, args[i+1:])
				continue
			}
			if command == &grammar && opt.name == "json" ||
				command.name == "focus" && (opt.name == "json" || opt.name == "client" || opt.name == "into") {
				scan.focusArgs = append(scan.focusArgs, opt.name)
			}
			i += scan.option(chain, opt, value, supplied, args[i+1:])
		case strings.HasPrefix(token, "-") && token != "-":
			if slices.Equal(scan.path, []string{"config", "set"}) && len(scan.operands) == 1 {
				if _, err := strconv.ParseFloat(token, 64); err == nil {
					scan.addOperands(chain, token)
					continue
				}
			}
			for _, short := range token[1:] {
				opt := findOption(chain, "", short)
				if opt == nil {
					scan.unknownArgument(chain, "-"+string(short), clapShort, nil)
					break
				}
				scan.option(chain, opt, "", false, nil)
			}
		default:
			if len(scan.operands) == 0 {
				if child := command.child(token); child != nil {
					if command == &grammar && token == "__focus-hook" {
						scan.legacyDigest = true
					}
					command = child
					chain = append(chain, child)
					scan.used, scan.present = nil, nil
					scan.path = append(scan.path, child.name)
					continue
				}
				if command == &grammar && i > 0 && scan.problem == "" {
					scan.rootExternalAt = i
					scan.rootExternalJSON = scan.has("json")
				}
				if command == &grammar || len(command.children) > 0 && len(command.operands) == 0 {
					scan.unrecognizedSubcommand(chain, token)
				}
			}
			if command.name == "focus" && len(scan.operands) == 0 {
				scan.focusArgs = append(scan.focusArgs, "target")
			}
			scan.addOperands(chain, token)
			if command.trailing && command.name != "help" && command.name != "__pty-serve" {
				scan.addOperands(chain, args[i+1:]...)
				i = len(args)
			}
		}
	}
	scan.json = scan.has("json")
	scan.chain = chain
	return scan, command
}

func (i invocation) has(name string) bool {
	_, present := i.options[name]
	return present
}

func parse(args []string) (invocation, *output.Failure) {
	ensureGrammar()
	scan, command := scanArguments(args)
	parsed := scan.invocation
	fail := func(code, message string) (invocation, *output.Failure) {
		return parsed, &output.Failure{Code: code, Message: message, Status: 1}
	}
	if scan.problem != "" {
		failure := &output.Failure{Code: "USAGE_ERROR", Message: scan.problem, Status: 1}
		// Native parser.rs: the help hint follows an unexpected argument in
		// human output; the --json message is clap's render alone.
		if !scan.json {
			failure.Suggestion = scan.problemHint
		}
		return parsed, failure
	}
	if !scan.helpFound {
		if problem := missingSubcommand(scan.chain); problem != "" {
			return fail("USAGE_ERROR", problem)
		}
		if problem := scan.validate(); problem != "" {
			return fail("USAGE_ERROR", problem)
		}
	}
	if parsed.has("wait") {
		return fail("USAGE_ERROR", "The --wait option is retired. talk waits for a durable reply by default; use --timeout or --detach.")
	}
	// Keep diagnostics deterministic even when several options are invalid.
	for _, opt := range options {
		if parsed.has(opt.name) && !command.accepts(opt.name) {
			message := fmt.Sprintf("Unknown option or argument '%s' for %s.", opt.name, command.name)
			if !clapHiddenPath(scan.chain) {
				path, usage := clapHelpUsage(scan.chain)
				help := strings.Join(append([]string{flavor.Binary, "help"}, chainNames(scan.chain)...), " ")
				message += fmt.Sprintf("\nUsage: %s\nTry `%s` for supported options.", strings.TrimSpace(path+" "+usage), help)
			}
			return fail("USAGE_ERROR", message)
		}
	}
	if command.name == "team" || parsed.has("team") && command.accepts("team") {
		return fail("UNSUPPORTED_TEAM", "Team workflows are not supported.")
	}
	parsed.version = command == &grammar && parsed.has("version") && !scan.helpFound
	parsed.help = scan.helpFound || command.name == "help" || command == &grammar && !parsed.version
	if parsed.help {
		path := scan.helpPath
		if !scan.helpFound && command.name == "help" {
			path = parsed.operands
		}
		var err error
		parsed.path, err = publicPath(path)
		if err != nil {
			return fail("USAGE_ERROR", err.Error())
		}
	}
	if parsed.json && (parsed.help || parsed.version) {
		return fail("JSON_UNSUPPORTED", "This command does not support --json.")
	}
	if !parsed.help && !parsed.version {
		if problem := validateCommand(command, parsed); problem != "" {
			return fail("USAGE_ERROR", problem)
		}
		if command.name == "focus" {
			if problem := focusUsage(parsed, scan.focusArgs); problem != "" {
				return fail("USAGE_ERROR", problem)
			}
		}
		if slices.Equal(parsed.path, []string{"x", "flow"}) {
			var problem string
			parsed.flow, problem = parseExchangeFlowOptions(parsed)
			if problem != "" {
				return fail("USAGE_ERROR", problem)
			}
		}
	}
	parsed.settleHeadless()
	if parsed.json && slices.Equal(parsed.path, []string{"resume"}) {
		return fail("USAGE_ERROR", "Unknown option or argument 'json' for resume.\nUsage: "+flavor.Binary+" resume [OPTIONS] [name]\nTry `"+flavor.Binary+" help resume` for supported options.")
	}
	if parsed.json && command.name == "run" && parsed.has("resume") && !parsed.has("session") {
		return fail("USAGE_ERROR", "Unknown option or argument 'json' for run.\nUsage: "+flavor.Binary+" run [OPTIONS] <AGENT [ARGS...] | NAME [COMMAND...]>...\nTry `"+flavor.Binary+" help run` for supported options.")
	}
	if parsed.json && command.humanOnly && !(command.name == "run" && (parsed.has("dry-run") || parsed.has("session"))) {
		return fail("JSON_UNSUPPORTED", "This command does not support --json.")
	}
	return parsed, nil
}

func publicPath(path []string) ([]string, error) {
	command := &grammar
	var canonical []string
	for _, name := range path {
		child := command.child(name)
		if child == nil || child.hidden {
			parent := strings.Join(append([]string{grammar.name}, canonical...), " ")
			hint := strings.Join(append([]string{grammar.name, "help"}, canonical...), " ")
			return nil, fmt.Errorf("Unknown command '%s' after %s.\nRun %s to see its commands.", name, parent, hint)
		}
		canonical = append(canonical, child.name)
		command = child
	}
	return canonical, nil
}

func validateCommand(command *commandSpec, parsed invocation) string {
	if slices.Equal(parsed.path, []string{"install"}) {
		return installUsage(parsed)
	}
	if command.summary == "" {
		return ""
	}
	switch command.name {
	case "learn":
		return learnUsage(parsed)
	case "__native-schema":
		return nativeSchemaUsage(parsed)
	}

	return validateOperands(parsed)
}

// clapRules is one command's native clap constraints, transcribed from the
// tmt-cli grammar (grammar.rs and grammar/*.rs) in declaration order: the
// options it requires, arguments required unless another is present,
// requires, conflicts_with, a required single-choice group, and possible
// values. Required positionals come from the command's operands.
type clapRules struct {
	required  []string
	unless    [][2]string
	requires  map[string][]string
	conflicts map[string][]string
	group     *clapGroup
	values    map[string][]string
	// ignoreCase is clap's ignore_case possible-value match.
	ignoreCase bool
}

// clapGroup is a required ArgGroup (multiple false) and its usage form.
type clapGroup struct {
	args    []string
	display string
}

var (
	clapEnrollment = &clapGroup{args: []string{"target", "binding"}, display: "<target|--binding <binding>>"}
	clapRanges     = map[string][]string{"range": {"1d", "7d", "30d"}}
	clapLaunchHost = []string{"tmux", "herdr", "rex", "pty", "headless"}
	clapWorkspace  = clapRules{conflicts: map[string][]string{"host": {"socket"}}}
	// --host is where a restore opens; --socket says which tmux server's
	// snapshots to read. --layout-only is tmux's own, --fresh requires host.
	clapWorkspaceRestore = clapRules{conflicts: map[string][]string{"layout-only": {"host"}},
		requires: map[string][]string{"fresh": {"host"}}}
)

// clapConstraints is the native constraint table, keyed by command path.
// __native-install's rules are added by its nativecompat entry.
var clapConstraints = map[string]clapRules{
	"__native-upgrade-extensions": {unless: [][2]string{{"plan", "yes"}, {"yes", "plan"}}, conflicts: map[string][]string{"plan": {"yes"}}},
	"__hook": {
		requires:  map[string][]string{"caller-session": {"worker"}, "work-budget-ms": {"worker"}},
		conflicts: map[string][]string{"caller-session": {"activity-only"}},
		values:    map[string][]string{"provider": {"claude", "codex", "agy", "pi"}},
	},
	"__digest-hook": {
		requires:  map[string][]string{"work-budget-ms": {"worker"}},
		conflicts: map[string][]string{"activity-only": {"launch"}, "discover-launch": {"activity-only"}},
		group:     &clapGroup{args: []string{"launch", "discover-launch"}, display: "<--launch <launch>|--discover-launch>"},
		values:    map[string][]string{"provider": {"claude", "codex", "agy"}},
	},
	"__allowance":         {values: map[string][]string{"provider": {"claude", "codex", "agy"}}},
	"completion":          {values: map[string][]string{"shell": completionShells}},
	"__completion-script": {values: map[string][]string{"shell": completionShells}},
	"learn": {
		requires:  map[string][]string{"TOPIC": {"skill"}, "topics": {"skill"}},
		conflicts: map[string][]string{"topics": {"TOPIC"}},
	},
	"run": {
		conflicts: map[string][]string{"model": {"resume"}, "effort": {"resume"}, "channel": {"no-channel"},
			"isolated": {"profile", "resume", "channel"}, "profile": {"resume", "channel"}, "dry-run": {"resume"}},
		values: map[string][]string{"host": clapLaunchHost},
	},
	"channel inspect": {conflicts: map[string][]string{"target": {"binding"}}, group: clapEnrollment},
	"channel recover": {required: []string{"generation"}, conflicts: map[string][]string{"target": {"binding"}}, group: clapEnrollment},
	"__pty-serve": {requires: map[string][]string{
		"member-pid": {"terminal-owner"}, "member-start": {"terminal-owner"},
		"created-ms": {"terminal-owner"}, "terminal-directory": {"terminal-owner"},
	}},
	"restart": {conflicts: map[string][]string{"now": {"when-idle", "cancel"}, "cancel": {"driver", "model", "effort", "new", "host", "when-idle", acceptMissingOptions}},
		values: map[string][]string{"host": {core.HeadlessHost, core.BuiltinHost}}},
	"resume": {
		requires: map[string][]string{"driver": {"name"}, "move": {"name"}, "now": {"move"}},
		conflicts: map[string][]string{
			"driver":        {"forget", "forget-launch", "show"},
			"move":          {"forget", "forget-launch", "show"},
			"now":           {"driver"},
			"new":           {"move", "retry", "forget", "forget-launch", "show"},
			"retry":         {"forget"},
			"show":          {"forget", "forget-launch", "retry", "channel", "no-channel", "model", "effort", acceptMissingOptions},
			"forget-launch": {"forget", "retry", "channel", "no-channel", "model", "effort"},
			"model":         {"forget"},
			"effort":        {"forget"},
			"host":          {"show", "forget", "forget-launch"},
			"channel":       {"no-channel", "forget"},
			"no-channel":    {"forget"},
		},
		values: map[string][]string{"host": clapLaunchHost},
	},
	"ls": {
		requires: map[string][]string{"host": {"detected"}, "socket": {"detected"}},
		conflicts: map[string][]string{
			"target": {"room"}, "saved": {"target", "temp"}, "temp": {"target"}, "here": {"target"},
			"all": {"target"}, "detected": {"target", "room", "here"},
		},
	},
	"add": {
		unless:    [][2]string{{"name", "identity"}},
		requires:  map[string][]string{"identity": {"expect"}, "socket": {"expect"}},
		conflicts: map[string][]string{"name": {"identity"}},
	},
	"focus": {
		unless:    [][2]string{{"target", "client"}},
		conflicts: map[string][]string{"into": {"client"}, "client": {"target"}},
		values:    map[string][]string{"into": {"left", "right", "up", "down"}},
	},
	"extension install": {
		requires:  map[string][]string{"archive": {"manifest"}, "manifest": {"archive"}},
		conflicts: map[string][]string{"to": {"archive", "manifest", "repair"}, "repair": {"channel"}},
	},
	"extension upgrade": {conflicts: map[string][]string{"unpin": {"to"}}},
	"mcp":               {required: []string{"identity"}},
	"orch plan add":     {required: []string{"file"}},
	"orch plan set":     {required: []string{"file"}},
	"workspace show":    clapWorkspace,
	"workspace restore": clapWorkspaceRestore,
	"workspace save":    clapWorkspace,
	"workspace ls":      clapWorkspace,
	"workspace rm":      clapWorkspace,
	"setup": {
		requires:  map[string][]string{"remove": {"provider"}},
		conflicts: map[string][]string{"status": {"usage", "no-usage", "remove", "yes"}, "usage": {"no-usage", "remove"}, "no-usage": {"remove"}},
		values:    map[string][]string{"provider": setupProviderNames},
	},
	"install": {
		values: map[string][]string{"agent": {
			"claude", "codex", "gemini", "agy", "pi", "opencode", "muse", "cursor-agent", "all", "herdr",
		}},
		ignoreCase: true,
	},
	"x ack":           {required: []string{"revision"}},
	"x withdraw":      {required: []string{"reason"}},
	"reply":           {required: []string{"receipt"}},
	"orch":            {values: clapRanges},
	"orch preview":    {required: []string{"file"}, values: clapRanges},
	"orch job import": {required: []string{"file", "source-id", "digest"}},
	"orch job add":    {required: []string{"file"}},
	"orch job edit":   {required: []string{"file"}},
}

// installUsage is native parser.rs's typed translation for install, which
// refuses before any effect.
func installUsage(parsed invocation) string {
	directory, explicit := parsed.options["dir"]
	switch {
	case !explicit:
		return ""
	case strings.TrimSpace(directory) == "":
		return "Install directory must not be empty."
	case len(parsed.operands) != 0:
		return "The --dir option cannot be combined with an agent or all."
	}
	return ""
}

// loneDash refuses "-" as a whole message. It is how other tools ask for
// standard input, so the piped text would be lost and "-" sent in its place.
func loneDash(parsed invocation) string {
	path := strings.Join(parsed.path, " ")
	target := map[string]string{"talk": "NAME", "room send": "ROOM", "room broadcast": "ROOM", "terminal send": "TERMINAL"}[path]
	var text, next string
	switch {
	case target != "":
		text = parsed.operands[1]
		next = fmt.Sprintf(`Give the text itself: %s %s %s "TEXT", or "$(cat FILE)" for a file.`, flavor.Binary, path, target)
	case path == "reply":
		text, next = parsed.options["message"], "To read standard input, use --stdin instead of --message."
	case path == "answer":
		text, next = answerOperands(parsed).text, "To read standard input, use --stdin instead of '-'."
	}
	if text != "-" {
		return ""
	}
	return "Nothing was sent: '-' does not read standard input here. " + next
}

func validateOperands(parsed invocation) string {
	if problem := loneDash(parsed); problem != "" {
		return problem
	}
	switch parsed.path[0] {
	case "channel":
		return channelUsage(parsed)
	case "role":
		if len(parsed.path) == 2 && parsed.path[1] == "set" {
			return validateContent(parsed, len(parsed.operands) != 0)
		}
	case "identity":
		if parsed.has("expect-name") && (len(parsed.operands) != 1 || !core.IsCanonicalIdentityID(parsed.operands[0])) {
			return "--expect-name needs the identity's UUID."
		}
	case "add":
		if parsed.has("expect") {
			return validateGuardedAdd(parsed)
		}
	case "check":
		if parsed.has("expect-name") && (!parsed.has("capture-only") || !core.IsCanonicalIdentityID(parsed.operands[0])) {
			return "--expect-name needs --capture-only and the identity's canonical UUIDv4."
		}
		_, failure := checkLines(parsed)
		return failure
	case "run":
		return validateRunOperands(parsed)
	case "talk":
		if p := parsed.options["priority"]; parsed.has("priority") {
			if !slices.Contains([]string{"urgent", "normal", "low"}, p) {
				return "Use --priority urgent, normal or low."
			}
			if parsed.has("passthrough") || parsed.has("urgent") && p != "urgent" {
				return "Conflicting priority and delivery options."
			}
		}
		if priority, _, _ := talkIntent(parsed); parsed.has("max-wait") && priority != "low" {
			return "--max-wait requires --priority low."
		}
		if parsed.has("reply") && (parsed.has("no-reply") || parsed.has("passthrough")) {
			return "--reply asks for a reply; it takes no --no-reply or --passthrough."
		}
		if parsed.has("no-reply") && (parsed.has("timeout") || parsed.has("passthrough")) {
			return "--no-reply waits for nothing; it takes no --timeout or --passthrough."
		}
		if parsed.has("timeout") && parsed.has("detach") {
			return "Use either --timeout or --detach, not both."
		}
		if parsed.has("passthrough") && (parsed.has("timeout") || parsed.has("room") || parsed.has("no-preamble")) {
			return "--passthrough sends the message as typed and returns at once; it takes no --timeout, --room or --no-preamble."
		}
		if kind := parsed.options["kind"]; parsed.has("kind") && !slices.Contains([]string{"decision", "review", "fyi"}, kind) {
			return fmt.Sprintf("Invalid value '%s' for '--kind'.", kind)
		}
	case "reply", "result":
		id := parsed.operands[0]
		if len(id) == 0 || len(id) > 256 || !utf8.ValidString(id) {
			return "Request ID must contain 1 through 256 UTF-8 bytes."
		}
		if parsed.path[0] == "reply" {
			return validateContent(parsed, parsed.has("message"))
		}
	case "answer":
		if !parsed.has("request") && len(parsed.operands) == 0 {
			return "Usage: name who is waiting (" + flavor.Binary + " answer <from> <text>) or choose --request <id>."
		}
		return validateContent(parsed, answerOperands(parsed).inline)
	case "inbox":
		_, failure := optionalDecimal(parsed, "limit", 1, 200)
		return failure
	case "x":
		return validateExchangeOptions(parsed)
	}
	return ""
}

func validateRunOperands(inv invocation) string {
	if session, ok := inv.options["session"]; ok {
		switch inv.options["host"] {
		case "":
			return "Name the host with --host tmux or --host rex."
		case "pty", "headless":
			return "The built-in host has no sessions. Run the same command without --session."
		case "herdr":
			return "Herdr cannot open a pane with a command yet. Run inside a Herdr pane without --session, or use another host."
		case "tmux":
			if strings.ContainsAny(session, ".:") {
				return "tmux changes session names containing . or :. Choose another name."
			}
		}
		if strings.TrimSpace(session) == "" || !utf8.ValidString(session) || strings.ContainsFunc(session, unicode.IsControl) {
			return "Use a nonempty session name without control characters."
		}
	}
	name := inv.operands[0]
	if !utf8.ValidString(name) {
		return "Identity name must be valid UTF-8."
	}
	if problem := profileUsage(inv); problem != "" {
		return problem
	}
	if len(inv.operands) == 1 {
		return ""
	}
	if !nativeRunProvider(name) && strings.HasPrefix(inv.operands[1], "-") {
		return "The command must not start with '-'. TMT options go before the name: " + flavor.Binary + " run -s Alice <command>."
	}
	if inv.has("resume") {
		return "Use `" + flavor.Binary + " run --resume <name>` to resume, or pass the command's own flags after the name; do not combine both forms."
	}
	return ""
}

// The grammar preserves native provider tails even for executables outside the
// phase 1 driver set. Selection and host admission happen after parsing.
var nativeRunProviders = drivers.NativeExecutables()

func nativeRunProvider(executable string) bool {
	return slices.Contains(nativeRunProviders[:], executable)
}

func validateContent(parsed invocation, inline bool) string {
	sources := 0
	for _, supplied := range []bool{inline, parsed.has("file"), parsed.has("stdin")} {
		if supplied {
			sources++
		}
	}
	if sources != 1 {
		return "Usage: select exactly one inline content, --file, or supported --stdin source."
	}
	return ""
}

// optionalDecimal matches the native decimal-only option grammar. An omitted
// option returns zero so the service can apply its own default.
func optionalDecimal(inv invocation, name string, minimum, maximum uint64) (uint64, string) {
	if !inv.has(name) {
		return 0, ""
	}
	return parseDecimal(inv.options[name], "--"+name, minimum, maximum)
}

func parseDecimal(value, label string, minimum, maximum uint64) (uint64, string) {
	number, err := strconv.ParseUint(value, 10, 64)
	if err != nil || number < minimum || number > maximum {
		return 0, fmt.Sprintf("%s must be a decimal integer between %d and %d.", label, minimum, maximum)
	}
	return number, ""
}

func validateExchangeOptions(inv invocation) string {
	if len(inv.path) == 2 {
		switch inv.path[1] {
		case "ack":
			_, failure := optionalDecimal(inv, "revision", 1, core.MaxJSSafeInteger)
			return failure
		case "listen":
			for _, name := range []string{"timeout", "debounce"} {
				if !inv.has(name) {
					continue
				}
				value, failure := durationSeconds(inv.options[name])
				if failure != nil {
					return failure.Message
				}
				if !core.ValidObserverTimeoutSeconds(value) {
					return "Listen timeout and debounce must be finite, positive, and no greater than 24 hours."
				}
			}
			return ""
		case "ls":
		default:
			return ""
		}
	}
	if _, failure := optionalDecimal(inv, "limit", 1, 200); failure != "" {
		return failure
	}
	_, failure := optionalDecimal(inv, "after", 0, core.MaxJSSafeInteger)
	return failure
}
