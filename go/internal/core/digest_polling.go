package core

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"slices"
	"strconv"
	"strings"
)

// The polling matcher reads only the shell structure it needs. Anything it does
// not understand is a miss: a false match costs more than a missed wait.

// settleSeconds separates a short pause before one check from waiting on it.
const settleSeconds = 60

type shellWord struct {
	text string
	// plain marks a word without quotes or escapes; only it can be a keyword.
	plain bool
	// subs holds the command substitutions inside the word, unparsed.
	subs []string
}

type shellCommand struct {
	words []shellWord
	// next is the operator that ends the command: ";", "&&", "||", "|" or "&".
	next string
}

type shellLexer struct {
	src      string
	at       int
	commands []shellCommand
	words    []shellWord
	// word takes its text from buf when it ends.
	word   shellWord
	buf    strings.Builder
	inWord bool
	// redirected drops the next word: it names a redirection target.
	redirected bool
	heredocs   []string
}

func (l *shellLexer) add(text string) {
	if !l.inWord {
		l.word, l.inWord = shellWord{plain: true}, true
		l.buf.Reset()
	}
	l.buf.WriteString(text)
}

func (l *shellLexer) endWord() {
	if l.inWord && !l.redirected {
		l.word.text = l.buf.String()
		l.words = append(l.words, l.word)
	}
	if l.inWord {
		l.redirected = false
	}
	l.inWord = false
}

func (l *shellLexer) endCommand(operator string) {
	l.endWord()
	if len(l.words) > 0 {
		l.commands = append(l.commands, shellCommand{l.words, operator})
		l.words = nil
	}
}

// substitution consumes "$(…)" or a backquoted command starting at l.at.
func (l *shellLexer) substitution() bool {
	start := l.at
	if l.src[l.at] == '`' {
		end := strings.IndexByte(l.src[l.at+1:], '`')
		if end < 0 {
			return false
		}
		l.at += end + 2
		l.add(l.src[start:l.at])
		l.word.subs = append(l.word.subs, l.src[start+1:l.at-1])
		return true
	}
	depth, quote := 0, byte(0)
	for l.at++; l.at < len(l.src); l.at++ {
		switch c := l.src[l.at]; {
		case c == '\\' && quote != '\'':
			l.at++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			depth--
			if depth == 0 {
				l.at++
				body := l.src[start+2 : l.at-1]
				l.add(l.src[start:l.at])
				l.word.subs = append(l.word.subs, body)
				// A heredoc inside would need its own quoting rules.
				return !strings.Contains(body, "<<")
			}
		}
	}
	return false
}

func (l *shellLexer) doubleQuoted() bool {
	l.add("")
	l.word.plain = false
	for l.at++; l.at < len(l.src); {
		switch c := l.src[l.at]; {
		case c == '"':
			l.at++
			return true
		case c == '\\' && l.at+1 < len(l.src):
			l.add(l.src[l.at+1 : l.at+2])
			l.at += 2
		case c == '`' || c == '$' && strings.HasPrefix(l.src[l.at:], "$("):
			if !l.substitution() {
				return false
			}
		default:
			l.add(l.src[l.at : l.at+1])
			l.at++
		}
	}
	return false
}

// skipHeredocs consumes the bodies that start after the current line.
func (l *shellLexer) skipHeredocs() bool {
	for _, end := range l.heredocs {
		for {
			if l.at >= len(l.src) {
				return false
			}
			line, _, _ := strings.Cut(l.src[l.at:], "\n")
			l.at += len(line) + 1
			if strings.TrimLeft(line, "\t") == end {
				break
			}
		}
	}
	l.heredocs = nil
	return true
}

func (l *shellLexer) redirect() bool {
	// A leading file descriptor belongs to the operator.
	if l.inWord && l.word.plain && strings.Trim(l.buf.String(), "0123456789") == "" {
		l.inWord = false
	}
	l.endWord()
	rest := l.src[l.at:]
	if strings.HasPrefix(rest, "<<") && !strings.HasPrefix(rest, "<<<") {
		l.at += 2
		if l.at < len(l.src) && l.src[l.at] == '-' {
			l.at++
		}
		line, _, _ := strings.Cut(l.src[l.at:], "\n")
		trimmed := strings.TrimLeft(line, " \t")
		end := trimmed
		if i := strings.IndexAny(end, " \t;|&<>"); i >= 0 {
			end = end[:i]
		}
		l.at += len(line) - len(trimmed) + len(end)
		end = strings.NewReplacer(`'`, "", `"`, "", `\`, "").Replace(end)
		l.heredocs = append(l.heredocs, end)
		return end != ""
	}
	for l.at < len(l.src) && strings.IndexByte("<>&|", l.src[l.at]) >= 0 {
		l.at++
	}
	l.redirected = true
	return true
}

// parseShell splits a command line into simple commands. Subshells, functions
// and unterminated input are refused.
func parseShell(src string) ([]shellCommand, bool) {
	l := &shellLexer{src: strings.ReplaceAll(src, "\\\n", "")}
	for l.at < len(l.src) {
		c, rest := l.src[l.at], l.src[l.at:]
		ok := true
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			l.endWord()
			l.at++
		case c == '#' && !l.inWord:
			line, _, _ := strings.Cut(rest, "\n")
			l.at += len(line)
		case c == '\n':
			l.endCommand(";")
			l.at++
			ok = l.skipHeredocs()
		case strings.HasPrefix(rest, "&&") || strings.HasPrefix(rest, "||"):
			l.endCommand(rest[:2])
			l.at += 2
		case strings.HasPrefix(rest, "&>"):
			ok = l.redirect()
		case c == ';' || c == '&' || c == '|':
			l.endCommand(string(c))
			l.at++
		case c == '<' || c == '>':
			ok = l.redirect()
		case c == '(' || c == ')':
			ok = false
		case c == '\'':
			end := strings.IndexByte(rest[1:], '\'')
			if ok = end >= 0; ok {
				l.add(rest[1 : end+1])
				l.word.plain = false
				l.at += end + 2
			}
		case c == '"':
			ok = l.doubleQuoted()
		case c == '\\' && len(rest) > 1:
			l.add(rest[1:2])
			l.word.plain = false
			l.at += 2
		case c == '`' || strings.HasPrefix(rest, "$("):
			ok = l.substitution()
		default:
			l.add(rest[:1])
			l.at++
		}
		if !ok {
			return nil, false
		}
	}
	l.endCommand(";")
	return l.commands, len(l.heredocs) == 0
}

// argv drops the leading assignments of a simple command.
func argv(words []shellWord) []string {
	for len(words) > 0 {
		name, _, assigned := strings.Cut(words[0].text, "=")
		if !assigned || name == "" || strings.ContainsAny(name, " -/$") {
			break
		}
		words = words[1:]
	}
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = w.text
	}
	return out
}

func ghCommand(args []string, group string, verbs ...string) bool {
	return len(args) >= 3 && args[0] == "gh" && args[1] == group && slices.Contains(verbs, args[2]) &&
		!slices.Contains(args, "--help") && !slices.Contains(args, "-h")
}

func isStatusRead(args []string) bool {
	return ghCommand(args, "run", "view", "list") || ghCommand(args, "pr", "checks", "view")
}

func isWatch(args []string) bool {
	if slices.Contains(args, "--") {
		return false
	}
	return ghCommand(args, "run", "watch") || ghCommand(args, "pr", "checks") && slices.Contains(args, "--watch")
}

// reads also looks into substitutions, as in [ "$(gh pr view …)" = MERGED ].
func reads(words []shellWord) bool {
	if isStatusRead(argv(words)) {
		return true
	}
	for _, w := range words {
		for _, sub := range w.subs {
			if inner, ok := parseShell(sub); ok && len(inner) > 0 && reads(inner[0].words) {
				return true
			}
		}
	}
	return false
}

func sleepSeconds(args []string) int {
	if len(args) != 2 || args[0] != "sleep" {
		return 0
	}
	number, unit := args[1], 1
	switch {
	case strings.HasSuffix(number, "s"):
		number = strings.TrimSuffix(number, "s")
	case strings.HasSuffix(number, "m"):
		number, unit = strings.TrimSuffix(number, "m"), 60
	case strings.HasSuffix(number, "h"):
		number, unit = strings.TrimSuffix(number, "h"), 3600
	}
	n, err := strconv.Atoi(number)
	if err != nil || n < 0 || n > 1<<20 {
		return 0
	}
	return n * unit
}

type shellBlock struct {
	keyword string
	// header is true until "do": the commands belong to the loop condition.
	header                                  bool
	forever, condRead, bodyRead, slept, out bool
}

func (b shellBlock) polls() bool {
	if b.keyword != "while" && b.keyword != "until" || b.out {
		return false
	}
	return b.forever && b.bodyRead || b.condRead && b.slept
}

// sameRead compares two literal reads within this call only. The key and both
// fingerprints are discarded before the decision returns.
func sameRead(a, b []string) bool {
	var key [32]byte
	rand.Read(key[:])
	fingerprint := func(args []string) []byte {
		mac := hmac.New(sha256.New, key[:])
		mac.Write([]byte(strings.Join(args, "\x00")))
		return mac.Sum(nil)
	}
	return hmac.Equal(fingerprint(a), fingerprint(b))
}

func pollingCommand(command string) bool {
	commands, ok := parseShell(command)
	if !ok {
		return false
	}
	// "&" backgrounds the whole list or pipeline that it ends.
	background := make([]bool, len(commands))
	for i := len(commands) - 1; i >= 0; i-- {
		next := commands[i].next
		background[i] = next == "&" || next != ";" && i+1 < len(commands) && background[i+1]
	}
	var blocks []shellBlock
	var found bool
	// The run of top-level commands "read; sleep; read", joined by ";" or "&&".
	var before []string
	var slept int
	var paused bool
	joined := ";"
	for i, c := range commands {
		words := c.words
		for len(words) > 0 && words[0].plain {
			keyword := words[0].text
			switch keyword {
			case "while", "until", "if":
				blocks = append(blocks, shellBlock{keyword: keyword, header: true})
			case "for", "select":
				blocks = append(blocks, shellBlock{keyword: keyword, header: true})
				words = words[:1]
			case "do":
				if len(blocks) == 0 {
					return false
				}
				blocks[len(blocks)-1].header = false
			case "done", "fi", "}":
				// A backgrounded group does not hold the call.
				if background[i] || keyword != "}" && len(blocks) == 0 {
					return false
				}
				if keyword != "}" {
					found = found || blocks[len(blocks)-1].polls()
					blocks = blocks[:len(blocks)-1]
				}
			case "then", "else", "elif", "!", "{":
			case "function", "case", "esac", "coproc":
				return false
			default:
				goto simple
			}
			words = words[1:]
		}
	simple:
		args := argv(words)
		read := reads(words)
		found = found || !background[i] && isWatch(args)
		for j := range blocks {
			b := &blocks[j]
			switch {
			case b.header:
				b.forever = b.keyword == "while" && len(args) == 1 && (args[0] == "true" || args[0] == ":")
				b.condRead = b.condRead || read
			default:
				b.bodyRead = b.bodyRead || read
				b.slept = b.slept || len(args) > 0 && args[0] == "sleep"
				// An unconditional exit makes the body run once.
				if j == len(blocks)-1 && joined == ";" && len(args) > 0 && (args[0] == "break" || args[0] == "exit") {
					b.out = true
				}
			}
		}
		chained := joined == ";" || joined == "&&"
		joined = c.next
		outside := len(blocks) == 0 && !background[i]
		if !outside || !chained {
			before, slept, paused = nil, 0, false
		}
		if !outside {
			continue
		}
		if len(args) > 0 && args[0] == "sleep" {
			slept, paused = sleepSeconds(args), true
			continue
		}
		if paused && read && (slept >= settleSeconds || before != nil && sameRead(before, args)) {
			found = true
		}
		before, slept, paused = nil, 0, false
		if isStatusRead(args) {
			before = args
		}
	}
	return found && len(blocks) == 0
}
