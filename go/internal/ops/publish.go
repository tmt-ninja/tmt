package ops

import (
	"sort"
	"strconv"
	"strings"
)

// Publishing squad leads as Core's global leads (membership/publish.rs).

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
		return nil, leadsInvalid("Core did not return a complete leads preview; reopen to try again.")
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

// Text is the plan shown before publishing.
func (p *LeadsPreview) Text() string {
	lines := []string{"Squad changed. Core leads not updated yet.",
		"Replace Core's global leads with all active Ops squad leads.",
		"Core-only leads below will be removed. Declining keeps the squad change."}
	before, after := p.rows()
	label := func(row any) string {
		id, ok := Str(Path(row, "identityId"))
		if !ok {
			id = "?"
		}
		if name, ok := Str(Path(row, "name")); ok {
			return name + " · " + id
		}
		return id + " · retired"
	}
	removed, added := 0, 0
	for _, row := range before {
		if !containsIdentity(after, Path(row, "identityId")) {
			removed++
		}
	}
	for _, row := range after {
		if !containsIdentity(before, Path(row, "identityId")) {
			added++
		}
	}
	lines = append(lines, "Core revision "+Encode(Path(p.document, "preview", "configurationRevision"))+" · "+strconv.Itoa(removed)+" removed · "+strconv.Itoa(added)+" added")
	for _, row := range before {
		if !containsIdentity(after, Path(row, "identityId")) {
			lines = append(lines, "Remove: "+label(row))
		}
	}
	for _, row := range after {
		verb := "Add"
		if containsIdentity(before, Path(row, "identityId")) {
			verb = "Keep"
		}
		lines = append(lines, verb+": "+label(row))
	}
	if len(after) == 0 {
		lines = append(lines, "No Ops leads: Core's leads list will be empty.")
	}
	return strings.Join(lines, "\n")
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
		return nil, leadsInvalid("Core's leads update was not confirmed; inspect its revision before another attempt.")
	}
	publication := mustClone(p.document)
	publication.Set("status", "applied")
	publication.Set("result", result)
	return publication, nil
}

func leadIntent(core *Core, exclude string) (*Object, []any, *SquadError) {
	listed, err := core.JSON("room", "list")
	if err != nil {
		return nil, nil, err
	}
	rooms, ok := Arr(Path(listed, "rooms"))
	if !ok {
		return nil, nil, leadsInvalid("Core returned no squad room inventory.")
	}
	leads := map[string]string{}
	for _, room := range rooms {
		full, ok := Str(Path(room, "name"))
		if !ok {
			return nil, nil, leadsInvalid("Core returned an incomplete room inventory.")
		}
		name, prefixed := strings.CutPrefix(full, "squad-")
		if !prefixed || !validSquadName(name) {
			continue
		}
		id, ok := Str(Path(room, "id"))
		if !ok {
			return nil, nil, leadsInvalid("Core returned no squad room ID.")
		}
		if exclude != "" && id == exclude {
			continue
		}
		prefix := "squad." + name + "."
		roster, err := core.API("rooms.roster", Obj("room", id, "metadataPrefix", prefix))
		if err != nil {
			return nil, nil, err
		}
		members, ok := Arr(Path(roster, "members"))
		if !ok {
			return nil, nil, leadsInvalid("Core returned no squad members.")
		}
		for _, member := range members {
			memberID, ok := Str(Path(member, "id"))
			if !ok {
				return nil, nil, leadsInvalid("Core returned no member ID.")
			}
			memberName, ok := Str(Path(member, "name"))
			if !ok {
				return nil, nil, leadsInvalid("Core returned no member name.")
			}
			metadata, ok := Path(member, "metadata").(*Object)
			if !ok {
				return nil, nil, leadsInvalid("Core returned incomplete member metadata.")
			}
			fields := map[string]string{}
			for _, key := range metadata.Keys() {
				value, ok := Str(metadata.Get(key))
				if !ok {
					return nil, nil, leadsInvalid("Core returned invalid member metadata.")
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
					return nil, nil, newError("SQUAD_LEADS_LIMIT", "Core accepts at most 256 distinct leads; nothing was published.")
				}
			}
		}
	}
	// Unknown caller evidence never becomes an unattributed person for this write.
	var actor any
	shown, err := core.JSON("whoami")
	switch {
	case err != nil && err.Code == "PANE_NOT_FOUND":
	case err != nil:
		return nil, nil, err
	default:
		bound, boundOK := Path(shown, "bound").(bool)
		_, named := Path(shown, "name").(string)
		switch {
		case boundOK && !bound:
		case boundOK && bound && named:
			id, ok := Str(Path(shown, "id"))
			if !ok {
				return nil, nil, leadsInvalid("Core returned no caller identity.")
			}
			actor = id
		default:
			return nil, nil, leadsInvalid("Core returned incomplete caller attribution.")
		}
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
		mutation.Set("actorId", actor)
	}
	return mutation, rows, nil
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

func prepareLeads(core *Core, mutation *Object, after []any) (*LeadsPreview, *SquadError) {
	current, err := core.API("orchestration.read", Obj("view", "talks", "limit", Num(1)))
	if err != nil {
		return nil, err
	}
	before, ok := Arr(Path(current, "leads"))
	if !ok {
		return nil, leadsInvalid("Core did not return its current leads; nothing was published.")
	}
	complete := len(before) <= 256
	for _, row := range before {
		_, idOK := Str(Path(row, "identityId"))
		_, retiredOK := Path(row, "retired").(bool)
		name := Path(row, "name")
		_, nameText := name.(string)
		complete = complete && idOK && retiredOK && (name == nil || nameText)
	}
	if !complete {
		return nil, leadsInvalid("Core returned an incomplete leads list; nothing was published.")
	}
	preview, err := core.API("orchestration.write", Obj("phase", "preview", "mutation", mutation))
	if err != nil {
		return nil, err
	}
	if !sameIntent(Path(preview, "mutation"), mutation) {
		return nil, leadsInvalid("Core returned a different leads intent; nothing was published.")
	}
	if _, ok := U64(Path(current, "configurationRevision")); !ok || !Equal(Path(current, "configurationRevision"), Path(preview, "configurationRevision")) {
		return nil, newError("SQUAD_LEADS_PREVIEW_CHANGED", "Core's configuration changed while preparing the preview; reopen it. Nothing was published.")
	}
	if after == nil {
		after = []any{}
	}
	return leadsPreviewFrom(Obj("status", "preview", "preview", preview, "before", before, "after", after))
}

func publicationFailure(err *SquadError) *Object {
	return Obj("status", "failed", "error", errorObject(err))
}

func publicationMessage(publication any) (string, bool) {
	switch status, _ := Str(Path(publication, "status")); status {
	case "failed":
		message, ok := Str(Path(publication, "error", "message"))
		if !ok {
			message = "The outcome was not confirmed."
		}
		return "Squad changed. Core leads not updated: " + message, true
	case "declined":
		return "Squad changed. Core leads not updated; publication declined.", true
	case "applied":
		return "Squad changed. Core leads updated.", true
	}
	return "", false
}

// publishLeads is publish.rs command: offer, ask, apply, and say what happened.
func publishLeads(core *Core, outcome Outcome, consent Consent, prompt asker) Outcome {
	squadComplete := outcome.Complete
	if !squadComplete {
		return outcome
	}
	mutation, after, err := leadIntent(core, "")
	var preview *LeadsPreview
	if err == nil {
		preview, err = prepareLeads(core, mutation, after)
	}
	if err != nil {
		outcome.Document.Set("coreLeads", publicationFailure(err))
		outcome.Complete = false
	} else {
		outcome.Document.Set("coreLeads", preview.document)
		if consent != ConsentUnavailable {
			if prompt.ask(consent, preview.Text(), "Publish squad leads to Core?") != nil {
				outcome.Document.Set("coreLeads", Obj("status", "declined"))
			} else if applied, err := preview.apply(core); err != nil {
				outcome.Document.Set("coreLeads", publicationFailure(err))
				outcome.Complete = false
			} else {
				outcome.Document.Set("coreLeads", applied)
			}
		}
	}
	// Without --yes the squad change is the result; publication is a separate offer.
	if consent != ConsentGiven {
		outcome.Complete = true
	}
	publication := outcome.Document.Get("coreLeads").(*Object)
	if message, ok := publicationMessage(publication); ok {
		publication.Set("message", message)
	} else if status, _ := Str(publication.Get("status")); status == "preview" {
		publication.Set("message", "Squad changed. Core leads not updated yet.")
	}
	return outcome
}

// SetLead makes a saved identity the squad's lead, or clears leadership.
func SetLead(core *Core, squad *Squad, name *string) (Outcome, *SquadError) {
	var leader *resolved
	if name != nil {
		found, record, err := coreIdentity(core, *name)
		if err != nil {
			return Outcome{}, err
		}
		if lifetime, _ := Str(Path(record, "lifetime")); lifetime != "saved" {
			return Outcome{}, newError("SQUAD_IDENTITY_NOT_SAVED", "'"+found.name+"' is temporary; save it first with tmt identity create "+found.name+" (or tmt name -s).")
		}
		leader = &found
	}
	members, _, err := squad.RosterSnapshot(core, false)
	if err != nil {
		return Outcome{}, err
	}
	var targets []string
	if leader != nil {
		targets = append(targets, leader.id)
	}
	for _, member := range members {
		if member.IsLead() && (leader == nil || member.ID != leader.id) {
			targets = append(targets, member.ID)
		}
	}
	// Check every marker write before any write (not a transaction in Core).
	for _, id := range targets {
		listed, err := core.JSON("identity", "meta", "list", "--identity", id)
		if err != nil {
			return Outcome{}, err
		}
		if metadata, ok := Path(listed, "metadata").(*Object); ok && !metadata.Has(squad.Prefix()+leadMarker) && metadata.Len() >= metadataEntryLimit {
			return Outcome{}, newError("IDENTITY_METADATA_INVALID", "An identity may have at most "+strconv.Itoa(metadataEntryLimit)+" metadata entries.")
		}
	}
	if leader != nil {
		if err := recordLead(core, squad, leader.id, true); err != nil {
			return Outcome{}, err
		}
		if _, err := core.JSON("room", "join", squad.RoomID, "--identity", leader.id); err != nil {
			return Outcome{}, err
		}
	}
	replaced := []any{}
	for _, member := range members {
		if member.IsLead() && (leader == nil || member.ID != leader.id) {
			if err := recordLead(core, squad, member.ID, false); err != nil {
				return Outcome{}, err
			}
			replaced = append(replaced, member.Name)
		}
	}
	var lead any
	if leader != nil {
		lead = Obj("id", leader.id, "name", leader.name)
	}
	return done(Obj("squad", squad.Name, "lead", lead, "replaced", replaced)), nil
}
