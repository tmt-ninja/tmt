package cli

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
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
	if len(used) == 0 && operands == 0 {
		path, rest := clapHelpUsage(chain)
		return strings.TrimSpace("Usage: " + path + " " + rest)
	}
	ids := slices.Clone(used)
	for index, operand := range chain[len(chain)-1].operands {
		if index < operands {
			ids = append(ids, operand.name)
		}
	}
	return clapSmartUsage(chain, ids)
}

// clapSmartUsage is clap write_smart_usage: the required options and groups
// of the help usage, then the given options in order, the groups, and every
// positional, in <> when required or given.
func clapSmartUsage(chain []*commandSpec, ids []string) string {
	path, _ := clapHelpUsage(chain)
	operands := chain[len(chain)-1].operands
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
	for _, name := range ids {
		if clapPositionalIndex(chain, name) >= 0 {
			continue
		}
		// A member of a required group shows only inside its group.
		if slices.ContainsFunc(append(slices.Clone(groups), positionals...), func(group string) bool {
			return strings.Contains(group, "|--"+name+" ") || strings.Contains(group, "|--"+name+">") ||
				strings.Contains(group, "<--"+name+" ") || strings.Contains(group, "<--"+name+"|")
		}) {
			continue
		}
		if token := clapDisplay(chain, name, true); !slices.Contains(parts, token) {
			parts = append(parts, token)
		}
	}
	parts = append(parts, groups...)
	for index, token := range positionals {
		if index < len(operands) && slices.Contains(ids, operands[index].name) && strings.HasPrefix(token, "[") {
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

// unrecognizedSubcommand is clap's InvalidSubcommand: similar public
// subcommands as a tip, and the command's help usage.
func (s *argumentScan) unrecognizedSubcommand(chain []*commandSpec, token string) {
	if s.problem != "" {
		return
	}
	message := "error: unrecognized subcommand '" + token + "'"
	// Native diagnostics.rs parser_error_context: clap suggests among every
	// subcommand, hidden ones included, then the hidden ones are dropped;
	// when nothing public remains, the error points at help instead.
	visible := clapSubcommandNames(chain)
	names := slices.Clone(visible)
	for _, child := range chain[len(chain)-1].children {
		if !slices.Contains(visible, child.name) {
			names = append(names, child.name)
		}
	}
	similar := clapSimilar(token, names)
	candidates := slices.DeleteFunc(slices.Clone(similar), func(name string) bool { return !slices.Contains(visible, name) })
	if len(similar) != 0 && len(candidates) == 0 {
		if len(chain) == 1 {
			s.problemHint = "Run " + flavor.Binary + " help to see the commands and options."
		} else {
			s.problemHint = "Run " + flavor.Binary + " help " + strings.Join(chainNames(chain), " ") + " to see its options."
		}
	}
	switch len(candidates) {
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
	// Native declares no required subcommand for workspace, yet its typed
	// translation panics without one (#7153); Go refuses like every parent.
	if !strings.HasSuffix(usage, "<COMMAND>") && strings.Join(chainNames(chain), " ") != "workspace" {
		return ""
	}
	path := strings.Join(append([]string{flavor.Binary}, chainNames(chain)...), " ")
	return "error: '" + path + "' requires a subcommand but one was not provided\n  [subcommands: " +
		strings.Join(clapSubcommandNames(chain), ", ") + "]\n\n" + usage + "\n"
}

// clapRulesFor is the leaf command's native constraints.
func clapRulesFor(chain []*commandSpec) clapRules {
	return clapConstraints[strings.Join(chainNames(chain), " ")]
}

// clapPositionalIndex is a positional's index among the leaf's operands.
func clapPositionalIndex(chain []*commandSpec, id string) int {
	return slices.IndexFunc(chain[len(chain)-1].operands, func(operand operandSpec) bool { return operand.name == id })
}

// clapDisplay is clap's Arg display: "--name <VALUE>" for an option ("[<V>]"
// when its value is optional), and the positional's value name, in <> when
// required (or forced) and [] otherwise, with "..." when it takes many.
func clapDisplay(chain []*commandSpec, id string, forceRequired bool) string {
	leaf := chain[len(chain)-1]
	if index := clapPositionalIndex(chain, id); index >= 0 {
		inner, suffix := id, ""
		if tokens := clapPositionals(chain); index < len(tokens) && !strings.Contains(tokens[index], "|--") {
			token := tokens[index]
			token, suffix = strings.TrimSuffix(token, "..."), map[bool]string{true: "..."}[strings.HasSuffix(token, "...")]
			inner = token[1 : len(token)-1]
		}
		if forceRequired || leaf.operands[index].required {
			return "<" + inner + ">" + suffix
		}
		return "[" + inner + "]" + suffix
	}
	opt := findOption(chain, id, 0)
	if opt == nil || !opt.value {
		return "--" + id
	}
	valueName := id
	if override, ok := leaf.valueNames[id]; ok {
		valueName = override
	}
	if opt.defaultValue != "" {
		return "--" + id + " [<" + valueName + ">]"
	}
	return "--" + id + " <" + valueName + ">"
}

// invalidValue reports clap's InvalidValue or ValueValidation as the argument
// is parsed, before missing operands or other constraints are checked.
func (s *argumentScan) invalidValue(chain []*commandSpec, id, value string) {
	if s.problem != "" {
		return
	}
	if name := chain[len(chain)-1].name; id == "work-budget-ms" && (name == "__hook" || name == "__digest-hook") {
		s.invalidWorkBudget(chain, id, value)
		return
	}
	if chain[len(chain)-1].name == "__pty-serve" {
		switch id {
		case "cols", "rows", "member-pid", "created-ms":
			s.invalidPTYNumber(chain, id, value)
			return
		}
	}
	rules := clapRulesFor(chain)
	values, ok := rules.values[id]
	if id == "skill" && len(chain) == 2 && chain[1].name == "learn" {
		values, ok = skills.Names(), true
	}
	if !ok || slices.ContainsFunc(values, func(candidate string) bool {
		return candidate == value || rules.ignoreCase && strings.EqualFold(candidate, value)
	}) {
		return
	}
	message := "error: invalid value '" + value + "' for '" + clapDisplay(chain, id, false) + "'"
	if value == "" {
		message = "error: a value is required for '" + clapDisplay(chain, id, false) + "' but none was supplied"
	}
	message += "\n  [possible values: " + strings.Join(values, ", ") + "]"
	if candidates := clapSimilar(value, values); len(candidates) > 0 {
		message += "\n\n  tip: a similar value exists: '" + candidates[len(candidates)-1] + "'"
	}
	s.problem = message + "\n"
}

// Native clap parses u16 positionals as i64 before checking the u16 range.
// The optional terminal fields use u64 directly.
func (s *argumentScan) invalidPTYNumber(chain []*commandSpec, id, value string) {
	position := id == "cols" || id == "rows"
	var number int64
	var err error
	if position {
		number, err = strconv.ParseInt(value, 10, 64)
	} else {
		_, err = parsePTYUnsigned(value, 64)
	}
	var reason string
	switch {
	case value == "":
		reason = "cannot parse integer from empty string"
	case errors.Is(err, strconv.ErrRange) && strings.HasPrefix(value, "-"):
		reason = "number too small to fit in target type"
	case errors.Is(err, strconv.ErrRange):
		reason = "number too large to fit in target type"
	case err != nil:
		reason = "invalid digit found in string"
	case position && (number < 0 || number > 65535):
		reason = fmt.Sprintf("%d is not in 0..=65535", number)
	default:
		return
	}
	s.problem = fmt.Sprintf("error: invalid value '%s' for '%s': %s\n", value, clapDisplay(chain, id, false), reason)
}

// invalidWorkBudget is native grammar/installation.rs's work-budget-ms
// value parser, shared by both lifecycle callbacks.
func (s *argumentScan) invalidWorkBudget(chain []*commandSpec, id, value string) {
	var reason string
	if value == "" || strings.Trim(value, "0123456789") != "" {
		reason = "work budget must be decimal milliseconds"
	} else if budget, err := strconv.ParseUint(value, 10, 64); err != nil {
		reason = "work budget is too large"
	} else if budget > uint64(hookBudget.Milliseconds()) {
		reason = "work budget exceeds the worker maximum"
	} else {
		return
	}
	s.problem = fmt.Sprintf("error: invalid value '%s' for '%s': %s\n", value, clapDisplay(chain, id, false), reason)
}

func parsePTYUnsigned(value string, bits int) (uint64, error) {
	// Rust's unsigned decimal parser accepts one leading plus.
	return strconv.ParseUint(strings.TrimPrefix(value, "+"), 10, bits)
}

// clapDirectConflicts is clap gather_arg_direct_conflicts: the argument's
// conflicts_with and the other members of its single-choice group.
func clapDirectConflicts(rules clapRules, id string) []string {
	conflicts := slices.Clone(rules.conflicts[id])
	if rules.group != nil && slices.Contains(rules.group.args, id) {
		for _, member := range rules.group.args {
			if member != id {
				conflicts = append(conflicts, member)
			}
		}
	}
	return conflicts
}

// clapConflictsWith is clap Conflicts::gather_conflicts against the present
// arguments, in matcher order.
func clapConflictsWith(rules clapRules, present []string, id string) []string {
	var found []string
	for _, other := range present {
		if other != id && (slices.Contains(clapDirectConflicts(rules, id), other) || slices.Contains(clapDirectConflicts(rules, other), id)) &&
			!slices.Contains(found, other) {
			found = append(found, other)
		}
	}
	return found
}

// clapVisible drops hidden options, which clap's usage never lists.
func clapVisible(chain []*commandSpec, ids []string) []string {
	return slices.DeleteFunc(slices.Clone(ids), func(id string) bool {
		opt := findOption(chain, id, 0)
		return clapPositionalIndex(chain, id) < 0 && opt != nil && opt.hidden
	})
}

// validate is clap Validator::validate after the subcommand check: argument
// conflicts, then the missing required arguments.
func (s *argumentScan) validate() string {
	chain := s.chain
	leaf := chain[len(chain)-1]
	rules, declared := clapConstraints[strings.Join(chainNames(chain), " ")]
	if leaf == &grammar || leaf.summary == "" && !declared {
		return ""
	}
	for _, id := range s.present {
		conflicts := clapConflictsWith(rules, s.present, id)
		if len(conflicts) == 0 {
			continue
		}
		message := "error: the argument '" + clapDisplay(chain, id, false) + "' cannot be used with"
		if len(conflicts) == 1 {
			message += " '" + clapDisplay(chain, conflicts[0], false) + "'"
		} else {
			message += ":"
			for _, other := range conflicts {
				message += "\n  " + clapDisplay(chain, other, false)
			}
		}
		// build_conflict_err_usage: the present visible arguments without
		// the conflicting ones, after the arguments they require.
		used := slices.DeleteFunc(clapVisible(chain, s.present), func(other string) bool { return slices.Contains(conflicts, other) })
		var required []string
		for _, other := range used {
			for _, needed := range rules.requires[other] {
				if !slices.Contains(used, needed) && !slices.Contains(conflicts, needed) && !slices.Contains(required, needed) {
					required = append(required, needed)
				}
			}
		}
		return message + "\n\n" + clapSmartUsage(chain, append(required, used...)) + "\n"
	}
	return s.missingRequired(rules)
}

// missingRequired is clap validate_required and missing_required_error.
func (s *argumentScan) missingRequired(rules clapRules) string {
	chain := s.chain
	leaf := chain[len(chain)-1]
	isPresent := func(id string) bool { return slices.Contains(s.present, id) }
	// The required graph: required arguments in declaration order, the
	// required group, then what the present arguments require.
	var graph []string
	add := func(id string) {
		if !slices.Contains(graph, id) {
			graph = append(graph, id)
		}
	}
	for _, operand := range leaf.operands {
		if operand.required {
			add(operand.name)
		}
	}
	for _, id := range rules.required {
		add(id)
	}
	const group = "\x00group"
	if rules.group != nil {
		add(group)
	}
	gathered := len(graph)
	for _, id := range s.present {
		for _, needed := range rules.requires[id] {
			add(needed)
		}
	}
	var missing []string
	highest := -1
	for _, id := range graph {
		if id == group {
			if !slices.ContainsFunc(rules.group.args, isPresent) {
				missing = append(missing, id)
			}
			continue
		}
		if isPresent(id) || len(clapConflictsWith(rules, s.present, id)) > 0 {
			continue
		}
		missing = append(missing, id)
		highest = max(highest, clapPositionalIndex(chain, id))
	}
	for _, pair := range rules.unless {
		if !isPresent(pair[0]) && !isPresent(pair[1]) {
			missing = append(missing, pair[0])
			highest = max(highest, clapPositionalIndex(chain, pair[0]))
		}
	}
	for index := range highest {
		if id := leaf.operands[index].name; !isPresent(id) {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return ""
	}
	// get_required_usage_from: options, the group, then positionals by index.
	var opts, positionals []string
	groupMissing := false
	for _, id := range append(slices.Clone(graph), missing...) {
		switch {
		case id == group:
			groupMissing = groupMissing || !slices.ContainsFunc(rules.group.args, isPresent)
		case isPresent(id) || rules.group != nil && slices.Contains(rules.group.args, id):
		case clapPositionalIndex(chain, id) >= 0:
			if display := clapDisplay(chain, id, true); !slices.Contains(positionals, display) {
				positionals = append(positionals, display)
			}
		default:
			if display := clapDisplay(chain, id, true); !slices.Contains(opts, display) {
				opts = append(opts, display)
			}
		}
	}
	slices.SortStableFunc(positionals, func(a, b string) int {
		return cmp.Compare(clapDisplayIndex(chain, a), clapDisplayIndex(chain, b))
	})
	list := opts
	if groupMissing {
		list = append(list, rules.group.display)
	}
	list = append(list, positionals...)
	// write_args unrolls each gathered requirement after what it requires.
	var used []string
	for _, id := range graph[gathered:] {
		used = append(used, rules.requires[id]...)
		used = append(used, id)
	}
	used = append(used, clapVisible(chain, s.present)...)
	for _, id := range missing {
		if id != group {
			used = append(used, id)
		}
	}
	return "error: the following required arguments were not provided:\n  " + strings.Join(list, "\n  ") +
		"\n\n" + clapSmartUsage(chain, used) + "\n"
}

// clapDisplayIndex orders rendered positionals by their operand index.
func clapDisplayIndex(chain []*commandSpec, display string) int {
	for index, operand := range chain[len(chain)-1].operands {
		if clapDisplay(chain, operand.name, true) == display {
			return index
		}
	}
	return len(chain[len(chain)-1].operands)
}
