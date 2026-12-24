package tmuxtest

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TraceWrapper writes a tmux into dir that appends each call's arguments to
// a trace file and then runs the real tmux, and returns the trace's path. A
// test puts dir first on the PATH it gives a CLI process, so the trace is
// that process's tmux commands, in order.
//
// The wrapper keeps this package's rule: it runs the real tmux only for a
// server named by -S or by the TMUX the test set, never for -L, a bare tmux
// or the host default socket; any of those ends with status 97 and no tmux.
func TraceWrapper(t *testing.T, dir string) string {
	t.Helper()
	// The real tmux comes from the system tool path, never from a wrapper
	// on the caller's PATH.
	for _, entry := range filepath.SplitList(SystemPath) {
		real := filepath.Join(entry, "tmux")
		if info, err := os.Stat(real); err == nil && !info.IsDir() && info.Mode().Perm()&0o111 != 0 {
			return traceWrapper(t, dir, real)
		}
	}
	t.Skip("tmux not installed")
	return ""
}

func traceWrapper(t *testing.T, dir, real string) string {
	t.Helper()
	trace := filepath.Join(dir, "tmux-trace.log")
	if err := os.WriteFile(trace, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
socket=${TMUX%%,*}
previous=
for argument in "$@"; do
	case "$previous" in -S) socket=$argument ;; -L) socket= ; break ;; esac
	case "$argument" in -L*) socket= ; break ;; esac
	previous=$argument
done
case "$socket" in
''|` + shellQuote(HostDefaultSocket()) + `|` + shellQuote("/private/tmp/tmux-"+strconv.Itoa(os.Getuid())+"/default") + `)
	printf 'tmuxtest trace: refusing a tmux call outside a private server\n' >&2
	exit 97 ;;
esac
printf '%s' "$*" | tr '\n' ' ' >> ` + shellQuote(trace) + `
printf '\n' >> ` + shellQuote(trace) + `
exec ` + shellQuote(real) + ` "$@"
`
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return trace
}

// TraceCommands is each traced call's tmux command name, in order: the
// first word that is neither an option nor the value of -S, -L, -f, -c or
// -T. It is typescript/test/e2e/tmux-trace.ts commands(). TMT types only into
// a pane without a tmux mode, by an if-shell whose last word is the typing
// command: such a call has that command's name.
func TraceCommands(data []byte) []string {
	commands := []string{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		words := strings.Fields(line)
		for i := 0; i < len(words); i++ {
			word := words[i]
			if word == "-S" || word == "-L" || word == "-f" || word == "-c" || word == "-T" {
				i++
				continue
			}
			if strings.HasPrefix(word, "-") {
				continue
			}
			if _, typed, found := strings.Cut(line, " tmt-pane-in-mode '"); found && word == "if-shell" {
				word, _, _ = strings.Cut(typed, "'")
			}
			commands = append(commands, word)
			break
		}
	}
	return commands
}
