package ops

import (
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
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
				loaded.status = owner.loaded.status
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
	a.submit("Starting "+review.name+"…", func(core *Core) func(a *boardApp) {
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
			a.finishLaunch(owner, review, result, err)
		}
	})
}

func (a *boardApp) finishLaunch(owner *newMemberForm, review *memberReview, result launchResult, err *SquadError) {
	front := a.newMember == owner
	a.finishMemberForm(owner, func() {
		owner.join, owner.review = result.join, review
		a.settleCreateMember(owner, review, result.id, result.room, result.message, err, front)
	})
}

// settleCreateMember selects the new member only from the front form: another
// form's row must not move under it.
func (a *boardApp) settleCreateMember(owner *newMemberForm, review *memberReview, id string, room *string, message string, err *SquadError, front bool) {
	owner.focus, owner.readable, owner.hits, owner.scroll, owner.notice = 0, false, memberHits{}, tui.ScrollState{}, nil
	if err != nil {
		owner.notice, owner.stage, owner.at = &err.Message, memberStageForm, focusCancel
		if owner.destination == destinationSettings {
			owner.stage = memberStageHosts
		}
		a.hiddenMemberNotice()
		return
	}
	if !front || owner.join != nil || id == "" {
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
	join        *memberJoin
}

type memberJoin struct {
	id   string
	room *roomTarget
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
	// Only external launches require a running host. Check again after
	// review without making local launches wait for unrelated drivers.
	if requiresRunningHost(review.host) {
		loaded.status = readHostStatuses(core)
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
	// A slow start can outlast the observation window or the last ls can
	// time out. Give one read its own budget. Never run the host again.
	finalRead := false
	for {
		within := time.Until(until)
		if finalRead || within <= 0 {
			finalRead, within = true, 5*time.Second
		}
		listed, err := core.JSONWithin([]string{"ls"}, within)
		if err != nil {
			if !finalRead {
				finalRead = true
				continue
			}
			return launchResult{}, launchProblem(loaded, review.host, launched, "Could not read Agents. Check there before retrying. Draft kept.")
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
			return keepAndJoin(core, review, found[0]), nil
		}
		if len(found) > 1 {
			return launchResult{}, launchUnavailable("Several agents match. Check Agents before retrying.")
		}
		if !time.Now().Before(until) && finalRead {
			break
		}
		// An early failed read followed by a successful empty one is still
		// within the original startup window.
		finalRead = false
		time.Sleep(min(100*time.Millisecond, time.Until(until)))
	}
	return launchResult{}, launchProblem(loaded, review.host, launched, "Start still unconfirmed. Check Agents before retrying. Draft kept.")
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
// squad. A further attempt must never repeat either the launch or the save.
func keepAndJoin(core *Core, review *memberReview, id string) launchResult {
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
	if keepFailure != "" {
		message += "\n" + keepFailure
	} else if review.room != nil || review.newSquad != nil {
		return (memberJoin{id: id, room: review.room}).apply(core, review)
	}
	return launchResult{id: id, message: message}
}

func (join memberJoin) apply(core *Core, review *memberReview) launchResult {
	name, id := review.name, join.id
	op := &workspaceOperation{kind: "add", room: join.room, member: &id}
	if join.room == nil {
		op = &workspaceOperation{kind: "create", name: *review.newSquad, members: []string{id}}
	}
	out, err := applyBoardMembership(core, op, nil)
	squad := op.name
	if op.room != nil {
		squad = op.room.name
	} else if created, ok := Str(Path(out.Document, "created", "squad", "roomId")); ok && uuidLike(created) {
		// The room was created even if adding its member failed.
		join.room = &roomTarget{id: created, name: squad}
	}
	if err == nil && out.Complete && join.room != nil {
		if current, ok := Str(Path(out.Document, "squad")); ok && validSquadName(current) {
			squad = current
		}
		return launchResult{id: id, room: &join.room.id, message: "Created " + name + " in " + squad + "."}
	}
	message := "Created " + name + ".\nTMT could not confirm that it joined " + squad + "."
	if err != nil {
		switch err.Code {
		case "SQUAD_ALREADY_EXISTS":
			return launchResult{message: "Created " + name + ".\nA squad named " + squad + " already exists. Check its members in Agents."}
		case "ROOM_REVISION_CONFLICT":
			return launchResult{message: "Created " + name + ".\n" + err.Message + " Check Agents for another squad."}
		}
	}
	if checked := observedMembershipText(out.Document, err); checked != "" {
		message += " " + singleLine(checked)
	} else if err != nil && err.Message != "" {
		message += " " + singleLine(err.Message)
	}
	return launchResult{id: id, message: message, join: &join}
}

func (a *boardApp) retryMemberJoin(owner *newMemberForm) {
	join, review := *owner.join, owner.review
	owner.stage, owner.readable, owner.hits = memberStageJoining, false, memberHits{}
	a.submit("Checking squad membership…", func(core *Core) func(*boardApp) {
		member, _, err := coreIdentity(core, join.id)
		var result launchResult
		switch {
		case err != nil:
			target := ""
			if join.room != nil {
				target = join.room.name
			} else {
				target = *review.newSquad
			}
			result = launchResult{join: &join, message: "Could not check " + review.name + ".\nNothing added to " + target + "."}
		case member.id != join.id || member.name != review.name:
			result = launchResult{message: "The agent changed.\nNothing was added. Check Agents."}
		default:
			result = join.apply(core, review)
		}
		return func(a *boardApp) {
			a.finishLaunch(owner, review, result, nil)
		}
	})
}
