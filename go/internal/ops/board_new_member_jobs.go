package ops

import (
	"slices"
	"strings"
	"time"
)

// Creating a member and saving a launch template on the lane
// (new_member/load.rs launch and save, config/launch.rs set_launch).

// setLaunch writes or resets a host's launch override in ops.toml at the
// revision the form read.
func (c *Config) setLaunch(host string, argv []string) *SquadError {
	if !validHost(host) {
		return invalidConfig("Invalid host name.")
	}
	if argv != nil {
		if problem := ValidateLaunch(argv); problem != "" {
			return invalidConfig(problem)
		}
	}
	return c.write(func(document *editDocument) *SquadError {
		if argv == nil {
			// Only an override table loses its argv; anything else stays.
			_ = document.removeSetting([]string{"launch", host, "argv"}, false)
			return nil
		}
		words := make([]any, len(argv))
		for index, word := range argv {
			words[index] = word
		}
		if problem := document.insertSetting([]string{"launch", host, "argv"}, tomlArray(words)); problem != nil {
			return pathError(problem, "edit this setting")
		}
		return nil
	})
}

// saveLaunchTemplate saves (argv) or resets (nil) the chosen host's
// template, then reads the templates again for the kept draft.
func (a *boardApp) saveLaunchTemplate(argv []string) {
	c := a.newMember
	if c.loaded == nil {
		return
	}
	host := c.draft.text(slotHost)
	// The write commits the revision the form read, on its own copy.
	held := *c.loaded.config
	c.stage = memberStageSaving
	owner := c
	progress := "Saving launch template…"
	if argv == nil {
		progress = "Resetting launch template…"
	}
	a.submit(progress, func(core *Core) func(a *boardApp) {
		err := held.setLaunch(host, argv)
		var loaded *launchLoaded
		if err == nil {
			loaded, err = readLaunch(core)
		}
		return func(a *boardApp) {
			a.finishMemberForm(owner, func() {
				if err != nil {
					owner.notice, owner.stage = &err.Message, memberStageTemplate
					a.hiddenMemberNotice()
					return
				}
				a.finishedNewMemberLoad(loaded, nil)
				text := "Launch template saved."
				if argv == nil {
					text = "Launch template reset to Core default."
				}
				if owner.destination == destinationMember {
					text += " Member draft kept."
				}
				owner.notice = &text
				a.hiddenMemberNotice()
			})
		}
	})
}

// createMember runs the reviewed launch and reports the member it observed.
func (a *boardApp) createMember(review *memberReview) {
	owner := a.newMember
	a.submit("Preparing or creating member…", func(core *Core) func(a *boardApp) {
		result, err := launchMember(core, review)
		return func(a *boardApp) {
			if result.changed != nil {
				a.finishMemberForm(owner, func() {
					owner.loaded, owner.at = result.changed, focusCancel
					owner.review = review
					owner.stage, owner.notice = memberStageForm, &err.Message
					a.hiddenMemberNotice()
				})
				return
			}
			a.finishedCreateMember(owner, review, result.id, result.room, result.message, err)
		}
	})
}

func (a *boardApp) finishedCreateMember(owner *newMemberForm, review *memberReview, id string, room *string, message string, err *SquadError) {
	front := a.newMember == owner
	a.finishMemberForm(owner, func() { a.settleCreateMember(owner, review, id, room, message, err, front) })
}

// settleCreateMember selects the new member only from the front form: another
// form's row must not move under it.
func (a *boardApp) settleCreateMember(owner *newMemberForm, review *memberReview, id string, room *string, message string, err *SquadError, front bool) {
	if err != nil {
		owner.notice, owner.stage = &err.Message, memberStageForm
		if owner.destination == destinationSettings {
			owner.stage = memberStageHosts
		}
		a.hiddenMemberNotice()
		return
	}
	if !front {
		owner.stage, owner.result = memberStageResult, message
		a.refreshWanted = true
		a.hiddenMemberNotice()
		return
	}
	target := memberTarget(room, id)
	a.workspace.Selected = &target
	if room != nil {
		if a.workspace.Expanded == nil {
			a.workspace.Expanded = map[string]bool{}
		}
		a.workspace.Expanded[*room] = true
	} else {
		a.workspace.PoolExpanded = true
	}
	a.refreshWanted = true
	// A clean start on the built-in host closes the form onto the member's terminal.
	if review.host == builtInHost && !strings.Contains(message, "\n") {
		a.newMember = nil
		a.openMemberFrame(id)
		a.say(message)
		return
	}
	owner.stage, owner.result = memberStageResult, message
	a.hiddenMemberNotice()
}

// hiddenMemberNotice: a hidden form's result shows in the footer with its reopen key.
func (a *boardApp) hiddenMemberNotice() {
	c := a.newMember
	if c == nil || c.shown {
		return
	}
	line := ""
	switch {
	case c.stage == memberStageResult:
		line, _, _ = strings.Cut(c.result, "\n")
	case c.notice != nil:
		line = *c.notice
	default:
		return
	}
	a.notice = &boardNotice{text: line + " · " + a.newMemberReopenHint()}
}

type launchResult struct {
	id, message string
	room        *string
	changed     *launchLoaded
}

// launchMember is load.rs launch: refuse an existing name, recheck the
// template, run the reviewed host command once, then observe the new bound
// member; keep and squad steps follow only once it started.
func launchMember(core *Core, review *memberReview) (launchResult, *SquadError) {
	before, err := core.JSONWithin([]string{"ls"}, 5*time.Second)
	if err != nil {
		return launchResult{}, err
	}
	rows, ok := Arr(Path(before, "identities"))
	if !ok {
		return launchResult{}, launchUnavailable("Identity list unavailable; nothing launched.")
	}
	ids := map[string]bool{}
	for _, row := range rows {
		if Path(row, "name") == review.name || Path(row, "canonicalName") == review.name {
			return launchResult{}, launchUnavailable("That identity already exists; nothing launched.")
		}
		if id, ok := Str(Path(row, "id")); ok {
			ids[id] = true
		}
	}
	outer := review.outer
	if outer == nil {
		return launchResult{}, launchUnavailable("Copy only; nothing created.")
	}
	loaded, err := readLaunch(core)
	if err != nil {
		return launchResult{}, err
	}
	again, err := loaded.prepare(review.host, review.session, review.command)
	if err != nil {
		return launchResult{changed: loaded}, err
	}
	if loaded.executable != review.command[0] || !slices.Equal(again, outer) {
		return launchResult{changed: loaded}, launchUnavailable("The start command changed. Check it, then start.")
	}
	// Core owns name canonicalization: an alias is refused too.
	if _, err := core.JSONWithOperands([]string{"identity", "show"}, []string{review.name}); err == nil {
		return launchResult{}, launchUnavailable("That identity already exists; nothing launched.")
	} else if err.Code != "NAME_NOT_FOUND" {
		return launchResult{}, err
	}
	launched, failure := runBounded(outer[0], outer[1:], nil, 10*time.Second, 65536)
	failed := failure == nil && !launched.success
	window := 30 * time.Second
	if failed {
		window = 2 * time.Second
	}
	until := time.Now().Add(window)
	for {
		listed, err := core.JSONWithin([]string{"ls"}, max(time.Until(until), time.Millisecond))
		if err != nil {
			return launchResult{}, launchProblem(loaded, review.host, launched, "Launch outcome unknown: "+err.Message+" Draft kept; check public state before trying again.")
		}
		rows, _ := Arr(Path(listed, "identities"))
		var found []string
		for _, row := range rows {
			id, _ := Str(Path(row, "id"))
			host, _ := Str(Path(row, "location", "host"))
			if Path(row, "name") == review.name && id != "" && !ids[id] && host != "" {
				found = append(found, id)
			}
		}
		if len(found) == 1 {
			room, message := keepAndJoin(core, review, found[0])
			return launchResult{id: found[0], room: room, message: message}, nil
		}
		if len(found) > 1 {
			return launchResult{}, launchUnavailable("Several agents match. Check Agents before retrying.")
		}
		if !time.Now().Before(until) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	detail := "Host command timed out or failed; a partial launch may exist."
	switch {
	case failure == nil && launched.success:
		detail = "Host command exited successfully, but no new bound UUID was observed."
	case failed:
		detail = "Host command failed; a partial launch may exist."
	}
	return launchResult{}, launchProblem(loaded, review.host, launched, detail+" Draft kept. Check public state before retrying; nothing was relaunched or closed.")
}

// Only advise after observation failed. Core's PTY startup report includes
// child text, so it cannot prove absence and must never be echoed verbatim.
func launchProblem(loaded *launchLoaded, host string, run *effectRun, fallback string) *SquadError {
	if host != builtInHost || run == nil || run.code == nil || *run.code != 1 {
		return launchUnavailable(fallback)
	}
	if override, err := loaded.config.LaunchOverride(host); err != nil || override != nil {
		return launchUnavailable(fallback)
	}
	detail := string(run.stderr)
	if strings.Contains(detail, "The requested command ended during startup (exit status 1)") &&
		strings.Contains(detail, "Could not find the requested executable. No agent was launched") {
		return launchUnavailable("Missing program reported. Check Agents before retrying.")
	}
	return launchUnavailable(fallback)
}

// keepAndJoin keeps the started member when asked, then adds it to its
// squad (creating a typed one), reporting a repair line for a failed step.
func keepAndJoin(core *Core, review *memberReview, id string) (*string, string) {
	message := "Created " + review.name + " in Common pool."
	keepFailure := ""
	if line, ok := review.saveLine(); ok {
		if _, err := core.JSONWithOperands([]string{"identity", "create"}, []string{review.name}); err != nil {
			then := ""
			for _, squad := range review.squadLines() {
				then += "\nThen: " + squad
			}
			keepFailure = "It started as temporary; keeping it failed: " + err.Message + "\nKeep it with: " + line + then
		}
	}
	var room *string
	if keepFailure == "" && (review.room != nil || review.newSquad != nil) {
		squad := ""
		op := &workspaceOperation{}
		if review.room != nil {
			squad = review.room.name
			op.kind, op.room, op.member = "add", review.room, &id
		} else {
			squad = *review.newSquad
			op.kind, op.name, op.members = "create", squad, []string{id}
		}
		config, err := LoadConfig(core)
		var outcome Outcome
		if err == nil {
			outcome, err = applyWorkspace(core, config, op, nil)
		}
		if err == nil && outcome.Complete {
			if review.room != nil {
				room = &review.room.id
			} else if created, ok := Str(Path(outcome.Document, "created", "squad", "roomId")); ok {
				room = &created
			}
			message = "Created " + review.name + " in " + squad + "."
		} else {
			reason := "Squad add was not confirmed."
			if err != nil {
				reason = err.Message
			}
			tmt := review.displayCommand[0]
			var repair []string
			if review.newSquad != nil {
				repair = append(repair, ShellLine([]string{tmt, "ops", "sq", "init", squad}))
			}
			repair = append(repair, ShellLine([]string{tmt, "ops", "sq", "add", "--squad", squad, "--", id}))
			message = "Created " + review.name + " in Common pool; squad add failed: " + reason + "\nRepair after checking: " + strings.Join(repair, "\n")
		}
	}
	if keepFailure != "" {
		message += "\n" + keepFailure
	}
	return room, message
}
