// Package working derives an agent's working state (#8040) from its provider
// transcript: preamble text and the running tool. It is read-only, bounded and
// in memory; nothing here writes storage. Every driver builds tool labels with
// this package, so redaction has one owner.
package working

import (
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxLabel bounds a tool label in bytes, the ellipsis included.
	MaxLabel = 48
	// MaxToolName bounds a provider tool name in bytes.
	MaxToolName = 64
	shellWords  = 3
)

// ToolName is the provider's tool name made safe for one display row, or ""
// when nothing usable remains.
func ToolName(name string) string {
	name = strings.TrimSpace(oneLine(name))
	if name == "" || len(name) > MaxToolName {
		return ""
	}
	return name
}

// ShellLabel is up to three leading words of the first simple command. It
// stops before any word that could carry a value worth hiding: assignments,
// expansions, quotes, redirections and the value after a credential flag.
// Absolute and home paths show only their base name.
func ShellLabel(command string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(command), "\n")
	var words []string
	for _, word := range strings.Fields(line) {
		if len(words) == shellWords || unsafeShellWord(word) {
			break
		}
		if credentialFlag(word) {
			words = append(words, word)
			break
		}
		if strings.HasPrefix(word, "/") || strings.HasPrefix(word, "~") {
			word = path.Base(word)
		}
		words = append(words, word)
	}
	return finish(strings.Join(words, " "))
}

// FileLabel is a path's base name only.
func FileLabel(file string) string {
	file = strings.TrimRight(strings.TrimSpace(file), "/")
	if file == "" {
		return ""
	}
	return finish(path.Base(strings.ReplaceAll(file, "\\", "/")))
}

// HostLabel is a URL's host only.
func HostLabel(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Hostname() == "" {
		return ""
	}
	return finish(parsed.Hostname())
}

// MCPLabel is "server.tool", without arguments.
func MCPLabel(server, tool string) string {
	if server == "" || tool == "" {
		return ""
	}
	return finish(server + "." + tool)
}

func unsafeShellWord(word string) bool {
	return strings.ContainsAny(word, "=$`'\"<>|;&(){}\\*?") || strings.HasPrefix(word, "#")
}

// credentialFlag: the next word is a secret, so the label ends at the flag.
func credentialFlag(word string) bool {
	flag, _, _ := strings.Cut(strings.ToLower(word), "=")
	switch flag {
	case "-p", "-u", "-h", "--password", "--passwd", "--token", "--header", "--user", "--auth", "--api-key", "--secret":
		return true
	}
	return false
}

var tokenShapes = regexp.MustCompile(`(?i)(sk-|ghp_|gho_|ghs_|github_pat_|xox[abpsr]-|akia|asia|glpat-|ya29\.)|[A-Za-z0-9+/_=-]{32,}`)

// finish applies the final redaction pass and the length cap: a label with
// anything shaped like a token is dropped whole.
func finish(label string) string {
	label = strings.TrimSpace(oneLine(label))
	if label == "" || tokenShapes.MatchString(label) {
		return ""
	}
	if len(label) <= MaxLabel {
		return label
	}
	cut := MaxLabel - len("…")
	for cut > 0 && !utf8.RuneStart(label[cut]) {
		cut--
	}
	return label[:cut] + "…"
}

func oneLine(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return ' '
		}
		return r
	}, text)
}
