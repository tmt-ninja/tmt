package rex

import (
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// launchWrapper is the first process of a pane the launch template opens. The
// command gets the login environment, and a usable shell stays at the same pid
// when it ends.
const launchWrapper = `trap : INT TERM; s="${SHELL:-/bin/sh}"; [ -x "$s" ] || s=/bin/sh; ` +
	`"$s" -l -c "$1"; trap - INT TERM; exec "$s" -l`

const launchName = "tmt-pane"

// findSession prints the ID of the first session with exactly this label. The
// leading = keeps Rex from reading a label such as 007 as a number.
const findSession = `for _, s in ipairs(rex.call("session.list", {}).sessions or {}) do ` +
	`if "=" .. (s.label or "") == rex.args.label then return { id = s.session_id } end end return {}`

// launchScript opens a window in the session with this label, or creates that
// session, without starting a Rex server or moving the user's focus. The pane
// starts our wrapper directly, which is how publish recognizes it, and the
// script prints the pane's ID.
const launchScript = `[ -n "$1" ] && [ -n "$2" ] || { echo 'tmt-launch: a session and a command are required' >&2; exit 2; }; ` +
	`w='` + launchWrapper + `'; ` +
	`r=$(command -v rex) || r="$HOME/` + macCommand + `"; ` +
	`f=$("$r" --autostart=false do -e '` + findSession + `' label="=$1" --json) || exit; ` +
	`s=$(printf '%s\n' "$f" | sed -n 's/.*"\(session:[0-9a-f-]*\)".*/\1/p'); ` +
	`if [ -n "$s" ]; then o=$("$r" --autostart=false run -s "$s" --focus=false --cwd "$PWD" --shell=none --json -- sh -c "$w" ` + launchName + ` "$2"); ` +
	`else o=$("$r" --autostart=false new "$1" --cwd "$PWD" --shell=none --json -- sh -c "$w" ` + launchName + ` "$2"); fi || exit; ` +
	`printf '%s\n' "$o" | sed -n 's/.*"block:\([0-9a-f-]*\)".*/` + panePrefix + `\1/p' | tr -d -`

// openedByTemplate reports whether pid is still the template's wrapper.
func openedByTemplate(pid uint64) bool {
	argv, status := sys.ProcessArgv(int(pid))
	return status == sys.ArgsRead && len(argv) == 5 && slices.Equal(argv[1:4], []string{"-c", launchWrapper, launchName})
}
