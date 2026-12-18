package ops

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Orchestration writes on the action lane (orchestration/write.rs and the
// input.rs requests): every write is Core's preview first; only an
// explicit confirm applies that exact preview.

// orchAttributed mutations record who allowed or resumed: a verified agent
// caller other than the recorded person is attributed; the person is not.
var orchAttributed = []string{"route.allow", "talks.resume"}

func orchActor(core *Core) (*string, *SquadError) {
	person, err := CurrentUser(core)
	if err != nil {
		return nil, err
	}
	caller, err := CallerIdentity(core)
	if err != nil || caller == nil {
		return nil, err
	}
	if person != nil && person.ID == caller.Me.ID {
		return nil, nil
	}
	return &caller.Me.ID, nil
}

// orchPreview asks Core for the effect of mutation.
func (a *boardApp) orchPreview(title string, mutation *Object) {
	a.submit("", func(core *Core) func(*boardApp) {
		kind, _ := Str(mutation.Get("kind"))
		var preview any
		var err *SquadError
		if slices.Contains(orchAttributed, kind) {
			var actor *string
			if actor, err = orchActor(core); err == nil && actor != nil {
				mutation.Set("actorId", *actor)
			}
		}
		if err == nil {
			preview, err = core.API("orchestration.write", Obj("phase", "preview", "mutation", mutation))
		}
		return func(a *boardApp) { a.orchPreviewed(title, mutation, preview, err) }
	})
}

func (a *boardApp) orchPreviewed(title string, mutation *Object, preview any, err *SquadError) {
	if a.orch.form != nil {
		a.orch.form.waiting = false
	}
	if err != nil && a.ownerConflict(err, mutation) {
		return
	}
	if err != nil {
		a.orchFailed(err)
		return
	}
	names := map[string]string{}
	if snapshot := a.orch.snapshot(); snapshot != nil {
		for _, member := range snapshot.document.members {
			names[member.identityID] = member.name
		}
	}
	lines := orchPreviewLines(preview, func(id string) string {
		if name, ok := names[id]; ok {
			return name
		}
		return id
	})
	// The button names what it does.
	action := "Apply"
	switch kind, _ := Str(Path(preview, "mutation", "kind")); {
	case kind == "talks.resume":
		action = "Release"
	case kind == "route.allow":
		action = "Allow once"
	case kind == "focus.set":
		action = "Focus"
	case kind == "focus.clear":
		action = "End focus"
	case kind == "plan.add":
		action = "Save"
	case kind == "plan.rm":
		action = "Delete"
	case kind == "plan.set" && strings.HasPrefix(title, "Turn on"):
		action = "Turn on"
	case kind == "plan.set" && strings.HasPrefix(title, "Turn off"):
		action = "Turn off"
	case kind == "plan.set":
		action = "Save"
	}
	// Outside the rule's hours the impact can be empty. Show the
	// actual reviewed candidate as well, including its future scope.
	if candidate := Path(preview, "mutation", "candidate"); candidate != nil && action == "Save" {
		if snap := a.orch.snapshot(); snap != nil {
			if zone, err := time.LoadLocation(snap.document.timeZone); err == nil {
				row := readOrchPlanRow(candidate, snap.document.members, zone)
				lines = append([]string{singleLine(row.name), "To    " + singleLine(row.who), "When  " + singleLine(row.when) + " · " + snap.document.timeZone, "Sets  " + singleLine(row.sets), ""}, lines...)
			}
		}
	}
	apply := func(a *boardApp) { a.orchApply(preview) }
	// A reviewed rule edit opens on Save; every other confirm on Cancel.
	if action == "Save" {
		a.confirmReviewed(title, lines, action, apply)
	} else {
		a.confirmWith(title, lines, action, false, apply)
	}
}

// orchApply applies exactly the preview the person confirmed.
func (a *boardApp) orchApply(preview any) {
	editor := a.orch.form
	if editor != nil && editor.shown {
		editor.waiting = true
	} else {
		editor = nil
	}
	a.submit("Applying rule change…", func(core *Core) func(*boardApp) {
		result, err := core.API("orchestration.write", Obj("phase", "apply", "mutation", Path(preview, "mutation"),
			"expectedConfigurationRevision", Path(preview, "configurationRevision"), "previewAtMs", Path(preview, "previewAtMs"),
			"previewDigest", Path(preview, "previewDigest"), "consent", true))
		return func(a *boardApp) {
			if editor != nil {
				editor.waiting = false
			}
			if err != nil {
				if !a.ownerConflict(err, Path(preview, "mutation")) {
					a.orchFailed(err)
				}
				return
			}
			if a.ownerApplied(preview, result) {
				return
			}
			notice := "Orchestration saved"
			switch kind, _ := Str(Path(preview, "mutation", "kind")); kind {
			case "plan.add":
				notice = "Rule added"
			case "plan.set":
				notice = "Rule saved"
			case "plan.rm":
				notice = "Rule deleted"
			case "talks.resume":
				notice = "Held talk released"
			}
			if strings.HasPrefix(notice, "Rule") && editor != nil && a.orch.form == editor {
				a.orch.form = nil
			}
			a.say(notice)
			a.orch.requested = nil
		}
	})
}

func (a *boardApp) orchFailed(err *SquadError) {
	text := err.Message
	if err.Code == "ORCH_CONFLICT" {
		text = "Orchestration changed since the preview; nothing was saved. Try again."
	}
	a.notice = &boardNotice{text: a.noticeNames(text), failed: true}
}

// orchPreviewLines is what the confirm shows for a preview: Core's own
// effect, never a local guess.
func orchPreviewLines(preview any, name func(string) string) []string {
	var lines []string
	kind, _ := Str(Path(preview, "mutation", "kind"))
	if kind == "talks.resume" {
		releases, _ := U64(Path(preview, "releases"))
		held, _ := Arr(Path(preview, "held"))
		lines = append(lines, fmt.Sprintf("Releases %d of %d held messages.", releases, len(held)))
		if releases < uint64(len(held)) {
			lines = append(lines, "Expired held messages stay unsent.")
		}
		lines = append(lines, "They go out through normal delivery; the pair's hour restarts.")
		return append(lines, "Running work is never interrupted.")
	}
	changes, _ := Arr(Path(preview, "changes"))
	if len(changes) == 0 {
		lines = append(lines, "No member's effective policy changes at this time.")
	}
	plan := kind == "plan.add" || kind == "plan.set" || kind == "plan.rm"
	if plan {
		lines = append(lines, "Affects "+orchPlural(len(changes), "agent"))
	}
	for _, change := range changes[:min(len(changes), 8)] {
		id, ok := Str(Path(change, "identityId"))
		if !ok {
			id = "?"
		}
		var fields []string
		items, _ := Arr(Path(change, "fields"))
		for _, item := range items {
			if field, ok := Str(item); ok {
				fields = append(fields, field)
			}
		}
		if !plan {
			lines = append(lines, name(id)+" · "+strings.Join(fields, ", "))
			continue
		}
		member := func(phase string) any {
			members, _ := Arr(Path(preview, phase, "members"))
			for _, member := range members {
				if memberID, _ := Str(Path(member, "identityId")); memberID == id {
					return member
				}
			}
			return nil
		}
		before, after := member("before"), member("after")
		for _, field := range fields {
			label := func(view any) string {
				if view == nil || !orchHasKey(Path(view, "effective", field), "value") {
					return "—"
				}
				return orchFieldValue(field, Path(view, "effective", field, "value"))
			}
			lines = append(lines, fmt.Sprintf("%s · %s: %s → %s", name(id), field, label(before), label(after)))
		}
	}
	if len(changes) > 8 {
		lines = append(lines, fmt.Sprintf("… and %d more members", len(changes)-8))
	}
	return append(lines, "Running work is never interrupted.")
}

// orchRequest starts a write control's preview; false when it does not
// apply here.
func (a *boardApp) orchRequest(name string) bool {
	state := &a.orch
	snapshot := state.snapshot()
	if snapshot == nil {
		return false
	}
	member := func(id *string) *orchMember {
		for i := range snapshot.document.members {
			if id != nil && snapshot.document.members[i].identityID == *id {
				return &snapshot.document.members[i]
			}
		}
		return nil
	}
	writes := name == "AllowOnce" || name == "FocusHour" || name == "EndFocus" || name == "ReleaseHeld" || name == "PlanToggle"
	if writes && (!state.followNow || state.failure != nil || state.unavailable) {
		a.say("Return to Now and refresh before changing delivery.")
		return true
	}
	if writes && !snapshot.writes {
		a.say("This Core does not offer Orchestration changes.")
		return true
	}
	now := uint64(time.Now().UnixMilli())
	switch name {
	case "AllowOnce":
		from, to := member(state.selected), member(state.target)
		if state.section == sectionMatrix {
			from, to = a.matrixSelected()
		}
		if from == nil || to == nil {
			return false
		}
		route := snapshot.sending.route(from.identityID, to.identityID)
		if route == nil {
			return false
		}
		if route.verdict != verdictBlocked {
			a.say(from.name + " may already message " + to.name + "; nothing to allow.")
			return true
		}
		// Until the sender's current slot ends, at most 24 hours.
		until := now + 86_400_000
		if from.nextChangeAtMS != nil {
			until = min(until, *from.nextChangeAtMS)
		}
		a.orchPreview("Allow "+from.name+" → "+to.name+" once", Obj("kind", "route.allow", "fromId", from.identityID, "toId", to.identityID, "untilMs", Num(until)))
	case "PlanToggle":
		if state.planSelection == nil {
			return false
		}
		for _, plan := range snapshot.document.plans {
			if id, _ := Str(Path(plan, "id")); id == *state.planSelection {
				enabled, _ := Bool(Path(plan, "enabled"))
				candidate := plan.(*Object).Clone()
				candidate.Set("enabled", !enabled)
				word := "on"
				if enabled {
					word = "off"
				}
				title, ok := Str(Path(plan, "name"))
				if !ok {
					title = "?"
				}
				a.orchPreview("Turn "+word+" "+title, Obj("kind", "plan.set", "plan", id, "candidate", candidate))
				return true
			}
		}
		return false
	case "FocusHour", "EndFocus":
		var who *orchMember
		if selected := a.workspace.Selected; selected != nil && selected.Kind == TargetMember && a.selectionVisible() {
			who = member(&selected.Identity)
		}
		if state.section == sectionMatrix {
			who, _ = a.matrixSelected()
		}
		if who == nil {
			a.say("Select an agent before changing focus.")
			return true
		}
		if name == "FocusHour" {
			a.orchPreview("Focus "+who.name+" for one hour", Obj("kind", "focus.set", "identityId", who.identityID, "startMs", Num(now), "endMs", Num(now+3_600_000)))
		} else {
			a.orchPreview("End "+who.name+"'s focus", Obj("kind", "focus.clear", "identityId", who.identityID))
		}
	case "ReleaseHeld":
		var x, y *orchMember
		if state.section == sectionMatrix {
			if state.matrix.header != matrixHeaderNone || !state.followNow {
				a.say("Select a current route to release messages.")
				return true
			}
			x, y = a.matrixSelected()
		} else {
			x, y = member(state.selected), member(state.target)
		}
		if x == nil || y == nil {
			return false
		}
		if pair := snapshot.sending.pair(x.identityID, y.identityID); pair == nil || !pair.held {
			a.say("Nothing is held between " + x.name + " and " + y.name + ".")
			return true
		}
		a.orchPreview("Release held "+x.name+" ⇄ "+y.name, Obj("kind", "talks.resume", "aId", x.identityID, "bId", y.identityID))
	default:
		return false
	}
	return true
}

// matrixAllow is a on a restricted cell: allow it for 1 or 4 hours, or
// until the deciding rule's slot ends (route_matrix.rs matrix_allow).
func (a *boardApp) matrixAllow() {
	state := &a.orch
	snapshot := state.snapshot()
	if snapshot == nil || !snapshot.writes || state.failure != nil || state.unavailable || !state.followNow {
		a.say("Current route rules are unavailable.")
		return
	}
	from, to := a.matrixSelected()
	restricted, _ := a.matrixActions()
	if from == nil || state.matrix.header != matrixHeaderNone || !restricted {
		a.say("Select a restricted route.")
		return
	}
	route := snapshot.sending.route(from.identityID, to.identityID)
	now := uint64(time.Now().UnixMilli())
	limit := now + 86_400_000
	title := "Allow " + from.name + " → " + to.name
	var entries []boardMenuEntry
	add := func(key, label string, until uint64) {
		entries = append(entries, boardMenuEntry{key: key, label: label, kind: choiceAction,
			id: fmt.Sprintf("matrix-allow:%s:%s:%d", from.identityID, to.identityID, until)})
	}
	add("1", "1 hour", now+3_600_000)
	add("4", "4 hours", now+14_400_000)
	if route != nil && route.grantUntilMS == nil && route.policy.slot != nil && route.policy.slot.endMS > now {
		end := min(route.policy.slot.endMS, limit)
		add("u", "Until "+snapshot.clockTime(end)+" · "+snapshot.document.sourceLabel(route.policy), end)
	}
	a.menu = &boardMenu{title: title + " · expires automatically (no revoke)", entries: entries}
}

// matrixAllowChosen previews the chosen allowance.
func (a *boardApp) matrixAllowChosen(choice string) {
	var from, to string
	var until uint64
	parts := strings.Split(choice, ":")
	if len(parts) != 3 {
		return
	}
	from, to = parts[0], parts[1]
	if _, err := fmt.Sscan(parts[2], &until); err != nil {
		return
	}
	names := map[string]string{}
	if snapshot := a.orch.snapshot(); snapshot != nil {
		for _, member := range snapshot.document.members {
			names[member.identityID] = member.name
		}
	}
	a.orchPreview("Allow "+names[from]+" → "+names[to], Obj("kind", "route.allow", "fromId", from, "toId", to, "untilMs", Num(until)))
}
