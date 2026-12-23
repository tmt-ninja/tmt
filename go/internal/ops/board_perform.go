package ops

// Bound verbs other than UI actions (app.rs perform_context and the
// lane's execute): jump, back, swap, open and copy reach Core or the
// desktop on the lane; the composing verbs join with the conversation
// (S5) and the remaining pickers with their surfaces.

// perform runs one bound action on the selection.
func (a *boardApp) perform(action *Action) {
	if uiIs(action, "UsageControls") && a.usagePanelHidden() {
		a.say("Usage chart is hidden by the panel policy.")
		return
	}
	if uiIs(action, "ResizePane") {
		a.resizeAction(action)
		return
	}
	if action.UI != nil {
		if !a.orchBound(action.UI.action, false) {
			a.workspaceAction(action.UI.action)
		}
		return
	}
	// On Activity's Owner page, o chooses the Digest owner.
	if action.Verb == "digest" && a.tab == TabActivity && a.orch.onPage(deckOwner) {
		a.ownerControl(orchControl{kind: controlOwnerChoose})
		return
	}
	switch action.Verb {
	case "back":
		a.submitAct("Going back…", func(core *Core) (string, *SquadError) {
			focus, err := backFocus(core)
			if err != nil || focus == nil {
				return "Nothing to go back to.", err
			}
			return "Back at " + focus.pane + ".", nil
		})
		return
	case "refresh":
		a.say("Refreshing…")
		a.refreshWanted, a.work.explicit = true, true
		return
	case "talk", "reply":
		a.composeMessage()
		return
	case "annotate", "update-status", "view-reply":
		a.openRowDialog(action)
		return
	case "home-message", "home-write", "home-pick", "ask-lead", "notes":
		a.say(action.Verb + " opens with the conversation surfaces; not available in this build yet.")
		return
	case "theme":
		a.openThemePicker()
	case "settings":
		a.openHelp(true)
		return
	case "menu":
		a.openRowActions()
		return
	case "digest":
		a.openDigest(a.workspace.Selected)
		return
	case "next-pane":
		collapsed := a.collapsedPanes()
		for step := 1; step <= len(focusPanes); step++ {
			next := (a.focus + step) % len(focusPanes)
			if !collapsed[focusPanes[next]] {
				a.focus = next
				break
			}
		}
		return
	case "token-window":
		a.openDigestWindow()
		return
	case "view", "pick-tab", "tab", "toggle":
		a.say(action.Verb + " opens with its own surface; not available in this build yet.")
		return
	}
	if a.snapshot() == nil {
		a.say("Loading the workspace…")
		return
	}
	if action.Verb == "jump" && len(action.Args) > 0 {
		if literal, ok := action.Args[0].Literal(); ok && literal == "lead" {
			lead := ""
			if row := a.selectedRow(); row != nil {
				lead, _ = Str(Path(row, "fields", "lead"))
			}
			if lead == "" {
				reason := "this squad has no lead; set one with tmt ops squad lead <name>"
				if a.selectedRow() == nil {
					reason = "no row is selected"
				}
				a.say("jump lead: " + reason + ".")
				return
			}
			a.jump(lead)
			return
		}
	}
	if actsOnMember(action) && a.messageTarget() == nil {
		a.say("Select a visible named member before running this action.")
		return
	}
	var row *Object
	if target := a.messageTarget(); target != nil {
		row = a.snapshot().Rows[*target]
	}
	if row == nil {
		row = a.selectedRow()
	}
	if row == nil {
		a.say("No row is selected.")
		return
	}
	id, _ := Str(Path(row, "id"))
	if action.Verb == "jump" {
		if conflict := a.conflictOf(id); conflict != nil {
			a.say(conflict.refusal())
			return
		}
		// `z` on an offline member the built-in capture named offers its relaunch.
		if Path(row, "presence") == "offline" && a.offlineResumeRow(id) {
			return
		}
		// A built-in member's terminal fills the board.
		if a.jumpToTerminal(row) {
			return
		}
		if a.driver == "hosted" {
			if target := a.messageTarget(); target != nil {
				fromActivity := a.tab == TabActivity
				a.showConversation(*target)
				a.returnToActivity = fromActivity
			}
			return
		}
		if reason := hostAdmits(row, a.driver); reason != "" {
			a.say(reason)
			return
		}
		a.jump(id)
		return
	}

	name, _ := Str(Path(row, "name"))
	switch action.Verb {
	case "run":
		// Freeze the selected occurrence. Only Core can supply the calling
		// board's pane, and only an explicit {board_pane} needs that read.
		parameters := TemplateParameters{Row: mustClone(row), Ops: a.parameterObservations(row)}
		start := a.startProgram
		a.submitAct("Opening…", func(core *Core) (string, *SquadError) {
			if action.NeedsBoardPane() {
				caller, err := core.JSON("whoami")
				if err != nil {
					return "", err
				}
				if pane, ok := Str(Path(caller, "pane")); ok {
					parameters.BoardPane = &pane
				}
			}
			argv, problem := action.argvParameters(parameters)
			if problem != "" {
				return "", newError("SQUAD_ACTION_REFUSED", "run: "+problem+".")
			}
			if err := start(argv); err != nil {
				return "", newError("SQUAD_ACTION_FAILED", err.Error())
			}
			return "Started " + argv[0] + ".", nil
		})
	case "swap":
		direction := ""
		if len(action.Args) > 0 {
			direction, _ = action.Args[0].Literal()
		}
		if id == "" || name == "" || direction == "" {
			a.say("swap: Swap needs a visible agent and a direction.")
			return
		}
		shown := sanitize(name)
		a.submitAct("Swapping…", func(core *Core) (string, *SquadError) {
			swapped, err := swapInto(core, id, direction)
			switch {
			case err != nil:
				return "", err
			case swapped:
				return "Swapped " + shown + " into the " + direction + " pane beside the board.", nil
			}
			return shown + " is already beside the board.", nil
		})
	case "open", "copy":
		value, problem := a.rowDestination(action, row)
		if problem != "" {
			a.say(action.Verb + ": " + problem + ".")
			return
		}
		if action.Verb == "copy" {
			a.copyJob(value, copyDestination)
			return
		}
		opener := a.opener
		a.submitAct("Opening…", func(*Core) (string, *SquadError) {
			if err := openLink(value, opener); err != nil {
				return "", newError("SQUAD_ACTION_FAILED", err.Error())
			}
			return "Opened " + value, nil
		})
	}
}

// Hints and dispatch resolve the same template against the same occurrence.
func (a *boardApp) rowDestination(action *Action, row *Object) (string, string) {
	var value string
	if len(action.Args) > 0 {
		var problem string
		value, problem = action.Args[0].Fill(TemplateParameters{Row: row, Ops: a.parameterObservations(row)})
		if problem != "" {
			return "", problem
		}
	} else if action.Verb == "copy" {
		return "", "Copy needs a template."
	} else {
		var ok bool
		value, ok = defaultLink(row)
		if !ok {
			return "", "This row has no link field."
		}
	}
	if action.Verb == "open" {
		if _, err := webLink(value); err != nil {
			return "", err.Error()
		}
	}
	return value, ""
}

// hostAdmits is overview/actions.rs host: a jump reaches only an active
// member on this terminal's own host.
func hostAdmits(row *Object, driver string) string {
	host, ok := Str(Path(row, "pane", "location", "host"))
	switch {
	case ok && host == driver:
		if Path(row, "presence") != "active" {
			return "target is offline or stale"
		}
		if _, ok := Str(Path(row, "id")); !ok {
			return "target UUID unavailable"
		}
		return ""
	case host == "herdr":
		return "Herdr focus is unavailable"
	}
	return "binding host unavailable"
}

// jump focuses member's pane on the lane; a popup board closes after a
// successful jump.
func (a *boardApp) jump(member string) {
	popup := a.popup
	a.submit("Jumping…", func(core *Core) func(a *boardApp) {
		focus, err := focusPane(core, member)
		message := ""
		if err == nil {
			message = "Showing " + member + " (" + focus.pane + ")."
			if focus.from == nil || focus.client == "" {
				message = "Showing " + member + " (" + focus.pane + "); back will not return here: tmt did not report the client or the pane it left."
			} else if stack, serr := backStackFor(focus.client); serr != nil {
				message = "Showing " + member + " (" + focus.pane + "); back will not return here: " + serr.Error()
			} else if serr := stack.push(*focus.from); serr != nil {
				message = "Showing " + member + " (" + focus.pane + "); back will not return here: " + serr.Error()
			}
		}
		return func(a *boardApp) {
			if err != nil {
				a.say(err.Message)
				return
			}
			a.say(message)
			if popup {
				a.quit = true
			}
		}
	})
}

// submitAct runs one request on the lane and shows how it ended.
func (a *boardApp) submitAct(progress string, work func(core *Core) (string, *SquadError)) {
	a.submit(progress, func(core *Core) func(a *boardApp) {
		message, err := work(core)
		return func(a *boardApp) {
			if err != nil {
				a.say(err.Message)
				return
			}
			a.say(message)
		}
	})
}

// swapInto is effects.rs swap on tmux: `tmt focus TARGET --into DIRECTION`.
func swapInto(core *Core, target, direction string) (bool, *SquadError) {
	if CurrentKeyDriver() == KeyHerdr {
		return swapHerdr(core, target, direction)
	}
	result, err := core.JSON("focus", target, "--into", direction)
	if err != nil {
		return false, err
	}
	neighbour, _ := Str(Path(result, "with", "pane"))
	swapped, _ := Str(Path(result, "swapped", "pane"))
	object, _ := result.(*Object)
	if neighbour != "" && Path(result, "already") == true && object != nil && object.Has("swapped") && object.Get("swapped") == nil {
		return false, nil
	}
	if neighbour != "" && swapped != "" && (object == nil || !object.Has("already") || Path(result, "already") == false) {
		return true, nil
	}
	return false, newError("SQUAD_CORE_UNAVAILABLE", "tmt focus --into returned no exchange result.")
}

// offlineResumeRow: `z` on an offline member the capture named shows its
// relaunch row.
func (a *boardApp) offlineResumeRow(identity string) bool {
	dialog := a.offline.dialog
	if dialog == nil {
		return false
	}
	for index := range dialog.rows {
		row := &dialog.rows[index]
		if row.member.identity != identity {
			continue
		}
		if !row.choosable() || !(row.offers(relaunchResume) || row.offers(relaunchNew)) {
			return false
		}
		dialog.selected, dialog.shown = index, true
		return true
	}
	return false
}
