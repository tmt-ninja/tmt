package cli

import (
	"cmp"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// The parser's usage refusals are native clap 4.6.6's: its RichFormatter text
// (error/format.rs) is the --json message as is, and the human output adds
// native parser.rs's help hint after an unexpected argument.

type clapArgKind int

const (
	clapLong clapArgKind = iota
	clapShort
	clapValue
)

// unknownArgument is clap's UnknownArgument error (parser.rs
// did_you_mean_error for a long, the short-flag path, and an unexpected
// value): the argument, a similar long or a subcommand's flag, the "-- "
// tip when the command takes operands, and the usage line, smart for a long.
func (s *argumentScan) unknownArgument(chain []*commandSpec, arg string, kind clapArgKind, remaining []string) {
	if s.problem != "" {
		return
	}
	leaf := chain[len(chain)-1]
	positionals := clapPositionals(chain)
	var similar, subcommandTip string
	var tips []string
	used := []string(nil)
	operands := 0
	trailing := false
	switch kind {
	case clapLong:
		name := strings.TrimPrefix(arg, "--")
		used, operands = slices.Clone(s.used), len(s.operands)
		if candidates := clapSimilar(name, clapLongs(chain)); len(candidates) > 0 {
			match := candidates[len(candidates)-1]
			similar = "--" + match
			if opt := findOption(chain, match, 0); opt != nil && !opt.hidden && !slices.Contains(used, match) {
				used = append(used, match)
			}
		} else {
			subcommandTip = clapSubcommandFlag(chain, name, remaining)
		}
		trailing = (similar == "" || leaf.trailing) && len(positionals) > 0
	case clapShort:
		trailing = len(positionals) > 0
	}
	if trailing {
		tips = append(tips, "to pass '"+arg+"' as a value, use '-- "+arg+"'")
	}
	if subcommandTip != "" {
		tips = append(tips, subcommandTip)
	}
	message := "error: unexpected argument '" + arg + "' found"
	if similar != "" {
		message += "\n\n  tip: a similar argument exists: '" + similar + "'"
	}
	if len(tips) > 0 && similar == "" {
		message += "\n"
	}
	for _, tip := range tips {
		message += "\n  tip: " + tip
	}
	message += "\n\n" + clapUsage(chain, used, operands) + "\n"
	s.problem = message
	if len(chain) == 1 || clapHiddenPath(chain) {
		s.problemHint = "Run " + flavor.Binary + " help to see the commands and options."
	} else {
		s.problemHint = "Run " + flavor.Binary + " help " + strings.Join(chainNames(chain), " ") + " to see its options."
	}
}

// valueRequired is clap's EmptyValue error for an option given last or
// followed by a known flag; it has no usage line and no hint.
func (s *argumentScan) valueRequired(chain []*commandSpec, opt *optionSpec) {
	valueName := opt.name
	if name, ok := chain[len(chain)-1].valueNames[opt.name]; ok {
		valueName = name
	}
	s.reject("error: a value is required for '--%s <%s>' but none was supplied\n", opt.name, valueName)
}

func chainNames(chain []*commandSpec) []string {
	names := make([]string, 0, len(chain)-1)
	for _, command := range chain[1:] {
		names = append(names, command.name)
	}
	return names
}

// clapHiddenUsage is native clap's help usage of the hidden commands, which
// have no help page. Provenance: recorded 2026-12-02 from the native oracle
// (tmt-cli grammar on poc/go, clap_builder 4.6.6 per rust/Cargo.lock) by the
// "hidden <command>" rows of TestOptionValueStartingWithDashMatchesNative
// (`<command> --bogus`); those paired rows guard this table against drift.
var clapHiddenUsage = map[string]string{
	"team":                          "[OPTIONS] [scope]",
	"__consumption-sample":          "[OPTIONS]",
	"__native-compact-database":     "[OPTIONS]",
	"__native-install":              "[OPTIONS]",
	"__native-refresh-integrations": "[OPTIONS]",
	"__native-refresh-skills":       "[OPTIONS]",
	"__native-rename-database":      "[OPTIONS]",
	"__native-schema":               "[OPTIONS] --json --source-sha <source-sha>",
	"__native-upgrade-extensions":   "[OPTIONS]",
	"__allowance":                   "[OPTIONS] <provider>",
	"__flush":                       "[OPTIONS] <log-id>",
	"__pty-serve":                   "[OPTIONS] <directory> <id> <cols> <rows> <program>...",
	"__reply-notice-worker":         "[OPTIONS] <batch-id> <log-id>",
	"__request-observer":            "[OPTIONS] <request-id>",
	"__completion-script":           "[OPTIONS] <shell>",
	"__complete":                    "[OPTIONS] [words]...",
	"__channel-server":              "[OPTIONS] <harness> <binding-id> <generation> <directory>",
	"__hook":                        "[OPTIONS] <provider>",
	"__digest-hook":                 "[OPTIONS] <--launch <launch>|--discover-launch> <provider>",
}

// clapHelpUsage is the command's native help usage (clap write_help_usage),
// the line an error shows when no argument was used.
func clapHelpUsage(chain []*commandSpec) (path, rest string) {
	key := strings.Join(chainNames(chain), " ")
	path = strings.Join(append([]string{flavor.Binary}, chainNames(chain)...), " ")
	if usage, ok := clapHiddenUsage[key]; ok {
		return path, usage
	}
	page := helpStyleCodes.Replace(helpPages[key])
	for line := range strings.SplitSeq(page, "\n") {
		if after, ok := strings.CutPrefix(line, "Usage: "+path); ok {
			// The help page is the public projection; the parsing command
			// also has the inherited visible --json, so clap's options tag
			// is always there (workspace, mcp).
			rest = strings.TrimSpace(after)
			if !strings.HasPrefix(rest, "[OPTIONS]") {
				rest = strings.TrimSpace("[OPTIONS] " + rest)
			}
			return path, rest
		}
	}
	return path, "[OPTIONS]"
}

// clapHiddenPath is native diagnostics::inspect, which names no help path
// once the command line enters a hidden command.
func clapHiddenPath(chain []*commandSpec) bool {
	return slices.ContainsFunc(chain[1:], func(command *commandSpec) bool { return command.hidden })
}

// clapUsageTokens splits a usage line at spaces outside <> and [].
func clapUsageTokens(text string) []string {
	var tokens []string
	depth, start := 0, 0
	for i, r := range text {
		switch r {
		case '<', '[':
			depth++
		case '>', ']':
			depth--
		case ' ':
			if depth == 0 {
				if i > start {
					tokens = append(tokens, text[start:i])
				}
				start = i + 1
			}
		}
	}
	if start < len(text) {
		tokens = append(tokens, text[start:])
	}
	return tokens
}

// clapUsageParts splits the help usage after the program path into the
// required options and groups, and the positionals (clap write_args order).
func clapUsageParts(chain []*commandSpec) (required, positionals []string) {
	_, rest := clapHelpUsage(chain)
	tokens := clapUsageTokens(rest)
	for i := 0; i < len(tokens); i++ {
		token := tokens[i]
		switch {
		case token == "[OPTIONS]" || token == "[COMMAND]":
		case strings.HasPrefix(token, "--"):
			if i+1 < len(tokens) && strings.HasPrefix(tokens[i+1], "<") && !strings.HasPrefix(tokens[i+1], "<--") &&
				findOption(chain, strings.TrimPrefix(token, "--"), 0) != nil &&
				findOption(chain, strings.TrimPrefix(token, "--"), 0).value {
				token += " " + tokens[i+1]
				i++
			}
			required = append(required, token)
		case strings.HasPrefix(token, "<--") || strings.HasPrefix(token, "[--"):
			required = append(required, token)
		default:
			positionals = append(positionals, token)
		}
	}
	return required, positionals
}

func clapPositionals(chain []*commandSpec) []string {
	_, positionals := clapUsageParts(chain)
	return slices.DeleteFunc(positionals, func(token string) bool { return token == "<COMMAND>" })
}

// clapUsage is clap create_usage_with_title: the help usage when nothing was
// used, else the smart usage of the required and used arguments, with each
// used optional positional shown as given.
func clapUsage(chain []*commandSpec, used []string, operands int) string {
	path, rest := clapHelpUsage(chain)
	if len(used) == 0 && operands == 0 {
		return strings.TrimSpace("Usage: " + path + " " + rest)
	}
	required, positionals := clapUsageParts(chain)
	parts := slices.Clone(required)
	var groups []string
	parts = slices.DeleteFunc(parts, func(token string) bool {
		if strings.HasPrefix(token, "<--") || strings.HasPrefix(token, "[--") {
			groups = append(groups, token)
			return true
		}
		return false
	})
	for _, name := range used {
		// A member of a required group shows only inside its group.
		if slices.ContainsFunc(append(slices.Clone(groups), positionals...), func(group string) bool {
			return strings.Contains(group, "|--"+name+" ") || strings.Contains(group, "|--"+name+">") ||
				strings.Contains(group, "<--"+name+" ") || strings.Contains(group, "<--"+name+"|")
		}) {
			continue
		}
		token := "--" + name
		if opt := findOption(chain, name, 0); opt != nil && opt.value {
			valueName := name
			if override, ok := chain[len(chain)-1].valueNames[name]; ok {
				valueName = override
			}
			token += " <" + valueName + ">"
		}
		if !slices.Contains(parts, token) {
			parts = append(parts, token)
		}
	}
	parts = append(parts, groups...)
	for i, token := range positionals {
		if i < operands && strings.HasPrefix(token, "[") {
			name, suffix, _ := strings.Cut(token[1:], "]")
			token = "<" + name + ">" + suffix
		}
		parts = append(parts, token)
	}
	return strings.TrimSpace("Usage: " + path + " " + strings.Join(parts, " "))
}

// clapLongs are the long names clap's keymap holds for the command: its own
// arguments in declaration order, then the inherited ones.
func clapLongs(chain []*commandSpec) []string {
	leaf := chain[len(chain)-1]
	var names []string
	for _, name := range leaf.options {
		if opt := findOption(chain, name, 0); opt != nil && !opt.shortOnly && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	for i := range options {
		name := options[i].name
		if opt := findOption(chain, name, 0); opt != nil && !opt.shortOnly && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// clapSimilar is clap suggestions::did_you_mean: Jaro above 0.7, ascending,
// an equal score after the earlier candidates.
func clapSimilar(value string, candidates []string) []string {
	type match struct {
		name  string
		score float64
	}
	var matches []match
	for _, candidate := range candidates {
		if score := jaroSimilarity([]rune(value), []rune(candidate)); score > 0.7 {
			matches = append(matches, match{candidate, score})
		}
	}
	slices.SortStableFunc(matches, func(a, b match) int { return cmp.Compare(a.score, b.score) })
	names := make([]string, 0, len(matches))
	for _, m := range matches {
		names = append(names, m.name)
	}
	return names
}

// clapSubcommandFlag is did_you_mean_flag's subcommand branch: a similar long
// of a subcommand named later on the command line, the earliest one winning.
func clapSubcommandFlag(chain []*commandSpec, name string, remaining []string) string {
	leaf := chain[len(chain)-1]
	best, tip := -1, ""
	for i := range leaf.children {
		child := &leaf.children[i]
		position := slices.Index(remaining, child.name)
		if position < 0 || best >= 0 && position >= best {
			continue
		}
		candidates := clapSimilar(name, clapLongs(append(slices.Clone(chain), child)))
		if len(candidates) == 0 {
			continue
		}
		best, tip = position, "'"+child.name+" --"+candidates[len(candidates)-1]+"' exists"
	}
	return tip
}

// tooManyValues is clap's UnneededAttachedValue for a flag given "=value":
// the usage lists the present visible arguments and the flag itself.
func (s *argumentScan) tooManyValues(chain []*commandSpec, opt *optionSpec, value string) {
	if s.problem != "" {
		return
	}
	used := slices.Clone(s.used)
	if !opt.hidden && !slices.Contains(used, opt.name) {
		used = append(used, opt.name)
	}
	s.problem = "error: unexpected value '" + value + "' for '--" + opt.name + "' found; no more were expected\n\n" +
		clapUsage(chain, used, len(s.operands)) + "\n"
}

// clapSubcommandNames is clap all_subcommand_names in native declaration
// order: the help page's command rows, each followed by its aliases.
func clapSubcommandNames(chain []*commandSpec) []string {
	leaf := chain[len(chain)-1]
	page := helpStyleCodes.Replace(helpPages[strings.Join(chainNames(chain), " ")])
	_, rows, _ := strings.Cut(page, "\nCommands:\n")
	rows, _, _ = strings.Cut(rows, "\n\n")
	var names []string
	for line := range strings.SplitSeq(rows, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		names = append(names, fields[0])
		if child := leaf.child(fields[0]); child != nil {
			names = append(names, child.aliases...)
		}
	}
	return names
}

// unrecognizedSubcommand is clap's InvalidSubcommand for a nested command:
// similar subcommands as a tip, and the command's help usage.
func (s *argumentScan) unrecognizedSubcommand(chain []*commandSpec, token string) {
	if s.problem != "" {
		return
	}
	message := "error: unrecognized subcommand '" + token + "'"
	switch candidates := clapSimilar(token, clapSubcommandNames(chain)); len(candidates) {
	case 0:
	case 1:
		message += "\n\n  tip: a similar subcommand exists: '" + candidates[0] + "'"
	default:
		message += "\n\n  tip: some similar subcommands exist: '" + strings.Join(candidates, "', '") + "'"
	}
	s.problem = message + "\n\n" + clapUsage(chain, nil, 0) + "\n"
}

// missingSubcommand is clap's MissingSubcommand for a command whose native
// usage requires one ("<COMMAND>").
func missingSubcommand(chain []*commandSpec) string {
	if len(chain) < 2 || len(chain[len(chain)-1].children) == 0 {
		return ""
	}
	usage := clapUsage(chain, nil, 0)
	if !strings.HasSuffix(usage, "<COMMAND>") {
		return ""
	}
	path := strings.Join(append([]string{flavor.Binary}, chainNames(chain)...), " ")
	return "error: '" + path + "' requires a subcommand but one was not provided\n  [subcommands: " +
		strings.Join(clapSubcommandNames(chain), ", ") + "]\n\n" + usage + "\n"
}
