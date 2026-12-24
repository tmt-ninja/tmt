package ops

import (
	"sort"
	"strings"
)

// The leads Core admits, as a preview that Core answers with the real caller
// before anything is written, and its approved apply. lead_change.go joins it
// with the squad's own record so both change or neither does.

func leadsInvalid(message string) *SquadError {
	return newError("SQUAD_LEADS_PREVIEW_INVALID", message)
}

// LeadsPreview is a validated Core leads preview with before and after rows.
type LeadsPreview struct{ document *Object }

func leadsPreviewFrom(value any) (*LeadsPreview, *SquadError) {
	raw := Path(value, "preview")
	_, revisionOK := U64(Path(raw, "configurationRevision"))
	_, atOK := U64(Path(raw, "previewAtMs"))
	digest, _ := Str(Path(raw, "previewDigest"))
	_, idsOK := Arr(Path(raw, "mutation", "identityIds"))
	_, beforeOK := Arr(Path(value, "before"))
	_, afterOK := Arr(Path(value, "after"))
	status, _ := Str(Path(value, "status"))
	consent, _ := Path(raw, "requiresConsent").(bool)
	kind, _ := Str(Path(raw, "mutation", "kind"))
	object, isObject := value.(*Object)
	if !isObject || status != "preview" || Encode(Path(raw, "schemaVersion")) != "1" || !consent || kind != "leads.set" ||
		!idsOK || !revisionOK || !atOK || digest == "" || !beforeOK || !afterOK {
		return nil, leadsInvalid("tmt gave an incomplete answer about who may lead. Nothing was changed; try again.")
	}
	return &LeadsPreview{mustClone(object)}, nil
}

func (p *LeadsPreview) rows() (before, after []any) {
	before, _ = Arr(p.document.Get("before"))
	after, _ = Arr(p.document.Get("after"))
	return
}

func containsIdentity(rows []any, id any) bool {
	for _, row := range rows {
		if Equal(Path(row, "identityId"), id) {
			return true
		}
	}
	return false
}

// moved are the names that gain and lose a lead's rights.
func (p *LeadsPreview) moved() (gained, lost []string) {
	before, after := p.rows()
	differ := func(from, against []any) (names []string) {
		for _, row := range from {
			if containsIdentity(against, Path(row, "identityId")) {
				continue
			}
			name, ok := Str(Path(row, "name"))
			if !ok {
				// A removed agent has no name and no rights left to lose.
				continue
			}
			names = append(names, name)
		}
		return names
	}
	return differ(after, before), differ(before, after)
}

// Text says who gains and loses a lead's rights.
func (p *LeadsPreview) Text() string {
	gained, lost := p.moved()
	var lines []string
	if len(gained) > 0 {
		lines = append(lines, "Gets a lead's rights: "+strings.Join(gained, ", "))
	}
	if len(lost) > 0 {
		lines = append(lines, "Loses a lead's rights: "+strings.Join(lost, ", "))
	}
	if len(lines) == 0 {
		lines = append(lines, "Everyone keeps the rights they have.")
	}
	if _, after := p.rows(); len(after) == 0 {
		lines = append(lines, "No squad has a lead after this. Only the user can choose the next one.")
	}
	return strings.Join(lines, "\n")
}

// applied is the published document of an update Core holds.
func (p *LeadsPreview) applied() *Object {
	return mustClone(p.document).Set("status", "applied").Set("message", p.Text())
}

func (p *LeadsPreview) apply(core *Core) (*Object, *SquadError) {
	raw := Path(p.document, "preview")
	result, err := core.API("orchestration.write", Obj("phase", "apply", "mutation", Path(raw, "mutation"),
		"expectedConfigurationRevision", Path(raw, "configurationRevision"), "previewAtMs", Path(raw, "previewAtMs"),
		"previewDigest", Path(raw, "previewDigest"), "consent", true))
	if err != nil {
		return nil, err
	}
	consent, consentOK := Path(result, "requiresConsent").(bool)
	_, revisionOK := U64(Path(result, "configurationRevision"))
	_, changedOK := Path(result, "changed").(bool)
	if Encode(Path(result, "schemaVersion")) != "1" || !consentOK || consent || !revisionOK || !changedOK || !Equal(Path(result, "preview"), raw) {
		return nil, leadsInvalid("tmt did not confirm the new leads.")
	}
	return p.applied().Set("result", result), nil
}

// leadChange is who would lead one squad. A squad that does not exist yet has
// no room.
type leadChange struct {
	room  string
	leads []resolved
}

// leadIntent is Core's leads list as every squad's leads with change applied.
func leadIntent(core *Core, change leadChange) (*Object, []any, *SquadError) {
	listed, err := core.JSON("room", "list")
	if err != nil {
		return nil, nil, err
	}
	rooms, ok := Arr(Path(listed, "rooms"))
	if !ok {
		return nil, nil, leadsInvalid("tmt gave an incomplete list of squads. Nothing was changed.")
	}
	leads := map[string]string{}
	for _, lead := range change.leads {
		leads[lead.id] = lead.name
	}
	for _, room := range rooms {
		full, ok := Str(Path(room, "name"))
		if !ok {
			return nil, nil, leadsInvalid("tmt gave an incomplete list of squads. Nothing was changed.")
		}
		name, prefixed := strings.CutPrefix(full, "squad-")
		if !prefixed || !validSquadName(name) {
			continue
		}
		id, ok := Str(Path(room, "id"))
		if !ok {
			return nil, nil, leadsInvalid("tmt gave an incomplete list of squads. Nothing was changed.")
		}
		if id == change.room {
			continue
		}
		prefix := "squad." + name + "."
		roster, err := core.API("rooms.roster", Obj("room", id, "metadataPrefix", prefix))
		if err != nil {
			return nil, nil, err
		}
		members, ok := Arr(Path(roster, "members"))
		if !ok {
			return nil, nil, leadsInvalid("tmt gave an incomplete list of squads. Nothing was changed.")
		}
		for _, member := range members {
			memberID, ok := Str(Path(member, "id"))
			if !ok {
				return nil, nil, leadsInvalid("tmt gave an incomplete list of squads. Nothing was changed.")
			}
			memberName, ok := Str(Path(member, "name"))
			if !ok {
				return nil, nil, leadsInvalid("tmt gave an incomplete list of squads. Nothing was changed.")
			}
			metadata, ok := Path(member, "metadata").(*Object)
			if !ok {
				return nil, nil, leadsInvalid("tmt gave an incomplete list of squads. Nothing was changed.")
			}
			fields := map[string]string{}
			for _, key := range metadata.Keys() {
				value, ok := Str(metadata.Get(key))
				if !ok {
					return nil, nil, leadsInvalid("tmt gave an incomplete list of squads. Nothing was changed.")
				}
				if field, ok := strings.CutPrefix(key, prefix); ok {
					fields[field] = value
				}
			}
			var marker *bool
			if value, ok := fields[leadMarker]; ok {
				lead := value == "true"
				marker = &lead
				delete(fields, leadMarker)
			}
			if leadFromFields(fields, marker) {
				leads[memberID] = memberName
				if len(leads) > 256 {
					return nil, nil, newError("SQUAD_LEADS_LIMIT", "At most 256 agents can be leads. Nothing was changed.")
				}
			}
		}
	}
	actor, err := leadActor(core)
	if err != nil {
		return nil, nil, err
	}
	ids := sortedKeys(leads)
	idList := make([]any, len(ids))
	rows := make([]any, len(ids))
	for i, id := range ids {
		idList[i] = id
		rows[i] = Obj("identityId", id, "name", leads[id])
	}
	mutation := Obj("kind", "leads.set", "identityIds", idList)
	if actor != nil {
		mutation.Set("actorId", actor.ID)
	}
	return mutation, rows, nil
}

// leadActor is the agent that asks, or nil for the user: at a terminal without
// an identity, or in a pane that carries the user's own.
func leadActor(core *Core) (*Me, *SquadError) {
	shown, err := core.JSON("whoami")
	if err != nil {
		if err.Code == "PANE_NOT_FOUND" {
			return nil, nil
		}
		return nil, err
	}
	bound, ok := Path(shown, "bound").(bool)
	if ok && !bound {
		return nil, nil
	}
	id, idOK := Str(Path(shown, "id"))
	name, nameOK := Str(Path(shown, "name"))
	// Unknown caller evidence never becomes the user for this write.
	if !ok || !idOK || !nameOK {
		return nil, leadsInvalid("tmt did not say who is asking. Nothing was changed.")
	}
	user, err := CurrentUser(core)
	if err != nil {
		return nil, err
	}
	if user != nil && user.ID == id {
		return nil, nil
	}
	return &Me{id, name}, nil
}

func sameIntent(left, right any) bool {
	ids := func(value any) ([]string, bool) {
		items, ok := Arr(Path(value, "identityIds"))
		if !ok {
			return nil, false
		}
		var out []string
		for _, item := range items {
			text, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, text)
		}
		sort.Strings(out)
		return out, true
	}
	leftKind, _ := Str(Path(left, "kind"))
	rightKind, _ := Str(Path(right, "kind"))
	leftObject, _ := left.(*Object)
	rightObject, _ := right.(*Object)
	if leftKind != "leads.set" || rightKind != "leads.set" || leftObject.Has("actorId") != rightObject.Has("actorId") || !Equal(leftObject.Get("actorId"), rightObject.Get("actorId")) {
		return false
	}
	l, lok := ids(left)
	r, rok := ids(right)
	return lok && rok && strings.Join(l, "\x00") == strings.Join(r, "\x00") && len(l) == len(r)
}

// readLeads is who Core admits as a lead now, with its revision.
func readLeads(core *Core) (current any, leads []any, err *SquadError) {
	current, err = core.API("orchestration.read", Obj("view", "talks", "limit", Num(1)))
	if err != nil {
		return nil, nil, err
	}
	leads, ok := Arr(Path(current, "leads"))
	complete := ok && len(leads) <= 256
	for _, row := range leads {
		_, idOK := Str(Path(row, "identityId"))
		_, retiredOK := Path(row, "retired").(bool)
		name := Path(row, "name")
		_, nameText := name.(string)
		complete = complete && idOK && retiredOK && (name == nil || nameText)
	}
	if !complete {
		return nil, nil, leadsInvalid("tmt gave an incomplete list of leads. Nothing was changed.")
	}
	return current, leads, nil
}

// previewLeads asks Core, with the real caller, whether change is allowed. A
// setting saved between the two reads only means asking again.
func previewLeads(core *Core, change leadChange) (*LeadsPreview, *SquadError) {
	preview, err := previewLeadsOnce(core, change)
	for tries := 0; tries < 3 && err != nil && err.Code == "SQUAD_LEADS_PREVIEW_CHANGED"; tries++ {
		preview, err = previewLeadsOnce(core, change)
	}
	return preview, err
}

func previewLeadsOnce(core *Core, change leadChange) (*LeadsPreview, *SquadError) {
	mutation, after, err := leadIntent(core, change)
	if err != nil {
		return nil, err
	}
	current, before, err := readLeads(core)
	if err != nil {
		return nil, err
	}
	preview, err := core.API("orchestration.write", Obj("phase", "preview", "mutation", mutation))
	if err != nil {
		return nil, err
	}
	if !sameIntent(Path(preview, "mutation"), mutation) {
		return nil, leadsInvalid("tmt answered about other leads than asked. Nothing was changed.")
	}
	if _, ok := U64(Path(current, "configurationRevision")); !ok || !Equal(Path(current, "configurationRevision"), Path(preview, "configurationRevision")) {
		return nil, newError("SQUAD_LEADS_PREVIEW_CHANGED", "The settings changed at the same moment. Nothing was changed; run it again.")
	}
	return leadsPreviewFrom(Obj("status", "preview", "preview", preview, "before", before, "after", after))
}
