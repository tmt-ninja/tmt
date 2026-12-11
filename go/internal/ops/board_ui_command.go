package ops

import (
	"golang.org/x/term"
)

// runUI is `tmt ops ui`: the board on this terminal. Its options and the
// terminal-less member list come with the rest of the session port.
func (a *app) runUI(sub *Matches) int {
	options := len(sub.Values("squad")) > 0 || len(sub.Values("tabs")) > 0 || sub.Flag("reset-view") || sub.Flag("popup") || sub.Flag("reload-all")
	if view, _ := sub.Value("view"); view != "default" {
		options = true
	}
	if tab, _ := sub.Value("tab"); tab != "" {
		options = true
	}
	if a.ui == nil || options || a.json {
		return notPorted(a.streams, "ui options")
	}
	if !term.IsTerminal(int(a.streams.Stdin.Fd())) || !term.IsTerminal(int(a.streams.Stdout.Fd())) {
		return notPorted(a.streams, "ui without a terminal")
	}
	core, err := discoverCore()
	if err != nil {
		return a.finish(nil, err, nil)
	}
	board, err := OpenBoard(core)
	if err != nil {
		return a.finish(nil, err, nil)
	}
	return a.ui(core, board, a.streams)
}
