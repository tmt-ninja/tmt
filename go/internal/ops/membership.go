package ops

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// Squad membership writes (membership.rs): init, add, set, and me (main.rs).

const metadataEntryLimit = 64

// Outcome is a command document and whether every step completed.
type Outcome struct {
	Document *Object
	Complete bool
}

func done(document *Object) Outcome { return Outcome{document, true} }

type resolved struct{ id, name string }

func coreIdentity(core *Core, name string) (resolved, any, *SquadError) {
	shown, err := core.JSON("identity", "show", name)
	if err != nil {
		return resolved{}, nil, err
	}
	record := Path(shown, "identity")
	id, idOK := Str(Path(record, "id"))
	display, nameOK := Str(Path(record, "name"))
	if !idOK || !nameOK {
		return resolved{}, nil, unavailable("tmt identity show returned no identity.")
	}
	return resolved{id, display}, record, nil
}

func memberFields(core *Core, squad *Squad, id string) (map[string]string, *SquadError) {
	listed, err := core.JSON("identity", "meta", "list", "--identity", id)
	if err != nil {
		return nil, err
	}
	fields := map[string]string{}
	if metadata, ok := Path(listed, "metadata").(*Object); ok {
		for _, key := range metadata.Keys() {
			field, prefixed := strings.CutPrefix(key, squad.Prefix())
			if value, ok := Str(metadata.Get(key)); prefixed && ok {
				fields[field] = value
			}
		}
	}
	return fields, nil
}

func recordLead(core *Core, squad *Squad, id string, lead bool) *SquadError {
	value := "false"
	if lead {
		value = "true"
	}
	_, err := core.JSON("identity", "meta", "set", squad.Prefix()+leadMarker, value, "--identity", id)
	return err
}

// SetUserName writes Core's user.name and reads back the identity.
func SetUserName(core *Core, name string) (*Me, *SquadError) {
	if err := setName(core, name); err != nil {
		return nil, err
	}
	me, err := CurrentUser(core)
	if err != nil {
		return nil, err
	}
	if me == nil {
		return nil, unavailable("Core could not resolve the user name that was just set.")
	}
	return me, nil
}

// InitSquad creates squad-<name> unless it exists, optionally naming you.
func InitSquad(core *Core, name string, me *string) (Outcome, *SquadError) {
	if !validSquadName(name) {
		return Outcome{}, squadNameInvalid(name)
	}
	var chosen any
	if me != nil {
		user, err := SetUserName(core, *me)
		if err != nil {
			return Outcome{}, err
		}
		chosen = user.Name
	}
	room := roomName(name)
	created := false
	shown, err := core.JSON("room", "show", room)
	if err != nil {
		if err.Code != "ROOM_NOT_FOUND" {
			return Outcome{}, err
		}
		if shown, err = core.JSON("room", "create", room); err != nil {
			return Outcome{}, err
		}
		created = true
	}
	return done(Obj("squad", Obj("name", name, "roomId", Path(shown, "room", "id")), "created", created, "me", chosen)), nil
}

// MeCommand shows who "you" are, or sets Core's user.name.
func MeCommand(core *Core, name *string) (Outcome, *SquadError) {
	shown := func(me *Me) any {
		if me == nil {
			return nil
		}
		return Obj("id", me.ID, "name", me.Name)
	}
	if name != nil {
		user, err := SetUserName(core, *name)
		if err != nil {
			return Outcome{}, err
		}
		return done(Obj("action", "set", "me", shown(user), "source", "recorded")), nil
	}
	you, source, err := ResolveYou(core)
	if err != nil {
		return Outcome{}, err
	}
	var sourceValue any
	if you != nil {
		sourceValue = string(source)
	}
	return done(Obj("action", "show", "me", shown(you), "source", sourceValue)), nil
}

func errorObject(err *SquadError) *Object { return Obj("code", err.Code, "message", err.Message) }

// AddMembers joins identities to the squad, giving new members the layout's first state.
func AddMembers(core *Core, squad *Squad, layout Layout, names []string) (Outcome, *SquadError) {
	stateKey, err := squad.Key("state")
	if err != nil {
		return Outcome{}, err
	}
	roster, _, err := squad.RosterSnapshot(core, false)
	if err != nil {
		return Outcome{}, err
	}
	joined := map[string]bool{}
	for _, member := range roster {
		joined[member.ID] = true
	}
	user, err := CurrentUser(core)
	if err != nil {
		return Outcome{}, err
	}
	complete := true
	var results []any
	for _, name := range names {
		result, err := func() (*Object, *SquadError) {
			member, _, err := coreIdentity(core, name)
			if err != nil {
				return nil, err
			}
			if user != nil && user.ID == member.id {
				return nil, hintedError("SQUAD_MEMBER_IS_USER", "'"+member.name+"' is you (Core's user.name), not an agent.", " ", "Set another name with tmt ops squad me <name> first.")
			}
			current, err := memberFields(core, squad, member.id)
			if err != nil {
				return nil, err
			}
			already := joined[member.id]
			var marker *bool
			if value, ok := current[leadMarker]; ok {
				lead := value == "true"
				marker = &lead
			}
			// Mask a new member's old lead data before it joins.
			if !already && leadFromFields(current, marker) {
				if err := recordLead(core, squad, member.id, false); err != nil {
					return nil, err
				}
			}
			if _, err := core.JSON("room", "join", squad.RoomID, "--identity", member.id); err != nil {
				return nil, err
			}
			joined[member.id] = true
			var initial any
			if states := layout.States(); len(states) > 0 {
				if _, has := current["state"]; !has {
					initial = states[0]
					if _, err := core.JSON("identity", "meta", "set", stateKey, states[0], "--identity", member.id); err != nil {
						return nil, err
					}
				}
			}
			return Obj("name", member.name, "id", member.id, "added", !already, "stateSet", initial), nil
		}()
		if err != nil {
			complete = false
			result = Obj("name", name, "error", errorObject(err))
		}
		results = append(results, result)
	}
	return Outcome{Obj("squad", squad.Name, "results", results), complete}, nil
}

type fieldChange struct {
	key, value string
	clear      bool
}

func parseFieldChange(squad *Squad, pair string) (fieldChange, *SquadError) {
	field, value, ok := strings.Cut(pair, "=")
	if !ok {
		return fieldChange{}, newError("SQUAD_FIELD_INVALID", "Expected field=value, got '"+pair+"'.")
	}
	key, err := squad.Key(field)
	if err != nil {
		return fieldChange{}, err
	}
	if value == "" {
		return fieldChange{key: key, clear: true}, nil
	}
	if field == "note" {
		return fieldChange{}, hintedError("SQUAD_NOTE_RETIRED", "The per-member note is retired", "; use ",
			"tmt notes path --identity <member> for the member's notebook, task= for what the member is doing, and pending= for what it waits on you for (note= still clears an old value).")
	}
	if len(value) > 1024 || strings.IndexFunc(value, isControl) >= 0 {
		return fieldChange{}, newError("SQUAD_FIELD_INVALID", "Field '"+field+"' must be one line of at most 1024 bytes.")
	}
	return fieldChange{key: key, value: value}, nil
}

// SetFields writes or clears a member's squad fields in order.
func SetFields(core *Core, squad *Squad, name string, pairs []string) (Outcome, *SquadError) {
	var changes []fieldChange
	for _, pair := range pairs {
		change, err := parseFieldChange(squad, pair)
		if err != nil {
			return Outcome{}, err
		}
		changes = append(changes, change)
	}
	member, _, err := coreIdentity(core, name)
	if err != nil {
		return Outcome{}, err
	}
	members, err := squad.Members(core, false)
	if err != nil {
		return Outcome{}, err
	}
	var existing *Member
	for _, candidate := range members {
		if candidate.ID == member.id {
			existing = candidate
			break
		}
	}
	if existing == nil {
		return Outcome{}, newError("SQUAD_NOT_MEMBER", "'"+member.name+"' is not in squad "+squad.Name+"; add it first.")
	}
	role, err := squad.Key("role")
	if err != nil {
		return Outcome{}, err
	}
	changesLead := false
	for _, change := range changes {
		if change.key == role && (change.clear && existing.IsLead() || !change.clear && (change.value == "lead") != existing.IsLead()) {
			changesLead = true
		}
	}
	// Persist derived leadership before a role write could change it.
	if existing.LeadMarker == nil && changesLead {
		if err := recordLead(core, squad, member.id, existing.IsLead()); err != nil {
			return Outcome{}, err
		}
	}
	applied := []any{}
	for index, change := range changes {
		var err *SquadError
		if change.clear {
			_, err = core.JSON("identity", "meta", "rm", change.key, "--identity", member.id)
		} else {
			_, err = core.JSON("identity", "meta", "set", change.key, change.value, "--identity", member.id)
		}
		if err != nil {
			rest := make([]any, 0, len(pairs)-index-1)
			for _, pair := range pairs[index+1:] {
				rest = append(rest, pair)
			}
			return Outcome{Obj("squad", squad.Name, "member", member.name, "applied", applied,
				"failed", Obj("key", change.key, "error", errorObject(err)), "notAttempted", rest), false}, nil
		}
		applied = append(applied, change.key)
	}
	return done(Obj("squad", squad.Name, "member", member.name, "applied", applied)), nil
}

func fieldName(key string) string {
	if i := strings.LastIndexByte(key, '.'); i >= 0 {
		return key[i+1:]
	}
	return key
}

func joinStrings(values any, each func(string) string) string {
	items, _ := Arr(values)
	var out []string
	for _, item := range items {
		if text, ok := item.(string); ok {
			out = append(out, each(text))
		}
	}
	return strings.Join(out, ", ")
}

func doneLine(term clistyle.Terminal, text string) string {
	var b strings.Builder
	clistyle.WriteSuccess(&b, term, text)
	return b.String()
}

func meText(document any, term clistyle.Terminal) string {
	name, _ := Str(Path(document, "me", "name"))
	action, _ := Str(Path(document, "action"))
	source, _ := Str(Path(document, "source"))
	switch {
	case action == "set":
		return doneLine(term, "You are "+name+" (user.name in Core)")
	case source == "recorded":
		return "You are " + name + " (user.name in Core).\n"
	case source == "pane":
		return "You are " + name + ": this pane's saved identity. Core has no user name.\n"
	}
	var b strings.Builder
	b.WriteString("Core has no user name for you, and this pane has no saved identity.\n")
	clistyle.WriteHint(&b, term, "tmt ops squad me <name>")
	return b.String()
}

// membershipText is main.rs human for init, me, add and set.
func membershipText(command string, document any, term clistyle.Terminal) string {
	text := func(path ...string) string { s, _ := Str(Path(document, path...)); return s }
	switch command {
	case "init":
		name := text("squad", "name")
		you := ""
		if me, ok := Str(Path(document, "me")); ok {
			you = "; you are " + me
		}
		if created, _ := Path(document, "created").(bool); created {
			return doneLine(term, "Created squad "+name+" (room squad-"+name+")"+you)
		}
		return "Squad " + name + " already exists (room squad-" + name + ")" + you + ".\n"
	case "me":
		return meText(document, term)
	case "lead":
		return leadText(document, term)
	case "delete":
		return deleteText(document)
	case "rename":
		if status, _ := Str(Path(document, "ownedStatus")); status == "Applied" {
			return doneLine(term, "Renamed squad "+text("old")+" to "+text("new")+" (room "+text("roomId")+")")
		}
		return ""
	case "add":
		var b strings.Builder
		results, _ := Arr(Path(document, "results"))
		for _, result := range results {
			if result.(*Object).Has("error") {
				continue
			}
			state := ""
			if value, ok := Str(Path(result, "stateSet")); ok {
				state = " (state " + value + ")"
			}
			name, _ := Str(Path(result, "name"))
			if added, _ := Path(result, "added").(bool); !added {
				b.WriteString(clistyle.Escape(name) + " is already in squad " + text("squad") + state + ".\n")
				continue
			}
			b.WriteString(doneLine(term, "Added "+name+" to squad "+text("squad")+state))
		}
		return b.String()
	case "rm":
		if Path(document, "removed") == nil {
			return ""
		}
		suffix := ""
		if cleared := joinStrings(Path(document, "cleared"), fieldName); cleared != "" {
			suffix = "; cleared " + cleared
		}
		return doneLine(term, "Removed "+text("removed", "name")+" from squad "+text("squad")+suffix)
	case "set":
		applied := joinStrings(Path(document, "applied"), fieldName)
		if applied == "" {
			return ""
		}
		return doneLine(term, "Set "+applied+" on "+text("member"))
	}
	return ""
}

// membershipFailures are main.rs human_failures for add and set.
func membershipFailures(command string, document any) [][2]string {
	message := func(value any) string { s, _ := Str(Path(value, "message")); return s }
	var failures [][2]string
	switch command {
	case "lead":
		if status, _ := Str(Path(document, "coreLeads", "status")); status != "" && status != "applied" {
			message, _ := Str(Path(document, "coreLeads", "message"))
			hint, _ := Str(Path(document, "coreLeads", "command"))
			if hint != "" {
				message = strings.TrimSuffix(message, ": "+hint)
			}
			failures = append(failures, [2]string{message, hint})
		}
	case "add":
		results, _ := Arr(Path(document, "results"))
		for _, result := range results {
			if object := result.(*Object); object.Has("error") {
				name, _ := Str(object.Get("name"))
				failures = append(failures, [2]string{"Could not add " + name + ": " + message(object.Get("error")), ""})
			}
		}
	case "rename":
		if object, ok := document.(*Object); ok && object.Has("failed") {
			status, ok := Str(object.Get("roomStatus"))
			if !ok {
				status = "Unknown"
			}
			repair, _ := Str(object.Get("repair"))
			failures = append(failures, [2]string{"Room rename " + status + "; Ops namespaces incomplete: " + message(Path(object, "failed", "error")), repair})
		}
	case "rm":
		if object, ok := document.(*Object); ok && object.Has("failed") {
			status, ok := Str(Path(object, "failed", "status"))
			if !ok {
				status = "Unknown"
			}
			stage, ok := Str(Path(object, "failed", "stage"))
			if !ok {
				stage = "unknown stage"
			}
			paused := ""
			if names := joinStrings(object.Get("pausedTimers"), func(s string) string { return s }); names != "" {
				paused = " Timers " + names + " are paused."
			}
			failures = append(failures, [2]string{"Removal " + status + " at " + stage + ": " + message(Path(object, "failed", "error")) + paused + " Refresh membership before another attempt.", ""})
		}
	case "set":
		if object, ok := document.(*Object); ok && object.Has("failed") {
			member, _ := Str(object.Get("member"))
			key, _ := Str(Path(object, "failed", "key"))
			skipped := ""
			rest, _ := Arr(object.Get("notAttempted"))
			var words []string
			for _, item := range rest {
				if word, ok := item.(string); ok {
					words = append(words, word)
				}
			}
			if len(words) > 0 {
				skipped = "tmt ops squad set " + member + " " + strings.Join(words, " ")
			}
			failures = append(failures, [2]string{"Could not set " + fieldName(key) + " on " + member + ": " + message(Path(object, "failed", "error")), skipped})
		}
	}
	return failures
}

func leadText(document any, term clistyle.Terminal) string {
	object, _ := document.(*Object)
	rights := ""
	switch publication := object.Get("coreLeads"); Path(publication, "status") {
	case "applied":
		message, _ := Str(Path(publication, "message"))
		rights = message + "\n"
		if note := savedNote(object); note != "" {
			rights += note + "\n"
		}
	case "preview":
		preview, err := leadsPreviewFrom(publication)
		if err != nil {
			return ""
		}
		return preview.Text() + "\n"
	default:
		return ""
	}
	text := func(path ...string) string { s, _ := Str(Path(document, path...)); return s }
	replacedList, _ := Arr(object.Get("replaced"))
	replaced := joinStrings(object.Get("replaced"), func(s string) string { return s })
	retained := ""
	switch {
	case replaced == "":
	case len(replacedList) == 1:
		retained = "; " + replaced + " remains a member"
	default:
		retained = "; " + replaced + " remain members"
	}
	if object.Get("lead") == nil {
		return doneLine(term, "Squad "+text("squad")+" has no lead"+retained) + rights
	}
	suffix := ""
	if replaced != "" {
		suffix = " (replaces " + replaced + retained + ")"
	}
	return doneLine(term, text("lead", "name")+" leads squad "+text("squad")+suffix) + rights
}

// RemoveMember pauses the member's timers, leaves the room, and clears its squad fields.
func RemoveMember(core *Core, squad *Squad, name string) (Outcome, *SquadError) {
	member, _, err := coreIdentity(core, name)
	if err != nil {
		return Outcome{}, err
	}
	stepDown, err := planStepDown(core, squad, member, "take "+member.name+", the lead, out of "+squad.Name,
		ShellLine([]string{"tmt", "ops", "squad", "rm", member.name, "--squad", squad.Name}))
	if err != nil {
		return Outcome{}, err
	}
	paused, _, leaveErr, err := withDeparturePause(core, squad.RoomID, member.id, func() (any, *SquadError) {
		if stepDown != nil {
			if _, _, err := stepDown.apply(core); err != nil {
				return nil, err
			}
		}
		return core.JSON("room", "leave", squad.RoomID, "--identity", member.id)
	})
	if err != nil {
		return Outcome{}, err
	}
	return finishRemove(core, squad, member, paused, leaveErr), nil
}

// finishRemove reports a leave and clears the member's squad fields after it.
func finishRemove(core *Core, squad *Squad, member resolved, paused []any, leaveErr *SquadError) Outcome {
	cleared := []any{}
	document := Obj("squad", squad.Name, "removed", nil, "cleared", cleared, "pausedTimers", paused)
	if leaveErr != nil {
		return removalFailed(document, "membership", leaveErr)
	}
	document.Set("removed", Obj("id", member.id, "name", member.name))
	fields, err := memberFields(core, squad, member.id)
	if err != nil {
		return removalFailed(document, "metadata read", err)
	}
	for _, field := range sortedKeys(fields) {
		if _, err := core.JSON("identity", "meta", "rm", squad.Prefix()+field, "--identity", member.id); err != nil {
			return removalFailed(document, "metadata clear", err)
		}
		cleared = append(cleared, field)
		document.Set("cleared", cleared)
	}
	return done(document)
}

// removalFailed reports where removal stopped; lost transport is Unknown, not Not applied.
func removalFailed(document *Object, stage string, err *SquadError) Outcome {
	status := "Not applied"
	if err.Code == "SQUAD_CORE_UNAVAILABLE" || err.Code == "STORAGE_UNAVAILABLE" {
		status = "Unknown"
	}
	document.Set("failed", Obj("stage", stage, "status", status, "error", errorObject(err)))
	return Outcome{document, false}
}
