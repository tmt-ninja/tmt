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
	savePrune saveNotice = iota
	saveReordered
	saveLanded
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
		a.placementPruneFailed = a.placementPruneFailed || notice == savePrune
		switch notice {
		case saveLanded:
			a.say("Moved " + name + ". Placement not saved: " + failure)
		default:
			a.say(failure)
		}
		return
	}
	a.workspace.Placements, a.placementPruneFailed = saved, false
	if reveal != nil {
		delete(a.workspace.FoldedMembers, *reveal)
	}
	switch notice {
	case saveReordered:
		a.say("Moved " + name + " in the Agents list.")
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
	members := placementMembers(&snapshot.Roster, room)
	if len(members) != len(order) {
		return false
	}
	admitted := map[string]bool{}
	for _, member := range members {
		admitted[member] = true
	}
	for _, entry := range order {
		if !admitted[entry.member] {
			return false
		}
	}
	return true
}

// movingKey: a lifted row takes the arrows, Enter and Esc.
func (a *boardApp) movingKey(key tui.KeyEvent) bool {
	// The leave review owns its keys while the agent stays lifted under it.
	if a.confirm != nil {
		return false
	}
	m := a.moving
	if m.awaitingRoster {
		if key.Code.Kind != tui.KeyEsc || a.tab != TabAgents || a.input != nil {
			return false
		}
		a.moving = nil
		a.say("Moved " + m.name + ". Placement not saved.")
		return true
	}
	if m.applying {
		return false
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
		default:
			return false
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
		a.moving = nil
		if samePlacementGroup(m.order.initial, m.order.draft, true, true) {
			return true
		}
		if !a.observedMemberOrder(m.source, m.order.source) {
			a.say("The member list changed. Lift the agent again.")
			return true
		}
		next := Placements{}
		for room, group := range a.workspace.Placements {
			next[room] = group
		}
		next[placementKey(m.source)] = m.order.draft
		var reveal *OpsTarget
		if parent := m.order.draft.parent(m.member); parent != nil {
			target := memberTarget(m.source, *parent)
			reveal = &target
		}
		a.savePlacement(next, reveal, saveReordered, m.name)
	default:
		return false
	}
	return true
}

// applyMove is moving.rs apply_move: a membership operation to the target group.
func (a *boardApp) applyMove() {
	m := a.moving
	rows := a.rows()
	name := m.targetName(rows)
	if sameRoom(m.source, m.target) {
		a.moving = nil
		a.say(m.name + " stays in " + name + ".")
		return
	}
	if m.order != nil {
		inTargets := false
		for _, target := range movingTargets(rows) {
			inTargets = inTargets || sameRoom(target, m.target)
		}
		if !a.observedMemberOrder(m.source, m.order.source) || !a.observedMemberOrder(m.target, m.order.initial) || !inTargets {
			a.moving = nil
			a.say("The member list changed. Lift the agent again.")
			return
		}
	}
	member := m.member
	op := &workspaceOperation{member: &member}
	switch {
	case m.target != nil:
		destination := a.workspaceRoom(*m.target)
		if destination == nil {
			a.say(name + " is no longer observed; refresh first.")
			return
		}
		// Already in the destination: the move only leaves the source, after a
		// review. (A future "also join" choice belongs beside this one.)
		if m.source != nil {
			if squad := a.rosterSquad(*m.target); squad != nil && slices.Contains(squad.Members, m.member) {
				source := a.workspaceRoom(*m.source)
				if source == nil {
					a.say("The source squad is no longer observed; refresh first.")
					return
				}
				who, from := singleLine(m.name), singleLine(source.name)
				a.confirmReviewed("Move "+who, []string{who + " is already in " + name + ".", "Moving it there removes it from " + from + ".",
					"It keeps running; its " + name + " place and history stay."}, "Leave "+from, func(a *boardApp) { a.leaveSource() })
				return
			}
		}
		op.kind, op.room = "assign", destination
		if m.source != nil {
			if op.source = a.workspaceRoom(*m.source); op.source == nil {
				a.say("The source squad is no longer observed; refresh first.")
				return
			}
			op.moveMember = true
		}
	default:
		if op.room = a.workspaceRoom(*m.source); op.room == nil {
			a.say("The source squad is no longer observed; refresh first.")
			return
		}
		op.kind = "remove"
		// Common pool leaves only the source; the agent's other squads stay.
		var others []string
		if snapshot := a.snapshot(); snapshot != nil {
			for _, squad := range squadsOf(&snapshot.Roster, m.member) {
				if squad != op.room.name {
					others = append(others, squad)
				}
			}
		}
		if len(others) > 0 {
			stays := strings.Join(others, ", ")
			m.stays = &stays
		}
	}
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

// leaveSource leaves the lifted agent's source squad: the reviewed move into
// a squad it is already in, through the same Remove the forms use (#7534).
func (a *boardApp) leaveSource() {
	m := a.moving
	if m == nil || m.applying || m.awaitingRoster || m.source == nil {
		return
	}
	source := a.workspaceRoom(*m.source)
	if source == nil {
		a.say("The source squad is no longer observed; refresh first.")
		return
	}
	stays := m.targetName(a.rows())
	m.applying, m.order, m.stays = true, nil, &stays
	member := m.member
	op := &workspaceOperation{kind: "remove", room: source, member: &member}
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
	if m.order != nil && err == nil && outcome.Complete {
		m.applying, m.awaitingRoster = false, true
		a.say("Moved " + m.name + ". Checking the landing position…")
		return
	}
	a.moving = nil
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
		case "ROOM_REVISION_CONFLICT", "SQUAD_ALREADY_EXISTS", "SQUAD_NAME_INVALID", "SQUAD_IDENTITY_NOT_SAVED", "IDENTITY_NAME_CONFLICT":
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
			target := memberTarget(m.target, m.member)
			a.workspace.Selected = &target
		}
		a.say(m.name + " left " + source + "; it stays in " + *m.stays + ".")
	case outcome.Complete:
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
