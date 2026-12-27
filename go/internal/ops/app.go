package ops

import (
	"io"
	"os"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// Version is the tmt-ops version the release stamps.
var Version = "0.1.0-dev"

// usageExit is the status of invalid command syntax, as in Core.
const usageExit = 1

// SquadError is a squad or passed-through Core failure (core.rs). Core
// codes are never renamed. Message is the whole text --json reports; human
// output shows it as error:, or error: plus hint: when it names a next step.
type SquadError struct {
	Code    string
	Message string
	// Cancelled: the caller's cancellation interrupted this Core call.
	Cancelled bool
	Signalled *bool
	// Current is a transaction conflict snapshot from the metadata API.
	Current any
	// Agent is what a refused identity.remove names.
	Agent any
	// Programs are what runs in the member's shell. With Seen a
	// delete would end them; without it their terminal does not answer.
	Programs []string
	// Seen goes back with the person's yes about Programs.
	Seen any
	// Request is a request Core accepted before failing; never resent.
	Request string
	// Suggestion is what Core advises next, "" for nothing.
	Suggestion string
	// Fix is the command that Core names for a person's terminal.
	Fix    string
	hintAt [2]int
	hinted bool
}

func (e *SquadError) Error() string { return e.Message + " (" + e.Code + ")" }

func newError(code, message string) *SquadError {
	return &SquadError{Code: code, Message: message}
}

// hintedError joins what failed and the next step as --json reports them.
func hintedError(code, what, separator, hint string) *SquadError {
	return &SquadError{Code: code, Message: what + separator + hint,
		hintAt: [2]int{len(what), len(what) + len(separator)}, hinted: true}
}

// advised is the message with what Core advises after it.
func (e *SquadError) advised() string {
	if e.Suggestion == "" {
		return e.Message
	}
	message := strings.TrimSpace(e.Message)
	if !strings.HasSuffix(message, ".") {
		message += "."
	}
	return message + " " + e.Suggestion
}

func (e *SquadError) human() (string, string) {
	if e.hinted {
		return e.Message[:e.hintAt[0]], e.Message[e.hintAt[1]:]
	}
	return e.Message, ""
}

func (e *SquadError) document() *Object {
	inner := Obj("code", e.Code, "message", e.Message)
	if e.Signalled != nil {
		inner.Set("signalled", *e.Signalled)
	}
	return Obj("error", inner)
}

// Streams are the process's standard streams.
type Streams struct {
	Stdin          *os.File
	Stdout, Stderr *os.File
}

type app struct {
	streams Streams
	json    bool
	// run.Main supplies both handlers. Parser-only tests may omit them.
	clock Clock
	ui    UI
	// argv is the command line, program first, which a board reload runs again.
	argv []string
}

// UI runs the interactive board on the process terminal and returns the
// exit status.
type UI func(core *Core, options BoardOptions, streams Streams) (int, *SquadError)

// Main runs tmt ops with argv (program name first) and returns the exit
// status; clock and ui own the concurrent clock commands and the board.
func Main(argv []string, streams Streams, clock Clock, ui UI) int {
	a := &app{streams: streams, json: slices.Contains(argv[1:], "--json"), clock: clock, ui: ui, argv: argv}
	routed := bareIsList(argv)
	bare := len(routed) != len(argv)
	root := Grammar(Version)
	if page, err := a.request(root, routed[1:]); page != nil || err != nil {
		if err != nil {
			return a.usageFailure(err)
		}
		return a.printHelp(page)
	}
	matches, perr := root.Parse(routed[1:])
	if perr != nil {
		switch perr.Kind {
		case ErrDisplayHelp:
			return a.printHelp(perr.Command)
		case ErrDisplayVersion:
			if a.json {
				return a.jsonUnsupported()
			}
			_, err := io.WriteString(streams.Stdout, root.Spec.Name+" "+Version+"\n")
			return exitOf(err, 0)
		}
		return a.usageFailure(perr)
	}
	if matches.Sub == nil {
		return a.printHelp(root)
	}
	command, sub := matches.Sub.Command.Spec.Name, matches.Sub
	if command == "squad" {
		sub = sub.Sub
		command = sub.Command.Spec.Name
	}
	if command == "__complete" {
		return a.printLines(complete(root, sub.Values("words")))
	}
	if command == "skill" {
		return a.showSkill(sub.Sub)
	}
	if command == "playbook" {
		return a.runPlaybook(sub.Sub)
	}
	switch command {
	case "init", "me", "add", "set", "lead", "rm", "delete", "rename", "jump", "back", "open", "copy":
		return a.runMembership(command, sub)
	}
	if command == "checklist" {
		return a.runChecklist(sub)
	}
	if command == "digest" {
		return a.runDigest(sub)
	}
	if command == "cron" {
		return a.runCron(sub)
	}
	if command == "config" {
		return a.runConfig(sub)
	}
	if command == "theme" {
		return a.runTheme(sub)
	}
	if command == "view" {
		return a.runView(sub)
	}
	if command == "hotkeys" {
		return a.runHotkeys(sub.Sub)
	}
	if command == "layout" {
		return a.runLayout(sub)
	}
	if command == "rankings" {
		return a.runRankings()
	}
	if command == "ls" {
		return a.runLs(sub, bare)
	}
	if command == "ui" {
		return a.runUI(sub)
	}
	if command == "limits" {
		// One local cache file: no Core, config or storage discovery.
		document := limitsHistory(cacheDirectory("limits"))
		if a.json {
			return a.printDocument(document, 0)
		}
		_, err := io.WriteString(streams.Stdout, limitsText(document, clistyle.OutputTerminal(streams.Stdout, false, nil)))
		return exitOf(err, 0)
	}
	return missingHandler(streams, command)
}

func exitOf(err error, status int) int {
	if err != nil {
		return 1
	}
	return status
}

func missingHandler(streams Streams, what string) int {
	_ = clistyle.WriteError(streams.Stderr, clistyle.DiagnosticTerminal(streams.Stderr, nil),
		"tmt ops "+what+" has no command handler", "")
	return 1
}

// bareIsList routes `squad` (or `sq`) with nothing but --json to `squad ls`.
func bareIsList(argv []string) []string {
	index := -1
	for i, word := range argv[1:] {
		if word != "--json" {
			index = i + 1
			break
		}
	}
	if index < 0 || argv[index] != "squad" && argv[index] != "sq" {
		return argv
	}
	for _, word := range argv[index+1:] {
		if word != "--json" {
			return argv
		}
	}
	routed := append([]string{}, argv[:index+1]...)
	routed = append(routed, "ls")
	return append(routed, argv[index+1:]...)
}

// rootHelpWords keeps the squad node's `help <command>` route.
func rootHelpWords(words []string) []string {
	if len(words) >= 2 && (words[0] == "squad" || words[0] == "sq") && words[1] == "help" {
		words = append([]string{}, words...)
		words[0], words[1] = words[1], words[0]
	}
	return words
}

// request resolves tmt-cli-style's `help [command...]` route.
func (a *app) request(root *Command, argv []string) (*Command, *ClapError) {
	var words []string
	for _, word := range argv {
		if word != "--json" {
			words = append(words, word)
		}
	}
	words = rootHelpWords(words)
	if len(words) == 0 || words[0] != "help" {
		return nil, nil
	}
	command := root
	for _, word := range words[1:] {
		var found *Command
		for _, child := range command.Subs {
			if !child.Hidden && (child.Spec.Name == word || slices.Contains(child.Aliases, word)) {
				found = child
				break
			}
		}
		if found == nil {
			p := parser{cmd: root}
			return nil, p.usageError("unrecognized subcommand '"+word+"'", nil, root.usage(nil, nil))
		}
		command = found
	}
	return command, nil
}

func (a *app) jsonUnsupported() int {
	return a.printDocument(newError("JSON_UNSUPPORTED", "This command does not support --json.").document(), 1)
}

// printHelp writes a help page, refusing it with --json.
func (a *app) printHelp(c *Command) int {
	if a.json {
		return a.jsonUnsupported()
	}
	term := clistyle.OutputTerminal(a.streams.Stdout, false, nil)
	plain := c.Help(clistyle.Terminal{})
	text := c.Help(clistyle.Terminal{Depth: term.Depth})
	if term.Width != nil {
		text = renderedHelp(text, plain, *term.Width)
	}
	_, err := io.WriteString(a.streams.Stdout, text)
	return exitOf(err, 0)
}

// usageFailure reports a parse failure: clap's text on stderr, or a
// USAGE_ERROR document with that text under --json.
func (a *app) usageFailure(err *ClapError) int {
	if a.json {
		return a.printDocument(newError("USAGE_ERROR", strings.TrimRight(err.Text, " \n")).document(), 1)
	}
	_, _ = io.WriteString(a.streams.Stderr, err.Text)
	return usageExit
}

// printDocument writes one JSON document and a newline.
func (a *app) printDocument(document any, status int) int {
	_, err := io.WriteString(a.streams.Stdout, Encode(document)+"\n")
	return exitOf(err, status)
}

func (a *app) printLines(lines []string) int {
	var b strings.Builder
	for _, line := range lines {
		b.WriteString(line + "\n")
	}
	_, err := io.WriteString(a.streams.Stdout, b.String())
	return exitOf(err, 0)
}

// complete is completion v1: literal candidates for the unfinished word.
func complete(root *Command, words []string) []string {
	if len(words) > 0 && words[0] == "--" {
		words = words[1:]
	}
	words = rootHelpWords(words)
	current, before := "", []string(nil)
	if len(words) > 0 {
		current, before = words[len(words)-1], words[:len(words)-1]
	}
	helping := len(before) > 0 && before[0] == "help"
	if helping {
		before = before[1:]
	}
	command := root
	for _, word := range before {
		if command = command.child(word); command == nil {
			return nil
		}
	}
	var candidates []string
	switch {
	case strings.HasPrefix(current, "-") && helping:
	case strings.HasPrefix(current, "-"):
		for _, arg := range command.Args {
			if arg.Long != "" && !command.inherited[arg.ID] {
				candidates = append(candidates, "--"+arg.Long)
			}
		}
		candidates = append(candidates, "--json")
	default:
		for _, sub := range command.Subs {
			if !sub.Hidden {
				candidates = append(candidates, sub.Spec.Name)
			}
		}
		if !helping && (len(before) == 0 || len(before) == 1 && (before[0] == "squad" || before[0] == "sq")) {
			candidates = append(candidates, "help")
		}
	}
	candidates = slices.DeleteFunc(candidates, func(c string) bool { return !strings.HasPrefix(c, current) })
	slices.Sort(candidates)
	return slices.Compact(candidates)
}

// renderedHelp is tmt-cli-style rendered_help: prose wraps at a known width
// of at least 40 cells; Usage, command lines and Examples stay intact.
func renderedHelp(text, plain string, width int) string {
	if width < 40 {
		return text
	}
	program := ""
	for _, line := range strings.Split(plain, "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimLeft(line, " "), "Usage: "); ok {
			program, _, _ = strings.Cut(rest, " ")
			break
		}
	}
	var out strings.Builder
	inExamples := false
	for _, line := range strings.SplitAfter(text, "\n") {
		if line == "" {
			continue
		}
		body := strings.TrimSuffix(line, "\n")
		visible := stripANSI(body)
		trimmed := strings.TrimLeft(visible, " \t")
		inExamples = inExamples || trimmed == "Examples:"
		isCommand := program != "" && (trimmed == program || strings.HasPrefix(trimmed, program) && len(trimmed) > len(program) && isSpace(trimmed[len(program)]))
		if inExamples || strings.HasPrefix(trimmed, "Usage:") || isCommand || clistyle.DisplayWidth(visible) <= width {
			out.WriteString(line)
			continue
		}
		wrapProse(body, width, &out)
		if strings.HasSuffix(line, "\n") {
			out.WriteByte('\n')
		}
	}
	return out.String()
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

func stripANSI(text string) string {
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] == 0x1b && i+1 < len(text) && text[i+1] == '[' {
			j := i + 2
			for j < len(text) && !(text[j] >= 0x40 && text[j] <= 0x7e) {
				j++
			}
			i = j
			continue
		}
		b.WriteByte(text[i])
	}
	return b.String()
}

// wrapProse keeps each word and its ANSI bytes and replaces only the
// whitespace at a wrap, hanging under a row's description column.
func wrapProse(line string, width int, out *strings.Builder) {
	visible := stripANSI(line)
	content := strings.TrimLeft(visible, " \t")
	leading := visible[:len(visible)-len(content)]
	indent := leading
	if gap := strings.Index(content, "  "); gap >= 0 {
		description := strings.TrimLeft(content[gap:], " \t")
		if description != "" {
			column := clistyle.DisplayWidth(visible[:len(visible)-len(description)])
			if width-column >= 20 {
				indent = strings.Repeat(" ", column)
			}
		}
	}
	column, hasWord, cursor := 0, false, 0
	for {
		offset := strings.IndexFunc(line[cursor:], func(r rune) bool { return !isSpace(byte(r)) || r > 0x7f })
		if offset < 0 {
			break
		}
		start := cursor + offset
		end := strings.IndexFunc(line[start:], func(r rune) bool { return r < 0x80 && isSpace(byte(r)) })
		if end < 0 {
			end = len(line)
		} else {
			end += start
		}
		word := line[start:end]
		wordWidth := clistyle.DisplayWidth(stripANSI(word))
		gap := line[cursor:start]
		if wordWidth > 0 && hasWord && column+clistyle.DisplayWidth(gap)+wordWidth > width {
			out.WriteString("\n" + indent)
			column = clistyle.DisplayWidth(indent)
		} else {
			out.WriteString(gap)
			column += clistyle.DisplayWidth(gap)
		}
		out.WriteString(word)
		column += wordWidth
		hasWord = hasWord || wordWidth > 0
		cursor = end
	}
	out.WriteString(line[cursor:])
}
