package ops

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/extstate"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Saving a lifted member (workspace/moving.rs moving_key and apply_move,
// placement.rs Save): a reorder in its group saves member-placement.json
// on the lane; a move to another group is a membership operation first.

const (
	placementFile  = "member-placement.json"
	placementLimit = 4 * 1024 * 1024
	placementRetry = "Reopen the board before moving members again."
)

type saveNotice int

const (
	saveLeft saveNotice = iota
	saveReordered
	saveLanded
	saveLinked
)

// decodePlacements is placement.rs Placements::decode.
func decodePlacements(data []byte) (Placements, error) {
	placements := Placements{}
	if data == nil {
		return placements, nil
	}
	var document struct {
		Version json.RawMessage            `json:"version"`
		Groups  map[string]json.RawMessage `json:"groups"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		return nil, err
	}
	if string(document.Version) != "1" {
		return nil, errors.New("Unsupported member placement version.")
	}
	invalid := errors.New("Invalid member placement document.")
	if document.Groups == nil {
		return nil, invalid
	}
	for room, raw := range document.Groups {
		if room != "" && !uuidLike(room) {
			return nil, invalid
		}
		var entries []struct {
			Member *string          `json:"member"`
			Parent *json.RawMessage `json:"parent"`
		}
		if err := json.Unmarshal(raw, &entries); err != nil || entries == nil && string(raw) != "[]" {
			return nil, invalid
		}
		seen := map[string]bool{}
		order := MemberOrder{}
		for _, entry := range entries {
			if entry.Member == nil || !uuidLike(*entry.Member) || seen[*entry.Member] {
				return nil, invalid
			}
			seen[*entry.Member] = true
			var parent *string
			if entry.Parent != nil && string(*entry.Parent) != "null" {
				var text string
				if json.Unmarshal(*entry.Parent, &text) != nil || !uuidLike(text) {
					return nil, invalid
				}
				parent = &text
			}
			order = append(order, placementEntry{member: *entry.Member, parent: parent})
		}
		placements[room] = order
	}
	return placements, nil
}

// encodePlacements is placement.rs Placements::encode, groups in key order.
func encodePlacements(placements Placements) []byte {
	rooms := make([]string, 0, len(placements))
	for room := range placements {
		rooms = append(rooms, room)
	}
	sort.Strings(rooms)
	groups := Obj()
	for _, room := range rooms {
		entries := []any{}
		for _, entry := range placements[room] {
			var parent any
			if entry.parent != nil {
				parent = *entry.parent
			}
			entries = append(entries, Obj("member", entry.member, "parent", parent))
		}
		groups.Set(room, entries)
	}
	return []byte(Encode(Obj("version", Num(1), "groups", groups)))
}

func samePlacementGroup(a, b MemberOrder, aOK, bOK bool) bool {
	if aOK != bOK || len(a) != len(b) {
		return false
	}
	for index := range a {
		if a[index].member != b[index].member || !sameParent(a[index].parent, b[index].parent) {
			return false
		}
	}
	return true
}

// readPlacements is Placements::load: the saved document, or none yet.
func readPlacements(root string) (Placements, string) {
	document, err := extstate.New(root, filepath.Join(root, placementFile), placementLimit, placementRetry)
	if err != nil {
		return nil, err.Error()
	}
	data, err := document.Read()
	if err != nil {
		return nil, err.Error()
	}
	placements, err := decodePlacements(data)
	if err != nil {
		return nil, err.Error()
	}
	return placements, ""
}

// writePlacements is Save::write: compare and replace only the changed
// groups, so two boards editing different squads keep each other's order.
func writePlacements(root string, expected, next Placements) (Placements, string) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err.Error()
	}
	document, err := extstate.New(root, filepath.Join(root, placementFile), placementLimit, placementRetry)
	if err != nil {
		return nil, err.Error()
	}
	var published Placements
	err = document.Update(context.Background(), func(data []byte) ([]byte, error) {
		current, err := decodePlacements(data)
		if err != nil {
			return nil, err
		}
		keys := map[string]bool{}
		for key := range expected {
			keys[key] = true
		}
		for key := range next {
			keys[key] = true
		}
		for key := range keys {
			before, hadBefore := expected[key]
			after, hasAfter := next[key]
			if samePlacementGroup(before, after, hadBefore, hasAfter) {
				continue
			}
			now, hasNow := current[key]
			if !samePlacementGroup(now, before, hasNow, hadBefore) {
				return nil, errors.New("Member placement changed. " + placementRetry)
			}
			if hasAfter {
				current[key] = after
			} else {
				delete(current, key)
			}
		}
		published = current
		return encodePlacements(current), nil
	})
	if err != nil {
		return nil, err.Error()
	}
	return published, ""
}

// savePlacement writes next over the board's placements on the lane.
func (a *boardApp) savePlacement(next Placements, reveal *OpsTarget, notice saveNotice, name string) {
	expected := a.workspace.Placements
	a.savingPlacement = true
	a.submit("Saving member placement…", func(core *Core) func(a *boardApp) {
		root, err := stateRoot(core)
		var saved Placements
		failure := ""
		if err != nil {
			failure = err.Message
		} else {
			saved, failure = writePlacements(root, expected, next)
		}
		return func(a *boardApp) { a.finishedPlacement(saved, failure, reveal, notice, name) }
	})
}

// finishedPlacement is Save::finish.
func (a *boardApp) finishedPlacement(saved Placements, failure string, reveal *OpsTarget, notice saveNotice, name string) {
	a.savingPlacement = false
	if failure != "" {
		switch notice {
		case saveLinked:
			a.say("Added a squad link for " + name + ". Placement not saved: " + failure)
		case saveLanded:
			a.say("Moved " + name + ". Placement not saved: " + failure)
		default:
			a.say(failure)
		}
		return
	}
	a.workspace.Placements = saved
	if reveal != nil {
		delete(a.workspace.FoldedMembers, *reveal)
	}
	switch notice {
	case saveReordered:
		a.say("Moved " + name + " in the Agents list.")
	case saveLinked:
		a.say(name + " joined the squad. Other links kept.")
	case saveLanded:
		a.say("Moved " + name + " and saved the landing position.")
	}
}

// observedMemberOrder: the order still has the group's observed members.
func (a *boardApp) observedMemberOrder(room *string, order MemberOrder) bool {
	snapshot := a.snapshot()
	if snapshot == nil || !completeForPlacement(&snapshot.Roster, room) {
		return false
	}
	return order.sameMembers(placementMembers(&snapshot.Roster, room))
}

// Keep the lift on the original identity. A changed list needs a new drop
// after the person has seen the draft against the current members.
func (a *boardApp) refreshLift(m *boardMoving, destinationGone bool) {
	snapshot := a.snapshot()
	if snapshot != nil && snapshot.Roster.Observation == ObservationComplete && m.source != nil && a.rosterSquad(*m.source) == nil {
		a.moving = nil
		a.say(m.name + " is no longer in this group.")
		return
	}
	current, ok := a.admittedMemberOrder(m.source)
	if !ok {
		a.refreshWanted = true
		a.say("Checking squad membership…")
		return
	}
	if current.index(m.member) < 0 {
		a.moving = nil
		a.say(m.name + " is no longer in this group.")
		return
	}
	if destinationGone {
		if m.target != nil && a.rosterSquad(*m.target) != nil {
			a.refreshWanted = true
			a.say("Checking squad membership…")
			return
		}
		m.target = m.source
		if m.order != nil {
			m.order = &movingOrder{source: current, initial: current, draft: slices.Clone(current)}
		}
		a.say("That squad is gone. Choose a destination.")
		return
	}
	m.order.source, m.order.initial = current, current
	m.order.draft = m.order.draft.admitted(placementMembers(&snapshot.Roster, m.source))
	a.say("The list changed. Check the new position.")
}

// movingKey: a lifted row takes the arrows, Enter and Esc.
func (a *boardApp) movingKey(key tui.KeyEvent) bool {
	// The leave review owns its keys while the agent stays lifted under it.
	if a.confirm != nil || a.menu != nil {
		return false
	}
	m := a.moving
	if m.awaitingRoster {
		if key.Code.Kind != tui.KeyEsc || a.tab != TabAgents || a.input != nil {
			return false
		}
		a.moving = nil
		if m.alsoJoin {
			a.say("Added a squad link for " + m.name + ". Placement not saved.")
		} else {
			a.say("Moved " + m.name + ". Placement not saved.")
		}
		return true
	}
	if m.applying {
		return true
	}
	if dialogTab(key) {
		a.moveDestinations()
		return true
	}
	if key.Code == tui.CharKey('m') && key.Modifiers == 0 {
		a.moving = nil
		return true
	}
	if m.order == nil {
		switch key.Code.Kind {
		case tui.KeyUp:
			a.stepMembershipMove(-1)
		case tui.KeyDown:
			a.stepMembershipMove(1)
		case tui.KeyEsc:
			a.moving = nil
		case tui.KeyEnter:
			a.applyMove()
		}
		return true
	}
	switch key.Code.Kind {
	case tui.KeyUp:
		a.shiftMove(shiftEarlier)
	case tui.KeyDown:
		a.shiftMove(shiftLater)
	case tui.KeyRight:
		a.shiftMove(shiftNest)
	case tui.KeyLeft:
		a.shiftMove(shiftOutdent)
	case tui.KeyEsc:
		a.moving = nil
	case tui.KeyEnter:
		if !sameRoom(m.source, m.target) {
			a.applyMove()
			return true
		}
		if samePlacementGroup(m.order.initial, m.order.draft, true, true) {
			a.moving = nil
			return true
		}
		if !a.observedMemberOrder(m.source, m.order.source) {
			a.refreshLift(m, false)
			return true
		}
		a.moving = nil
		next := a.workspace.Placements.placing(m.source, m.order.draft)
		var reveal *OpsTarget
		if parent := m.order.draft.parent(m.member); parent != nil {
			target := memberTarget(m.source, *parent)
			reveal = &target
		}
		a.savePlacement(next, reveal, saveReordered, m.name)
	}
	return true
}

// applyMove is moving.rs apply_move: a membership operation to the target group.
func (a *boardApp) applyMove() {
	m := a.moving
	if sameRoom(m.source, m.target) {
		name := m.targetName(a.rows())
		a.moving = nil
		a.say(m.name + " stays in " + name + ".")
		return
	}
	if m.order != nil {
		inTargets := false
		for _, target := range movingTargets(a.rows()) {
			inTargets = inTargets || sameRoom(target, m.target)
		}
		if !inTargets {
			a.refreshLift(m, true)
			return
		}
		// Others joined or left: the move goes on, only its exact place is gone.
		if !a.observedMemberOrder(m.source, m.order.source) || !a.observedMemberOrder(m.target, m.order.initial) {
			m.order = nil
		}
	}
	a.reviewMembership(m)
}

// Review the two rooms and links that will remain after a cross-group drop.
func (a *boardApp) reviewMembership(m *boardMoving) {
	member := m.member
	who := singleLine(m.name)
	var source, destination *roomTarget
	if m.source != nil {
		source = a.workspaceRoom(*m.source)
	}
	if m.target != nil {
		destination = a.workspaceRoom(*m.target)
	}
	if m.source != nil && (source == nil || !slices.Contains(a.rosterSquad(*m.source).Members, member)) || m.target != nil && destination == nil {
		a.refreshLift(m, true)
		return
	}
	name := "Common pool"
	if destination != nil {
		name = singleLine(destination.name)
	}
	// Only this member's links affect the review, not every room revision.
	type linkState struct{ id, name string }
	links := func(app *boardApp) []linkState {
		var linked []linkState
		for _, sq := range app.snapshot().Roster.Squads {
			if (source == nil || sq.RoomID != source.id) && slices.Contains(sq.Members, member) {
				linked = append(linked, linkState{sq.RoomID, sq.Name})
			}
		}
		return linked
	}
	reviewed := links(a)
	var stays []string
	for _, sq := range reviewed {
		stays = append(stays, singleLine(sq.name))
	}
	valid := func(app *boardApp) bool {
		for _, r := range []*roomTarget{source, destination} {
			if r != nil {
				if current := app.workspaceRoom(r.id); current == nil || current.name != r.name {
					return false
				}
			}
		}
		if source != nil && !slices.Contains(app.rosterSquad(source.id).Members, member) {
			return false
		}
		return slices.Equal(reviewed, links(app))
	}
	run := func(op *workspaceOperation) func(*boardApp) {
		return func(app *boardApp) {
			if app.moving != m || m.applying || m.awaitingRoster {
				return
			}
			if app.workspace.Selected == nil || *app.workspace.Selected != memberTarget(m.source, member) {
				app.moving = nil
				app.say("Selection changed. Nothing moved.")
				return
			}
			if !valid(app) {
				app.applyMove()
				if c := app.confirm; c != nil {
					c.lines = append([]string{"Squads changed. Check the move."}, c.lines...)
					c.state.Focus.Index = len(c.dialog().Buttons) - 1
				}
				return
			}
			m.alsoJoin = op.kind == "assign" && op.source != nil && !op.moveMember
			if op.kind == "remove" && len(stays) > 0 {
				m.stays = ptr(strings.Join(stays, ", "))
				m.order = nil
			}
			app.commitMembership(m, op)
		}
	}
	if source == nil {
		if destination != nil {
			a.confirmReviewed("Join "+name, []string{who + " joins " + name + " from Common pool.", "The same agent keeps its session and history."}, "Join squad", run(&workspaceOperation{kind: "assign", member: &member, room: destination}))
		}
		return
	}
	from := singleLine(source.name)
	if destination == nil || slices.Contains(a.rosterSquad(destination.id).Members, member) {
		lines := []string{who + " leaves " + from + ". Its timers there pause."}
		if destination != nil {
			lines = append([]string{who + " already belongs to " + name + "."}, lines...)
		}
		if len(stays) > 0 {
			lines = append(lines, "Stays in   "+strings.Join(stays, " · "))
		} else {
			lines = append(lines, "Returns to Common pool if no other squad remains.")
		}
		lines = append(lines, "The agent keeps running. History stays.")
		leave := run(&workspaceOperation{kind: "remove", room: source, member: &member})
		if destination != nil {
			a.confirmReviewed("Move "+who, lines, "Leave "+from, leave)
		} else {
			a.confirmWith("Leave "+from, lines, "Leave squad", false, leave)
		}
		return
	}
	lines := []string{from + "  →  " + singleLine(name), "", "Move        Leave " + from + " and pause its timers.", "Also join   Stay in both squads."}
	if len(stays) > 0 {
		lines = append(lines, "Unchanged   "+strings.Join(stays, " · "))
	}
	lines = append(lines, "Same agent, session and history.")
	link := workspaceOperation{kind: "assign", member: &member, source: source, room: destination}
	move := link
	move.moveMember = true
	a.confirmReviewed("Squads  /  "+who, lines, "Move", run(&move))
	a.confirm.alternative = "Also join"
	a.confirm.chooseAlternative = run(&link)
}

func (a *boardApp) commitMembership(m *boardMoving, op *workspaceOperation) {
	m.applying = true
	a.submit("Applying workspace operation…", func(core *Core) func(a *boardApp) {
		config, err := LoadConfig(core)
		var outcome Outcome
		if err == nil {
			outcome, err = applyWorkspace(core, config, op, nil)
		}
		return func(a *boardApp) { a.finishedMembershipMove(outcome, err) }
	})
}

// finishedMembershipMove says how the move ended; a display move then waits
// for the roster to show its landing before saving it.
func (a *boardApp) finishedMembershipMove(outcome Outcome, err *SquadError) {
	m := a.moving
	if m == nil || !m.applying {
		return
	}
	if err == nil && outcome.Complete && Path(outcome.Document, "alreadyMember") != nil {
		a.moving = nil
		a.say(a.appliedText(outcome.Document))
		return
	}
	if m.order != nil && err == nil && outcome.Complete {
		m.applying, m.awaitingRoster = false, true
		if m.alsoJoin {
			a.say("Added a squad link for " + m.name + ". Checking the landing position…")
		} else {
			a.say("Moved " + m.name + ". Checking the landing position…")
		}
		return
	}
	a.moving = nil
	if err == nil && outcome.Complete && !m.alsoJoin {
		a.forgetPlace(m.source, m.member)
	}
	name := "Common pool"
	if m.target != nil {
		name = *m.target
		if room := a.workspaceRoom(*m.target); room != nil {
			name = room.name
		}
	}
	switch {
	case err != nil:
		lead := "Unknown"
		switch err.Code {
		case "ROOM_REVISION_CONFLICT", "SQUAD_ALREADY_EXISTS", "SQUAD_NAME_INVALID", "SQUAD_ALREADY_MEMBER", "SQUAD_NOT_MEMBER", "NAME_NOT_FOUND", "IDENTITY_NAME_CONFLICT", "ORCH_NOT_PERMITTED", "SQUAD_LEADS_PREVIEW_CHANGED":
			lead = "Not applied"
		}
		a.say(lead + ": " + err.Message)
	case outcome.Complete && m.stays != nil:
		source := "its squad"
		if room := a.workspaceRoom(*m.source); room != nil {
			source = room.name
		}
		// Leaving the source keeps the agent selected in the squad it stays in.
		if m.target != nil {
			a.selectLanding(m)
		}
		a.say(m.name + " left " + source + "; it stays in " + *m.stays + ".")
	case outcome.Complete && m.alsoJoin:
		a.selectLanding(m)
		a.say(m.name + " also joined " + name + ". Existing squads kept.")
	case outcome.Complete:
		a.selectLanding(m)
		a.say("Moved " + m.name + " to " + name + ".")
	default:
		message, ok := Str(Path(outcome.Document, "failed", "error", "message"))
		if !ok {
			message = "some steps were not confirmed; inspect the refreshed membership"
		}
		a.say("Partially applied or unknown: " + message + ". Nothing is retried automatically.")
	}
}

// rosterSquad is the observed squad with room id.
func (a *boardApp) rosterSquad(id string) *OpsSquad {
	snapshot := a.snapshot()
	if snapshot == nil {
		return nil
	}
	for i := range snapshot.Roster.Squads {
		if snapshot.Roster.Squads[i].RoomID == id {
			return &snapshot.Roster.Squads[i]
		}
	}
	return nil
}
