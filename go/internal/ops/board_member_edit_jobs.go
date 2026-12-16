package ops

import (
	"errors"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Edit's changed-only Save on the lane (new_member/edit/load.rs apply):
// name, squad membership, idle alert, runtime, then Hidden, each checked
// against what was reviewed; the first failure stops the rest.

func editConflict(message string) *SquadError { return newError("SQUAD_EDIT_CONFLICT", message) }

// ensureCurrent is config.rs ensure_current: the file is still as read.
func (c *Config) ensureCurrent() *SquadError {
	current, _, err := readBounded(c.path)
	if err != nil {
		return configWriteFailed(c.path, errors.New(rustIOError(err)))
	}
	if !sameConfigBytes(current, c.original) {
		return newError("SQUAD_CONFIG_CHANGED", "Ops settings changed; reopen and review the edit.")
	}
	return nil
}

func (c *Config) checkWorkspacePreferences(expected OpsPreferences) *SquadError {
	current, err := c.WorkspacePreferences()
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(current, expected) {
		return invalidConfig("Workspace preferences changed; reload before saving.")
	}
	return nil
}

// saveWorkspacePreferences is config/workspace.rs save_workspace_preferences.
// Panel policies are written by the panels picker; a change to them here
// is refused rather than written partially.
func (c *Config) saveWorkspacePreferences(expected, next OpsPreferences) *SquadError {
	if err := c.checkWorkspacePreferences(expected); err != nil {
		return err
	}
	if len(next.Hidden) > 1024 {
		return invalidConfig("Hidden squads require canonical room UUIDs, at most 1024.")
	}
	for id := range next.Hidden {
		if !uuidLike(id) || strings.ToLower(id) != id {
			return invalidConfig("Hidden squads require canonical room UUIDs, at most 1024.")
		}
	}
	if !reflect.DeepEqual(expected.OverviewPanels, next.OverviewPanels) || !reflect.DeepEqual(expected.DigestPanels, next.DigestPanels) {
		return invalidConfig("Panel policies are saved from the panels picker.")
	}
	return c.write(func(document *editDocument) *SquadError {
		set := func(key, raw string) *SquadError {
			if problem := document.insertSetting([]string{"workspace", key}, raw); problem != nil {
				return pathError(problem, "edit this setting")
			}
			return nil
		}
		if len(next.Hidden) > 0 {
			ids := make([]string, 0, len(next.Hidden))
			for id := range next.Hidden {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			items := make([]any, len(ids))
			for index, id := range ids {
				items[index] = id
			}
			if problem := set("hidden", tomlArray(items)); problem != nil {
				return problem
			}
		} else {
			_ = document.removeSetting([]string{"workspace", "hidden"}, false)
		}
		for _, each := range [][2]string{
			{"sort", tomlString([...]string{"name", "attention", "members"}[next.Sort])},
			{"reverse", strconv.FormatBool(next.Reversed)},
			{"motion", strconv.FormatBool(!next.MotionOff)},
			{"savings_unit", tomlString(next.SavingsUnit.Argument())},
			{"layout", tomlString([...]string{"auto", "side", "stack"}[next.Layout])},
		} {
			if problem := set(each[0], each[1]); problem != nil {
				return problem
			}
		}
		return nil
	})
}

// saveIdleAlert is idle_alert_editor/load.rs complete's save: write only
// the changed settings at the revision held.
func saveIdleAlert(config *Config, squad string, enabled bool, after string) *SquadError {
	original, err := config.IdleAlert(squad)
	if err != nil {
		return err
	}
	validated, err := config.PreviewSetting(&squad, "idle_alert.after", after)
	if err != nil {
		return err
	}
	if _, err := validated.PreviewSetting(&squad, "idle_alert.enabled", strconv.FormatBool(enabled)); err != nil {
		return err
	}
	next, err := validated.IdleAlert(squad)
	if err != nil {
		return err
	}
	if original.After != next.After {
		if _, err := config.SetSetting(&squad, "idle_alert.after", after); err != nil {
			return err
		}
	}
	if original.Enabled != enabled {
		if _, err := config.SetSetting(&squad, "idle_alert.enabled", strconv.FormatBool(enabled)); err != nil {
			return err
		}
	}
	return nil
}

// editIdentityCurrent: the member is still the one reviewed, under name.
func editIdentityCurrent(core *Core, target editTarget, name string) *SquadError {
	if target.squad != nil {
		return nil
	}
	listed, err := core.JSON("ls")
	if err != nil {
		return err
	}
	rows, _ := Arr(Path(listed, "identities"))
	for _, row := range rows {
		if Path(row, "id") != target.id {
			continue
		}
		if Path(row, "name") != name {
			return editConflict("The selected identity was renamed; review it again.")
		}
		if !frozenSource(target.selected(), name, target.observation).sameRuntimeObservation(row) {
			return editConflict("The selected agent's runtime or session changed; review it again.")
		}
		return nil
	}
	return editConflict("The selected identity disappeared; no successor was selected.")
}

func editPresetCurrent(core *Core, target editTarget, expected *launchPreset) *SquadError {
	if expected == nil {
		return nil
	}
	current, problem := readLaunchPreset(core, target.id)
	if problem != "" {
		return editConflict(problem)
	}
	if !reflect.DeepEqual(current, expected) {
		return editConflict("Recorded launch settings changed; reopen before saving.")
	}
	return nil
}

func editFailed(lines []string, step string, err *SquadError) []string {
	refused := false
	switch err.Code {
	case "SQUAD_EDIT_CONFLICT", "ROOM_REVISION_CONFLICT", "SQUAD_CONFIG_CHANGED", "INVALID_NAME", "NAME_ALREADY_ACTIVE",
		"ROOM_NOT_FOUND", "NAME_NOT_FOUND", "API_INPUT_INVALID":
		refused = true
	}
	mark, word := "?", "Unknown"
	if refused {
		mark, word = "✕", "Not applied"
	}
	return append(lines, mark+" "+word+" · "+step+": "+err.Message,
		"— Not run · Remaining steps. Close and refresh before reviewing again; nothing is retried automatically.")
}

func membershipDetails(document any) string {
	lines := operationResultLines(document)
	for _, value := range []any{document, Path(document, "sourceRemoval"), Path(document, "destinationResult")} {
		if message, ok := Str(Path(value, "failed", "error", "message")); ok {
			lines = append(lines, message)
		}
		if repair, ok := Str(Path(value, "repair")); ok {
			lines = append(lines, "Repair explicitly: "+repair)
		}
	}
	if len(lines) == 0 {
		lines = append(lines, "The membership change is not fully confirmed; inspect the refreshed squads before trying again.")
	}
	return strings.Join(lines, "\n")
}

func timerResult(lines []string, document any) []string {
	if paused, _ := Arr(Path(document, "pausedTimers")); len(paused) > 0 {
		lines = append(lines, "✓ Applied · "+strconv.Itoa(len(paused))+" source timers paused; they remain in the source squad.")
	}
	return lines
}

// applyEdit runs the plan against config as Edit read it.
func applyEdit(core *Core, plan *editPlan, config *Config, preset *launchPreset, preferences OpsPreferences) (string, *OpsPreferences, *SquadError) {
	if plan.empty() {
		return "— Not applied · Nothing changed.", nil, nil
	}
	if err := config.ensureCurrent(); err != nil {
		return "", nil, err
	}
	var nextPreferences *OpsPreferences
	if plan.hiddenAfter != nil {
		current, err := config.WorkspacePreferences()
		if err != nil {
			return "", nil, err
		}
		if !reflect.DeepEqual(current, preferences) {
			return "", nil, editConflict("Workspace preferences changed; reopen before saving.")
		}
		next := preferences
		next.Hidden = map[string]bool{}
		for id := range preferences.Hidden {
			next.Hidden[id] = true
		}
		if *plan.hiddenAfter {
			next.Hidden[plan.target.squad.id] = true
		} else {
			delete(next.Hidden, plan.target.squad.id)
		}
		nextPreferences = &next
	}
	target := plan.target
	if err := editIdentityCurrent(core, target, target.targetName()); err != nil {
		return "", nil, err
	}
	for _, room := range []*roomTarget{target.squad, target.source} {
		if room != nil {
			if _, err := room.admit(core); err != nil {
				return "", nil, err
			}
		}
	}
	if op := plan.membership; op != nil && op.kind == "assign" {
		if _, err := op.room.admit(core); err != nil {
			return "", nil, err
		}
	}
	if plan.runtime != nil {
		if err := editPresetCurrent(core, target, preset); err != nil {
			return "", nil, err
		}
		if plan.runtime.outer == nil {
			return "", nil, editConflict("Copy only: this host cannot run the requested launch here. Nothing changed.")
		}
	}
	var lines []string
	stop := func() (string, *OpsPreferences, *SquadError) { return strings.Join(lines, "\n"), nil, nil }
	name := target.targetName()
	var room *roomTarget
	if target.squad != nil {
		held := *target.squad
		room = &held
	}
	if next := plan.rename; next != nil {
		var err *SquadError
		if room == nil {
			outcome, actual, _, renameErr := renameIdentity(core, renameRequest{identityID: target.id, expectedName: name, name: *next})
			switch {
			case renameErr != nil:
				err = renameErr
			case outcome == "applied" && actual != *next:
				err = newError("SQUAD_EDIT_UNKNOWN", "Core returned a different name; outcome unknown.")
			case outcome != "applied":
				err = editConflict("The selected identity changed; rename was not applied.")
			}
		} else {
			var outcome Outcome
			outcome, err = applyWorkspace(core, config, &workspaceOperation{kind: "rename-squad", room: room, name: *next}, nil)
			if err == nil && !outcome.Complete {
				err = newError("SQUAD_EDIT_PARTIAL", membershipDetails(outcome.Document))
			}
		}
		if err != nil {
			lines = editFailed(lines, "Name", err)
			return stop()
		}
		name = *next
		lines = append(lines, "✓ Applied · Name: "+name)
		if room != nil {
			shown, err := core.JSON("room", "show", room.id)
			if err != nil {
				lines = editFailed(lines, "Rename readback", err)
				return stop()
			}
			if Path(shown, "room", "id") != room.id || Path(shown, "room", "name") != roomName(name) || Path(shown, "room", "retired") != false {
				lines = editFailed(lines, "Rename readback", editConflict("The renamed room could not be confirmed."))
				return stop()
			}
			revision, ok := U64(Path(shown, "room", "revision"))
			if !ok {
				lines = editFailed(lines, "Rename readback", editConflict("The room revision is unavailable."))
				return stop()
			}
			room.name, room.revision = name, revision
		}
	}
	if op := plan.membership; op != nil {
		if err := editIdentityCurrent(core, target, name); err != nil {
			lines = editFailed(lines, "Squad", err)
			return stop()
		}
		outcome, err := applyWorkspace(core, config, op, nil)
		switch {
		case err != nil:
			lines = editFailed(lines, "Squad", err)
			return stop()
		case outcome.Complete:
			lines = append(lines, "✓ Applied · Selected squad membership")
			lines = timerResult(lines, outcome.Document)
		default:
			lines = timerResult(lines, outcome.Document)
			lines = editFailed(lines, "Squad", newError("SQUAD_EDIT_PARTIAL", membershipDetails(outcome.Document)))
			return stop()
		}
	}
	if alert := plan.alert; alert != nil {
		err := func() *SquadError {
			if _, err := room.admit(core); err != nil {
				return err
			}
			// idle_alert_editor/load.rs: the room is still this squad, then the save.
			shown, err := core.JSON("room", "show", room.id)
			if err != nil {
				return err
			}
			if Path(shown, "room", "id") != room.id || Path(shown, "room", "name") != roomName(name) || Path(shown, "room", "retired") != false {
				return roomChanged("The squad changed. Close and reopen Idle alert.")
			}
			return saveIdleAlert(config, name, alert.enabled, alert.after)
		}()
		if err != nil {
			lines = editFailed(lines, "Idle alert", err)
			return stop()
		}
		lines = append(lines, "✓ Applied · Idle alert")
	}
	if runtime := plan.runtime; runtime != nil {
		if err := editIdentityCurrent(core, target, name); err != nil {
			lines = editFailed(lines, "Runtime", err)
			return stop()
		}
		if err := editPresetCurrent(core, target, preset); err != nil {
			lines = editFailed(lines, "Runtime settings", err)
			return stop()
		}
		held := *runtime
		held.source.name = name
		outcome, err := launchSwitch(core, &held, 90*time.Second)
		if err != nil {
			lines = editFailed(lines, "Runtime", err)
			return stop()
		}
		confirmed := outcome.kind == switchSwitched
		mark, word := "?", "Unknown"
		if confirmed {
			mark, word = "✓", "Applied"
		}
		lines = append(lines, mark+" "+word+" · Runtime launch: "+outcome.text)
		if held.model != "" {
			if outcome.model != nil && *outcome.model == held.model {
				lines = append(lines, "✓ Observed · Model: "+held.model)
			} else {
				observed := "unavailable"
				if outcome.model != nil {
					observed = *outcome.model
				}
				lines = append(lines, "? Unknown · Requested model: "+held.model+"; last observed: "+observed+". The requested setting is not confirmed.")
			}
		}
		if held.effort != nil {
			lines = append(lines, "? Unknown · Requested effort: "+*held.effort+". No effort observation is available.")
		}
		if !confirmed {
			lines = append(lines, "— Not run · No automatic retry.")
			return stop()
		}
	}
	if nextPreferences != nil {
		_, err := room.admit(core)
		if err == nil {
			err = config.saveWorkspacePreferences(preferences, *nextPreferences)
		}
		if err != nil {
			lines = editFailed(lines, "Hidden", err)
			return stop()
		}
		word := "Show"
		if nextPreferences.Hidden[room.id] {
			word = "Hide"
		}
		lines = append(lines, "✓ Applied · "+word+" squad")
	}
	if len(lines) == 0 {
		lines = append(lines, "— Not applied · Nothing changed.")
	}
	return strings.Join(lines, "\n"), nextPreferences, nil
}

// applyMemberEdit runs a confirmed plan on the lane with the config Edit read.
func (a *boardApp) applyMemberEdit(plan *editPlan) {
	owner := a.newMember
	held := *owner.loaded.config
	preset, preferences := owner.edit.preset, owner.edit.preferences
	a.submit("Preparing or creating member…", func(core *Core) func(a *boardApp) {
		message, next, err := applyEdit(core, plan, &held, preset, preferences)
		return func(a *boardApp) {
			if a.newMember != owner {
				return
			}
			if err != nil {
				owner.notice, owner.stage = &err.Message, memberStageForm
				a.hiddenMemberNotice()
				return
			}
			owner.stage, owner.result = memberStageResult, message
			if next != nil {
				a.view.home.workspace.setPreferences(*next)
				a.say("✓ Applied · Squad visibility")
			}
			a.hiddenMemberNotice()
		}
	})
}
