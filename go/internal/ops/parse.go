package ops

import (
	"slices"
	"strconv"
	"strings"
)

// The parser is a port of clap_builder 4.6.6 parser/parser.rs,
// parser/validator.rs and output/usage.rs, limited to the settings the tmt
// ops grammar uses. Usage errors render with error/format.rs RichFormatter
// as plain text: tmt-ops prints them unstyled when stderr is not a terminal
// and through --json, which is what Go matches.

// ErrorKind is the clap error kind a failure maps to.
type ErrorKind uint8

const (
	ErrUsage ErrorKind = iota
	ErrDisplayHelp
	ErrDisplayVersion
)

// ClapError is a parse failure or a help/version request.
type ClapError struct {
	Kind ErrorKind
	// Text is the rendered message; for help it is the page.
	Text string
	// Command is where help was requested.
	Command *Command
}

func (e *ClapError) Error() string { return e.Text }

// Matches is one command level's parsed arguments.
type Matches struct {
	Command *Command
	values  map[string][]string
	present map[string]bool
	Sub     *Matches
}

// Value returns an argument's single value, or "" when absent.
func (m *Matches) Value(id string) (string, bool) {
	values, ok := m.values[id]
	if !ok || len(values) == 0 {
		return "", false
	}
	return values[0], true
}

// Values returns every value of an argument.
func (m *Matches) Values(id string) []string { return m.values[id] }

// Flag reports a SetTrue argument.
func (m *Matches) Flag(id string) bool {
	value, _ := m.Value(id)
	return value == "true"
}

// Present reports an argument given on the command line.
func (m *Matches) Present(id string) bool { return m.present[id] }

type source uint8

const (
	sourceCommandLine source = iota
	sourceDefault
)

type matched struct {
	values []string
	source source
	group  bool
}

type pending struct {
	id    string
	ident identifier
	raw   []string
}

type identifier uint8

const (
	identShort identifier = iota + 1
	identLong
	identIndex
)

type matcher struct {
	order   []string
	args    map[string]*matched
	pending *pending
}

func newMatcher() *matcher { return &matcher{args: map[string]*matched{}} }

func (m *matcher) explicit(id string) bool {
	a, ok := m.args[id]
	return ok && a.source == sourceCommandLine
}

func (m *matcher) remove(id string) bool {
	if _, ok := m.args[id]; !ok {
		return false
	}
	delete(m.args, id)
	m.order = slices.DeleteFunc(m.order, func(other string) bool { return other == id })
	return true
}

func (m *matcher) start(c *Command, a *Arg, s source) {
	if _, ok := m.args[a.ID]; !ok {
		m.args[a.ID] = &matched{source: s}
		m.order = append(m.order, a.ID)
	} else if s == sourceCommandLine {
		m.args[a.ID].source = s
	}
	for _, g := range c.Groups {
		if slices.Contains(g.Args, a.ID) {
			if _, ok := m.args[g.ID]; !ok {
				m.args[g.ID] = &matched{source: s, group: true}
				m.order = append(m.order, g.ID)
			}
		}
	}
}

// explicitArgs lists explicitly given argument (not group) ids in order.
func (m *matcher) explicitIDs() []string {
	var ids []string
	for _, id := range m.order {
		if m.explicit(id) {
			ids = append(ids, id)
		}
	}
	return ids
}

type parseState struct {
	kind uint8 // 0 values done, 1 option, 2 positional
	id   string
}

type parser struct {
	cmd *Command
}

// Parse parses argv (without the program name) against the built grammar.
func (c *Command) Parse(argv []string) (*Matches, *ClapError) {
	return c.parseFrom(argv)
}

func (c *Command) parseFrom(argv []string) (*Matches, *ClapError) {
	p := parser{cmd: c}
	m := newMatcher()
	sub, rest, err := p.parse(m, argv)
	if err != nil {
		return nil, err
	}
	// clap parses the subcommand inside the parent's parse, before the
	// parent resolves its pending value, adds defaults and validates.
	var child *Matches
	if sub != nil {
		if child, err = sub.parseFrom(rest); err != nil {
			return nil, err
		}
	}
	if err := p.resolvePending(m); err != nil {
		return nil, err
	}
	for _, a := range c.Args {
		if a.Default != "" {
			if _, ok := m.args[a.ID]; !ok {
				m.start(c, a, sourceDefault)
				m.args[a.ID].values = []string{a.Default}
			}
		}
	}
	if err := p.validate(m, sub != nil); err != nil {
		return nil, err
	}
	matches := &Matches{Command: c, values: map[string][]string{}, present: map[string]bool{}, Sub: child}
	for id, a := range m.args {
		if !a.group {
			matches.values[id] = a.values
			matches.present[id] = a.source == sourceCommandLine
		}
	}
	return matches, nil
}

func (p *parser) positionals() []*Arg {
	var list []*Arg
	for _, a := range p.cmd.Args {
		if a.positional() {
			list = append(list, a)
		}
	}
	return list
}

func (p *parser) positionalAt(index int) *Arg {
	list := p.positionals()
	if index < 1 || index > len(list) {
		return nil
	}
	return list[index-1]
}

func (p *parser) long(name string) *Arg {
	for _, a := range p.cmd.Args {
		if a.Long == name {
			return a
		}
	}
	return nil
}

func (p *parser) short(c rune) *Arg {
	for _, a := range p.cmd.Args {
		if a.Short == c {
			return a
		}
	}
	return nil
}

func (p *parser) possibleSubcommand(word string, validArgFound bool) *Command {
	if p.cmd.ArgsConflictSubs && validArgFound {
		return nil
	}
	return p.cmd.child(word)
}

func isNegativeNumber(word string) bool {
	if !strings.HasPrefix(word, "-") || len(word) < 2 {
		return false
	}
	_, err := strconv.ParseFloat(word[1:], 64)
	return err == nil
}

// parse returns the subcommand to parse next and its arguments.
func (p *parser) parse(m *matcher, argv []string) (*Command, []string, *ClapError) {
	state := parseState{}
	posCounter := 1
	validArgFound := false
	trailing := false
	for i := 0; i < len(argv); i++ {
		word := argv[i]
		if !trailing {
			if state.kind == 0 {
				if sc := p.possibleSubcommand(word, validArgFound); sc != nil {
					if p.cmd.ArgsConflictSubs && validArgFound {
						return nil, nil, p.subcommandConflict(m, word)
					}
					return sc, argv[i+1:], nil
				}
			}
			hyphenState := state.kind != 0 && p.cmd.find(state.id).Hyphen
			switch {
			case word == "--":
				if hyphenState {
					break
				}
				trailing = true
				continue
			case strings.HasPrefix(word, "--"):
				name, value, hasValue := strings.Cut(word[2:], "=")
				result, err := p.parseLong(m, name, value, hasValue, state, posCounter, &validArgFound, argv[i+1:], trailing)
				if err != nil {
					return nil, nil, err
				}
				if result.kind != resultMaybeHyphen {
					state = result.state
					continue
				}
			case strings.HasPrefix(word, "-") && len(word) > 1:
				result, err := p.parseShort(m, word, state, posCounter, &validArgFound)
				if err != nil {
					return nil, nil, err
				}
				if result.kind == resultState {
					state = result.state
					continue
				}
			}
			if state.kind == 1 {
				m.pending.raw = append(m.pending.raw, word)
				state = parseState{}
				continue
			}
		}
		if a := p.positionalAt(posCounter); a != nil {
			if a.Trailing {
				trailing = true
			}
			if m.pending == nil || m.pending.id != a.ID || !a.Many {
				if err := p.resolvePending(m); err != nil {
					return nil, nil, err
				}
			}
			if m.pending == nil {
				m.pending = &pending{id: a.ID, ident: identIndex}
			}
			m.pending.raw = append(m.pending.raw, word)
			if !a.Many {
				posCounter++
				state = parseState{}
			} else {
				state = parseState{kind: 2, id: a.ID}
			}
			validArgFound = true
			continue
		}
		_ = p.resolvePending(m)
		return nil, nil, p.matchArgError(m, word, validArgFound, trailing)
	}
	return nil, nil, nil
}

const (
	resultState = iota
	resultMaybeHyphen
)

type parseResult struct {
	kind  int
	state parseState
}

func (p *parser) parseLong(m *matcher, name, value string, hasValue bool, state parseState, posCounter int, validArgFound *bool, remaining []string, trailing bool) (parseResult, *ClapError) {
	if state.kind != 0 && p.cmd.find(state.id).Hyphen {
		return parseResult{kind: resultMaybeHyphen}, nil
	}
	if a := p.long(name); a != nil {
		*validArgFound = true
		if a.takesValue() {
			return p.parseOptValue(m, identLong, value, hasValue, a)
		}
		if hasValue {
			used := []string{}
			for _, id := range m.order {
				if m.explicit(id) {
					if other := p.cmd.find(id); other != nil && !other.Hidden && !other.Required {
						used = append(used, id)
					}
				}
			}
			used = append(used, a.ID)
			_ = p.resolvePending(m)
			return parseResult{}, p.usageError("unexpected value '"+value+"' for '"+a.display()+"' found; no more were expected", nil, p.cmd.usage(used, nil))
		}
		state, err := p.react(m, identLong, a, nil)
		return parseResult{state: state}, err
	}
	if pos := p.positionalAt(posCounter); pos != nil && pos.Hyphen {
		return parseResult{kind: resultMaybeHyphen}, nil
	}
	_ = p.resolvePending(m)
	return parseResult{}, p.didYouMeanError(m, name, remaining, trailing)
}

func (p *parser) parseShort(m *matcher, word string, state parseState, posCounter int, validArgFound *bool) (parseResult, *ClapError) {
	if state.kind != 0 {
		current := p.cmd.find(state.id)
		if current.Hyphen || current.NegativeNumber && isNegativeNumber(word) {
			return parseResult{kind: resultMaybeHyphen}, nil
		}
	}
	if pos := p.positionalAt(posCounter); pos != nil {
		if pos.NegativeNumber && isNegativeNumber(word) {
			return parseResult{kind: resultMaybeHyphen}, nil
		}
		if pos.Hyphen {
			for _, c := range word[1:] {
				if p.short(c) == nil {
					return parseResult{kind: resultMaybeHyphen}, nil
				}
			}
		}
	}
	flags := []rune(word[1:])
	result := parseResult{kind: resultMaybeHyphen}
	for i, c := range flags {
		a := p.short(c)
		if a == nil {
			_ = p.resolvePending(m)
			return parseResult{}, p.unknownArgument("-"+string(c), "", !false && p.hasPositionals(), p.cmd.usage(nil, nil))
		}
		*validArgFound = true
		if !a.takesValue() {
			state, err := p.react(m, identShort, a, nil)
			if err != nil {
				return parseResult{}, err
			}
			result = parseResult{state: state}
			continue
		}
		rest := string(flags[i+1:])
		value, hasValue := rest, rest != ""
		if strings.HasPrefix(value, "=") {
			value = value[1:]
		}
		return p.parseOptValue(m, identShort, value, hasValue, a)
	}
	return result, nil
}

func (p *parser) parseOptValue(m *matcher, ident identifier, value string, hasValue bool, a *Arg) (parseResult, *ClapError) {
	if hasValue {
		state, err := p.react(m, ident, a, []string{value})
		return parseResult{state: state}, err
	}
	if err := p.resolvePending(m); err != nil {
		return parseResult{}, err
	}
	m.pending = &pending{id: a.ID, ident: ident}
	return parseResult{state: parseState{kind: 1, id: a.ID}}, nil
}

func (p *parser) resolvePending(m *matcher) *ClapError {
	if m.pending == nil {
		return nil
	}
	pending := m.pending
	m.pending = nil
	_, err := p.react(m, pending.ident, p.cmd.find(pending.id), pending.raw)
	return err
}

func (p *parser) react(m *matcher, ident identifier, a *Arg, raw []string) (parseState, *ClapError) {
	if err := p.resolvePending(m); err != nil {
		return parseState{}, err
	}
	if a.takesValue() && len(raw) == 0 {
		return parseState{}, p.valueError(a, "", "a value is required for '"+a.display()+"' but none was supplied")
	}
	switch a.Action {
	case ActionHelp:
		return parseState{}, &ClapError{Kind: ErrDisplayHelp, Command: p.cmd}
	case ActionVersion:
		return parseState{}, &ClapError{Kind: ErrDisplayVersion, Command: p.cmd}
	case ActionSetTrue:
		if len(raw) == 0 {
			raw = []string{"true"}
		}
		fallthrough
	case ActionSet:
		if a.Action == ActionSet && a.positional() && a.Many {
			break
		}
		if m.remove(a.ID) {
			return parseState{}, p.usageError("the argument '"+a.display()+"' cannot be used multiple times", nil, p.cmd.usage(nil, nil))
		}
	}
	m.start(p.cmd, a, sourceCommandLine)
	for _, value := range raw {
		if err := p.parseValue(a, value); err != nil {
			return parseState{}, err
		}
		m.args[a.ID].values = append(m.args[a.ID].values, value)
	}
	return parseState{}, nil
}

func (p *parser) parseValue(a *Arg, value string) *ClapError {
	if len(a.Choices) > 0 && !slices.Contains(a.Choices, value) {
		text := "invalid value '" + value + "' for '" + a.display() + "'"
		text += "\n  [possible values: " + strings.Join(a.Choices, ", ") + "]"
		if suggestion := didYouMean(value, a.Choices); len(suggestion) > 0 {
			text += "\n\n  tip: a similar value exists: '" + suggestion[len(suggestion)-1] + "'"
		}
		return p.usageError(text, nil, "")
	}
	if a.Parse != nil {
		if err := a.Parse(value); err != nil {
			return p.usageError("invalid value '"+value+"' for '"+a.display()+"': "+err.Error(), nil, "")
		}
	}
	return nil
}

func (p *parser) valueError(a *Arg, _ string, text string) *ClapError {
	if len(a.Choices) > 0 {
		text += "\n  [possible values: " + strings.Join(a.Choices, ", ") + "]"
	}
	return p.usageError(text, nil, "")
}

func (p *parser) hasPositionals() bool { return len(p.positionals()) > 0 }

func (p *parser) matchArgError(m *matcher, word string, validArgFound, trailing bool) *ClapError {
	if trailing && p.possibleSubcommand(word, validArgFound) != nil {
		return p.usageError("unexpected argument '"+word+"' found\n\n  tip: subcommand '"+word+"' exists; to use it, remove the '--' before it", nil, p.cmd.usage(nil, nil))
	}
	suggestedTrailing := !trailing && p.hasPositionals() && strings.HasPrefix(word, "-")
	if len(p.cmd.Subs) > 0 {
		if p.cmd.ArgsConflictSubs && validArgFound {
			return p.subcommandConflict(m, word)
		}
		if candidates := didYouMean(word, p.cmd.allSubcommandNames()); len(candidates) > 0 {
			text := "unrecognized subcommand '" + word + "'\n\n" + similar("subcommand", candidates)
			if suggestedTrailing {
				text += "\n  tip: to pass '" + word + "' as a value, use '" + p.cmd.BinName + " -- " + word + "'"
			}
			return p.usageError(text, nil, p.cmd.usage(nil, nil))
		}
		if !p.hasPositionals() {
			return p.usageError("unrecognized subcommand '"+word+"'", nil, p.cmd.usage(nil, nil))
		}
	}
	return p.unknownArgument(word, "", suggestedTrailing, p.cmd.usage(nil, nil))
}

func similar(context string, candidates []string) string {
	quoted := make([]string, len(candidates))
	for i, candidate := range candidates {
		quoted[i] = "'" + candidate + "'"
	}
	if len(candidates) == 1 {
		return "  tip: a similar " + context + " exists: " + quoted[0]
	}
	return "  tip: some similar " + context + "s exist: " + strings.Join(quoted, ", ")
}

func (p *parser) subcommandConflict(m *matcher, word string) *ClapError {
	text := "the subcommand '" + word + "' cannot be used with:"
	for _, id := range m.order {
		if a := p.cmd.find(id); a != nil {
			text += "\n  " + a.display()
		}
	}
	return p.usageError(text, nil, p.cmd.usage(nil, nil))
}

func (p *parser) unknownArgument(arg, suggestedArg string, suggestedTrailing bool, usage string) *ClapError {
	text := "unexpected argument '" + arg + "' found"
	if suggestedArg != "" {
		text += "\n\n  tip: a similar argument exists: '" + suggestedArg + "'"
	}
	if suggestedTrailing {
		if suggestedArg == "" {
			text += "\n"
		}
		text += "\n  tip: to pass '" + arg + "' as a value, use '-- " + arg + "'"
	}
	return p.usageError(text, nil, usage)
}

func (p *parser) didYouMeanError(m *matcher, name string, remaining []string, trailing bool) *ClapError {
	var longs []string
	for _, a := range p.cmd.Args {
		if a.Long != "" {
			longs = append(longs, a.Long)
		}
	}
	suggestion := ""
	subcommandHint := ""
	if candidates := didYouMean(name, longs); len(candidates) > 0 {
		suggestion = candidates[len(candidates)-1]
		if a := p.long(suggestion); a != nil {
			m.start(p.cmd, a, sourceCommandLine)
		}
	} else {
		best := -1
		for _, sub := range p.cmd.Subs {
			var subLongs []string
			for _, a := range sub.Args {
				if a.Long != "" {
					subLongs = append(subLongs, a.Long)
				}
			}
			candidates := didYouMean(name, subLongs)
			position := slices.Index(remaining, sub.Spec.Name)
			if len(candidates) == 0 || position < 0 {
				continue
			}
			if best < 0 || position < best {
				best = position
				subcommandHint = "'" + sub.Spec.Name + " --" + candidates[len(candidates)-1] + "' exists"
			}
		}
	}
	var used []string
	for _, id := range m.order {
		if a := p.cmd.find(id); a != nil && m.explicit(id) && !a.Hidden {
			used = append(used, id)
		}
	}
	anyTrailing := false
	for _, a := range p.positionals() {
		anyTrailing = anyTrailing || a.Trailing
	}
	suggestedTrailing := (suggestion == "" && subcommandHint == "" || anyTrailing) && !trailing && p.hasPositionals()
	arg := "--" + name
	text := "unexpected argument '" + arg + "' found"
	var tips []string
	if suggestedTrailing {
		tips = append(tips, "to pass '"+arg+"' as a value, use '-- "+arg+"'")
	}
	if subcommandHint != "" {
		tips = append(tips, subcommandHint)
	}
	if suggestion != "" {
		text += "\n\n  tip: a similar argument exists: '--" + suggestion + "'"
	}
	if len(tips) > 0 {
		if suggestion == "" {
			text += "\n"
		}
		for _, tip := range tips {
			text += "\n  tip: " + tip
		}
	}
	return p.usageError(text, nil, p.cmd.usage(used, p.cmd.requiredGraph()))
}

func (p *parser) usageError(message string, _ []string, usage string) *ClapError {
	text := "error: " + message
	if usage != "" {
		text += "\n\n" + usage
	}
	text += "\n\nFor more information, try '--help'.\n"
	return &ClapError{Kind: ErrUsage, Text: text, Command: p.cmd}
}

func (c *Command) allSubcommandNames() []string {
	var names []string
	for _, s := range c.Subs {
		if s.Hidden {
			continue
		}
		names = append(names, s.Spec.Name)
		names = append(names, s.Aliases...)
	}
	return names
}

// display is clap's Display for an argument: "--long <VALUE>", "<pos>",
// "[pos]" and "..." for several values.
func (a *Arg) display() string {
	if a.positional() {
		return a.positionalLabel()
	}
	name := "--" + a.Long
	if a.Long == "" {
		name = "-" + string(a.Short)
	}
	if a.takesValue() {
		name += " <" + a.valueName() + ">"
	}
	return name
}

// stylized is Arg::stylized(Some(required)) without styles.
func (a *Arg) stylized(required bool) string {
	if !a.positional() {
		return a.display()
	}
	label := "[" + a.valueName() + "]"
	if required {
		label = "<" + a.valueName() + ">"
	}
	if a.Many {
		label += "..."
	}
	return label
}

// requiredGraph lists required arguments, then required groups.
func (c *Command) requiredGraph() []string {
	var ids []string
	for _, a := range c.Args {
		if a.Required {
			ids = append(ids, a.ID)
		}
	}
	for _, g := range c.Groups {
		if g.Required {
			ids = append(ids, g.ID)
		}
	}
	return ids
}

func (c *Command) findGroup(id string) *Group {
	for i := range c.Groups {
		if c.Groups[i].ID == id {
			return &c.Groups[i]
		}
	}
	return nil
}

func (c *Command) formatGroup(id string) string {
	var parts []string
	for _, member := range c.findGroup(id).Args {
		if a := c.find(member); a != nil {
			if a.positional() {
				parts = append(parts, a.valueName())
			} else {
				parts = append(parts, a.display())
			}
		}
	}
	return "<" + strings.Join(parts, "|") + ">"
}

// unrollRequires adds what each required argument requires (clap's
// unroll_arg_requires, IsPresent predicates only).
func (c *Command) unrollRequires(id string) []string {
	var out []string
	seen := map[string]bool{id: true}
	stack := []string{id}
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		a := c.find(current)
		if a == nil {
			continue
		}
		for _, req := range a.Requires {
			if !seen[req] {
				seen[req] = true
				out = append(out, req)
				stack = append(stack, req)
			}
		}
	}
	return out
}

// usage is clap's create_usage_with_title: the help usage when nothing was
// used, otherwise the smart usage of the required and used arguments.
func (c *Command) usage(used []string, required []string) string {
	if required == nil {
		required = c.requiredGraph()
	}
	text := "Usage: " + c.BinName + " "
	if len(used) == 0 {
		if c.needsOptionsTag() {
			text += "[OPTIONS] "
		}
		text += c.writeArgs(required, nil, false)
		if sub := c.subcommandUsage(); strings.HasPrefix(sub, "\n") {
			text = strings.TrimRight(text, " ") + sub
		} else {
			text += sub
		}
	} else {
		text += c.writeArgs(required, used, false)
		if c.SubRequired {
			text += "<COMMAND>"
		}
	}
	return strings.TrimRight(text, " ")
}

func (c *Command) subcommandUsage() string {
	if len(c.visibleSubs()) == 0 {
		return ""
	}
	switch {
	case c.SubNegatesReqs || c.ArgsConflictSubs:
		return "\n       " + c.BinName + " <COMMAND>"
	case c.SubRequired:
		return "<COMMAND>"
	}
	return "[COMMAND]"
}

func addUnique(list []string, item string) []string {
	if slices.Contains(list, item) {
		return list
	}
	return append(list, item)
}

// writeArgs is clap's Usage::write_args.
func (c *Command) writeArgs(required, incls []string, forceOptional bool) string {
	var unrolled []string
	for _, id := range required {
		unrolled = append(unrolled, c.unrollRequires(id)...)
		unrolled = append(unrolled, id)
	}
	all := append(append([]string{}, unrolled...), incls...)
	var groups []string
	groupMembers := map[string]bool{}
	for _, id := range all {
		if g := c.findGroup(id); g != nil {
			groups = addUnique(groups, c.formatGroup(id))
			for _, member := range g.Args {
				groupMembers[member] = true
			}
		}
	}
	var opts []string
	positionals := map[int]string{}
	index := c.positionalIndex()
	for _, id := range all {
		a := c.find(id)
		if a == nil || groupMembers[id] {
			continue
		}
		styled := a.stylized(!forceOptional)
		if a.positional() {
			positionals[index[id]] = styled
		} else {
			opts = addUnique(opts, styled)
		}
	}
	for _, a := range c.Args {
		if !a.positional() || a.Hidden || groupMembers[a.ID] {
			continue
		}
		if _, ok := positionals[index[a.ID]]; !ok {
			positionals[index[a.ID]] = a.stylized(false)
		}
	}
	var b strings.Builder
	if !forceOptional {
		for _, opt := range opts {
			b.WriteString(opt + " ")
		}
		for _, g := range groups {
			b.WriteString(g + " ")
		}
	}
	for i := 1; i <= len(index); i++ {
		if styled, ok := positionals[i]; ok {
			b.WriteString(styled + " ")
		}
	}
	return b.String()
}

func (c *Command) positionalIndex() map[string]int {
	index := map[string]int{}
	n := 0
	for _, a := range c.Args {
		if a.positional() {
			n++
			index[a.ID] = n
		}
	}
	return index
}

// getRequiredUsageFrom is clap's Usage::get_required_usage_from.
func (c *Command) getRequiredUsageFrom(required, incls []string, m *matcher) []string {
	var unrolled []string
	for _, id := range required {
		unrolled = append(unrolled, c.unrollRequires(id)...)
		unrolled = append(unrolled, id)
	}
	all := append(append([]string{}, unrolled...), incls...)
	var groups []string
	groupMembers := map[string]bool{}
	for _, id := range all {
		if g := c.findGroup(id); g != nil {
			present := false
			for _, member := range g.Args {
				present = present || m != nil && m.explicit(member)
			}
			if present {
				continue
			}
			groups = addUnique(groups, c.formatGroup(id))
			for _, member := range g.Args {
				groupMembers[member] = true
			}
		}
	}
	var opts []string
	positionals := map[int]string{}
	index := c.positionalIndex()
	for _, id := range all {
		a := c.find(id)
		if a == nil || groupMembers[id] || m != nil && m.explicit(id) {
			continue
		}
		if a.positional() {
			positionals[index[id]] = a.stylized(true)
		} else {
			opts = addUnique(opts, a.stylized(true))
		}
	}
	out := append(opts, groups...)
	for i := 1; i <= len(index); i++ {
		if styled, ok := positionals[i]; ok {
			out = append(out, styled)
		}
	}
	return out
}

func (c *Command) groupsFor(id string) []*Group {
	var groups []*Group
	for i := range c.Groups {
		if slices.Contains(c.Groups[i].Args, id) {
			groups = append(groups, &c.Groups[i])
		}
	}
	return groups
}

// directConflicts is gather_arg_direct_conflicts.
func (c *Command) directConflicts(id string) []string {
	a := c.find(id)
	if a == nil {
		return nil
	}
	conflicts := append([]string{}, a.Conflicts...)
	for _, g := range c.groupsFor(id) {
		if !g.Multiple {
			for _, member := range g.Args {
				if member != id {
					conflicts = append(conflicts, member)
				}
			}
		}
	}
	return conflicts
}

func (p *parser) gatherConflicts(m *matcher, id string) []string {
	own := p.cmd.directConflicts(id)
	var conflicts []string
	for _, other := range m.order {
		if !m.explicit(other) || other == id {
			continue
		}
		if slices.Contains(own, other) {
			conflicts = append(conflicts, other)
		}
		if slices.Contains(p.cmd.directConflicts(other), id) {
			conflicts = append(conflicts, other)
		}
	}
	return conflicts
}

func (p *parser) validate(m *matcher, hasSub bool) *ClapError {
	c := p.cmd
	required := c.requiredGraph()
	if !hasSub && c.SubRequired {
		text := "'" + c.BinName + "' requires a subcommand but one was not provided"
		text += "\n  [subcommands: " + strings.Join(c.allSubcommandNames(), ", ") + "]"
		return p.usageError(text, nil, c.usage(nil, required))
	}
	for _, id := range m.order {
		if !m.explicit(id) || c.find(id) == nil {
			continue
		}
		conflicts := p.gatherConflicts(m, id)
		if len(conflicts) == 0 {
			continue
		}
		var ids []string
		for _, conflict := range conflicts {
			if g := c.findGroup(conflict); g != nil {
				for _, member := range g.Args {
					ids = addUnique(ids, member)
				}
			} else {
				ids = addUnique(ids, conflict)
			}
		}
		text := "the argument '" + c.find(id).display() + "' cannot be used with"
		if len(ids) == 1 {
			text += " '" + c.find(ids[0]).display() + "'"
		} else {
			text += ":"
			for _, conflict := range ids {
				text += "\n  " + c.find(conflict).display()
			}
		}
		var usedFiltered []string
		for _, other := range m.order {
			if a := c.find(other); a != nil && m.explicit(other) && !a.Hidden && !slices.Contains(ids, other) {
				usedFiltered = append(usedFiltered, other)
			}
		}
		var usageIDs []string
		for _, other := range usedFiltered {
			for _, req := range c.find(other).Requires {
				if !slices.Contains(usedFiltered, req) && !slices.Contains(ids, req) {
					usageIDs = append(usageIDs, req)
				}
			}
		}
		usageIDs = append(usageIDs, usedFiltered...)
		return p.usageError(text, nil, c.usage(usageIDs, required))
	}
	if c.SubNegatesReqs && hasSub {
		return nil
	}
	// gather_requires
	for _, id := range m.order {
		if !m.explicit(id) {
			continue
		}
		if c.find(id) != nil {
			for _, req := range c.unrollRequires(id) {
				required = addUnique(required, req)
			}
		}
	}
	var missing []string
	highest := 0
	index := c.positionalIndex()
	for _, id := range required {
		if m.explicit(id) {
			continue
		}
		if a := c.find(id); a != nil {
			if len(p.gatherConflicts(m, id)) > 0 {
				continue
			}
			conflicted := false
			for _, g := range c.groupsFor(id) {
				conflicted = conflicted || len(p.gatherConflicts(m, g.ID)) > 0
			}
			if conflicted {
				continue
			}
			missing = append(missing, id)
			highest = max(highest, index[id])
		} else if g := c.findGroup(id); g != nil {
			present := false
			for _, member := range g.Args {
				present = present || m.explicit(member)
			}
			if !present {
				missing = append(missing, id)
			}
		}
	}
	for _, a := range c.Args {
		if m.explicit(a.ID) {
			continue
		}
		need := false
		if a.RequiredIfEq[0] != "" {
			if values := m.args[a.RequiredIfEq[0]]; values != nil && values.source == sourceCommandLine && slices.Contains(values.values, a.RequiredIfEq[1]) {
				need = true
			}
		}
		if len(a.RequiredUnless) > 0 {
			any := false
			for _, other := range a.RequiredUnless {
				any = any || m.explicit(other)
			}
			need = need || !any
		}
		if need {
			missing = append(missing, a.ID)
			highest = max(highest, index[a.ID])
		}
	}
	for _, a := range c.Args {
		if a.positional() && !m.explicit(a.ID) && index[a.ID] < highest {
			missing = append(missing, a.ID)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	text := "the following required arguments were not provided:"
	for _, line := range c.getRequiredUsageFrom(required, missing, m) {
		text += "\n  " + line
	}
	var used []string
	for _, id := range m.order {
		if a := c.find(id); a != nil && m.explicit(id) && !a.Hidden {
			used = append(used, id)
		}
	}
	used = append(used, missing...)
	return p.usageError(text, nil, c.usage(used, required))
}

// didYouMean is clap's suggestions::did_you_mean: candidates whose Jaro
// similarity exceeds 0.7, least similar first.
func didYouMean(value string, candidates []string) []string {
	type scored struct {
		score float64
		name  string
	}
	var list []scored
	for _, candidate := range candidates {
		score := jaro(value, candidate)
		if score > 0.7 {
			pos := 0
			for pos < len(list) && !(list[pos].score > score) {
				pos++
			}
			list = slices.Insert(list, pos, scored{score, candidate})
		}
	}
	names := make([]string, len(list))
	for i, item := range list {
		names[i] = item.name
	}
	return names
}

// jaro is strsim::jaro over Unicode scalar values.
func jaro(a, b string) float64 {
	x, y := []rune(a), []rune(b)
	if len(x) == 0 && len(y) == 0 {
		return 1
	}
	if len(x) == 0 || len(y) == 0 {
		return 0
	}
	window := max(len(x), len(y))/2 - 1
	if window < 0 {
		window = 0
	}
	flagged := make([]bool, len(y))
	var matchesX []rune
	for i, cx := range x {
		lo := max(0, i-window)
		hi := min(len(y)-1, i+window)
		for j := lo; j <= hi && j < len(y); j++ {
			if !flagged[j] && cx == y[j] {
				flagged[j] = true
				matchesX = append(matchesX, cx)
				break
			}
		}
	}
	if len(matchesX) == 0 {
		return 0
	}
	transpositions := 0
	k := 0
	for j, cy := range y {
		if flagged[j] {
			if cy != matchesX[k] {
				transpositions++
			}
			k++
		}
	}
	m := float64(len(matchesX))
	return (m/float64(len(x)) + m/float64(len(y)) + (m-float64(transpositions)/2)/m) / 3
}
