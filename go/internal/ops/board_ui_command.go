package ops

import "github.com/tmt-ninja/tmt/go/internal/clistyle"

// runUI is `tmt ops ui`: the board for a person at a terminal, otherwise
// the member list `ls` prints (main.rs). --popup, --reload-all and a
// terminal-less --squad list stay unported.
func (a *app) runUI(sub *Matches) int {
	if sub.Flag("reload-all") {
		return notPorted(a.streams, "ui --reload-all")
	}
	interactive := clistyle.DetectInteraction(a.json, a.streams.Stdin, a.streams.Stdout, a.streams.Stderr).View() == clistyle.Interactive
	if sub.Flag("reset-view") && !interactive {
		return a.finish(nil, newError("USAGE_ERROR", "--reset-view requires an interactive terminal."), nil)
	}
	if _, ok := sub.Value("tabs"); ok {
		return a.finish(nil, hintedError("SQUAD_UI_TABS_RETIRED", "ui --tabs belongs to the retired squad-tab layout", "; use ",
			"Hide squad or ui --squad NAME (repeatable), with 1/2/3 for the shell tabs."), nil)
	}
	if !interactive && len(sub.Values("squad")) > 0 {
		return notPorted(a.streams, "ui --squad without a terminal")
	}
	if !interactive {
		// ui's --tab is the startup tab, not ls's aggregate tab.
		document, err := func() (*Object, *SquadError) {
			core, err := discoverCore()
			if err != nil {
				return nil, err
			}
			config, err := LoadConfig(core)
			if err != nil {
				return nil, err
			}
			if err := MigrateMe(core, config); err != nil {
				return nil, err
			}
			return lsDocument(core, config, nil, false)
		}()
		return a.finish(document, err, func(term clistyle.Terminal) string { return StatusText(document, term) })
	}
	view, _ := sub.Value("view")
	tab, _ := sub.Value("tab")
	if a.ui == nil || sub.Flag("popup") {
		return notPorted(a.streams, "ui --popup")
	}
	core, err := discoverCore()
	if err != nil {
		return a.finish(nil, err, nil)
	}
	board, err := OpenBoard(core, BoardOptions{Squads: sub.Values("squad"), Layer: view, Tab: tab, ResetView: sub.Flag("reset-view")})
	if err != nil {
		return a.finish(nil, err, nil)
	}
	return a.ui(core, board, a.streams)
}
