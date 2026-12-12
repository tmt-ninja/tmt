package ops

import "github.com/tmt-ninja/tmt/go/internal/clistyle"

// runUI is `tmt ops ui`: the board for a person at a terminal, otherwise
// the member list `ls` prints (main.rs); with --squad, those squads'
// listing.
func (a *app) runUI(sub *Matches) int {
	if sub.Flag("reload-all") {
		return a.requestReloadAll()
	}
	interactive := clistyle.DetectInteraction(a.json, a.streams.Stdin, a.streams.Stdout, a.streams.Stderr).View() == clistyle.Interactive
	if sub.Flag("reset-view") && !interactive {
		return a.finish(nil, newError("USAGE_ERROR", "--reset-view requires an interactive terminal."), nil)
	}
	if _, ok := sub.Value("tabs"); ok {
		return a.finish(nil, hintedError("SQUAD_UI_TABS_RETIRED", "ui --tabs belongs to the retired squad-tab layout", "; use ",
			"Hide squad or ui --squad NAME (repeatable), with 1/2/3 for the shell tabs."), nil)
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
			// A --squad scope lists those squads, one squad as its own document.
			if names := sub.Values("squad"); len(names) > 0 {
				squads, err := launchSquads(core, names)
				if err != nil {
					return nil, err
				}
				return squadsDocument(core, config, squads, len(squads) == 1, false)
			}
			return lsDocument(core, config, nil, false)
		}()
		return a.finish(document, err, func(term clistyle.Terminal) string { return StatusText(document, term) })
	}
	view, _ := sub.Value("view")
	tab, _ := sub.Value("tab")
	if a.ui == nil {
		return notPorted(a.streams, "ui")
	}
	core, err := discoverCore()
	if err != nil {
		return a.finish(nil, err, nil)
	}
	board, err := OpenBoard(core, BoardOptions{Squads: sub.Values("squad"), Layer: view, Tab: tab, ResetView: sub.Flag("reset-view"), Popup: sub.Flag("popup"), Launcher: a.argv})
	if err != nil {
		return a.finish(nil, err, nil)
	}
	status := a.ui(core, board, a.streams)
	if err := board.FinishUnread(core); err != nil {
		return a.finish(nil, err, nil)
	}
	if err := board.Restart(); err != nil {
		return a.finish(nil, err, nil)
	}
	return status
}

// requestReloadAll is ui --reload-all (reload.rs request_all): every
// board that started before now reloads once it is idle.
func (a *app) requestReloadAll() int {
	now := nowMS()
	if err := recordReloadRequest(now); err != nil {
		return a.finish(nil, err, nil)
	}
	if a.json {
		return a.printDocument(Obj("requested", true, "atMs", now), 0)
	}
	return exitOf(clistyle.WriteSuccess(a.streams.Stdout, clistyle.OutputTerminal(a.streams.Stdout, false, nil), "Every open board reloads when it is idle"), 0)
}
