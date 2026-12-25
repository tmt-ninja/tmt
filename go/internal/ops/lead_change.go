package ops

import (
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Changing who leads a squad. The squad marks its lead in the member's
// metadata, and Core keeps the list of identities with a lead's rights. Both
// change here, or neither does: Core answers before the first write, and a
// late refusal puts the squad back.

// leadWrite is one member's marker, with what it replaces.
type leadWrite struct {
	member resolved
	lead   bool
	before *string
	joins  bool
}

// leadPlan is a change that Core has answered and nothing has written yet.
type leadPlan struct {
	squad *Squad
	want  []resolved
	now   []resolved
	// action completes "<agent> cannot …" for a change that is not about the
	// lead itself; command is what its user runs.
	action, command string
	writes          []leadWrite
	preview         *LeadsPreview
	// saved names a temporary lead that this change saved.
	saved string
}

func leadCommand(squad string, leads []resolved) string {
	who := "--none"
	if len(leads) > 0 {
		who = leads[0].name
	}
	return ShellLine([]string{"tmt", "ops", "squad", "lead", who, "--squad", squad, "--yes"})
}

func resolvedIDs(items []resolved) []string {
	ids := make([]string, len(items))
	for i, item := range items {
		ids[i] = item.id
	}
	slices.Sort(ids)
	return ids
}

func rowIDs(rows []any) []string {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		if id, ok := Str(Path(row, "identityId")); ok {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func leadsOf(members []*Member) []resolved {
	var leads []resolved
	for _, member := range members {
		if member.IsLead() {
			leads = append(leads, resolved{member.ID, member.Name})
		}
	}
	return leads
}

// planLeads settles the whole change without writing. A plan that comes back
// with an error is one Core did not allow.
func planLeads(core *Core, squad *Squad, want []resolved, action, command string) (*leadPlan, *SquadError) {
	members, _, err := squad.RosterSnapshot(core, false)
	if err != nil {
		return nil, err
	}
	plan := &leadPlan{squad: squad, want: want, now: leadsOf(members), action: action, command: command}
	if command == "" {
		plan.command = leadCommand(squad.Name, want)
	}
	wanted := resolvedIDs(want)
	for _, member := range want {
		joined := slices.ContainsFunc(members, func(m *Member) bool { return m.ID == member.id })
		plan.writes = append(plan.writes, leadWrite{member: member, lead: true, joins: !joined})
	}
	for _, member := range plan.now {
		if !slices.Contains(wanted, member.id) {
			plan.writes = append(plan.writes, leadWrite{member: member})
		}
	}
	for i := range plan.writes {
		write := &plan.writes[i]
		listed, err := core.JSON("identity", "meta", "list", "--identity", write.member.id)
		if err != nil {
			return nil, err
		}
		metadata, ok := Path(listed, "metadata").(*Object)
		if !ok {
			continue
		}
		if value, ok := Str(metadata.Get(squad.Prefix() + leadMarker)); ok {
			write.before = &value
		} else if metadata.Len() >= metadataEntryLimit {
			return nil, newError("IDENTITY_METADATA_INVALID", "An identity may have at most "+strconv.Itoa(metadataEntryLimit)+" metadata entries.")
		}
	}
	plan.preview, err = previewLeads(core, leadChange{squad.RoomID, want})
	return plan, plan.refused(core, err)
}

// refused says who asked, who may do it, and what they run.
func (p *leadPlan) refused(core *Core, err *SquadError) *SquadError {
	if err == nil || err.Code != "ORCH_NOT_PERMITTED" {
		return err
	}
	actor, actorErr := leadActor(core)
	if actorErr != nil || actor == nil {
		actor = &Me{Name: "This agent"}
	}
	what := actor.Name + " cannot change the lead of " + p.squad.Name
	switch {
	case p.action != "":
		what = actor.Name + " cannot " + p.action
	case len(p.want) == 1 && p.want[0].id == actor.ID:
		what = actor.Name + " cannot make itself the lead of " + p.squad.Name
	}
	marked := resolvedIDs(p.now)
	if slices.Contains(marked, actor.ID) {
		what += ". The squad names it as lead, but it does not have a lead's rights"
	}
	var here, all []string
	_, leads, _ := readLeads(core)
	for _, row := range leads {
		id, _ := Str(Path(row, "identityId"))
		name, ok := Str(Path(row, "name"))
		if !ok {
			continue
		}
		all = append(all, name)
		if slices.Contains(marked, id) {
			here = append(here, name)
		}
	}
	if len(here) == 0 {
		here = all
	}
	if len(here) > 3 {
		here = append(here[:3:3], "…")
	}
	who := "the user"
	if len(here) > 0 {
		who = "a current lead (" + strings.Join(here, ", ") + ") or the user"
	}
	return hintedError(err.Code, "Not changed: "+what+". Only "+who+" can, in their own terminal", ": ", p.command)
}

// othersMove reports rights that change for agents this change does not name.
func (p *leadPlan) othersMove() bool {
	before, after := p.preview.rows()
	from, to, now, want := rowIDs(before), rowIDs(after), resolvedIDs(p.now), resolvedIDs(p.want)
	for _, row := range before {
		id, _ := Str(Path(row, "identityId"))
		if Path(row, "retired") != true && !slices.Contains(to, id) && !slices.Contains(now, id) {
			return true
		}
	}
	return slices.ContainsFunc(to, func(id string) bool { return !slices.Contains(from, id) && !slices.Contains(want, id) })
}

// settled reports a change that is already in place on both sides.
func (p *leadPlan) settled() bool {
	before, after := p.preview.rows()
	joins := slices.ContainsFunc(p.writes, func(write leadWrite) bool { return write.joins })
	return !joins && slices.Equal(resolvedIDs(p.now), resolvedIDs(p.want)) && slices.Equal(rowIDs(before), rowIDs(after))
}

// sameAs reports whether p still changes what reviewed showed.
func (p *leadPlan) sameAs(reviewed *LeadsPreview) *SquadError {
	before, _ := p.preview.rows()
	shown, _ := reviewed.rows()
	if slices.Equal(rowIDs(before), rowIDs(shown)) &&
		sameIntent(Path(p.preview.document, "preview", "mutation"), Path(reviewed.document, "preview", "mutation")) {
		return nil
	}
	return newError("SQUAD_LEADS_PREVIEW_CHANGED", "Not changed: who leads changed while this was open. Look again and repeat it.")
}

// keepIdentity saves a temporary identity that becomes a lead: a lead must
// outlive the pane it was named in.
func keepIdentity(core *Core, lead resolved) (saved bool, err *SquadError) {
	_, record, err := coreIdentity(core, lead.id)
	if err == nil && Path(record, "lifetime") == "temporary" {
		_, err = core.JSON("identity", "create", lead.name)
		saved = err == nil
	}
	return saved, err
}

// savedNote says that a change also saved its lead, or "".
func savedNote(document any) string {
	if saved, ok := Str(Path(document, "saved")); ok {
		return "TMT saved " + singleLine(saved) + ", so it stays the lead after its pane closes."
	}
	return ""
}

func leadsMovedMeanwhile() *SquadError {
	return newError("SQUAD_LEADS_PREVIEW_CHANGED", "Not changed: someone else changed the leads at the same moment. Run the command again.")
}

// lockLeads admits one lead change at a time: two at the same moment would each
// write half of theirs. The system frees it when its holder ends.
func lockLeads(core *Core) (*os.File, *SquadError) {
	root, err := stateRoot(core)
	if err != nil {
		return nil, err
	}
	failed := func(cause error) *SquadError {
		return newError("SQUAD_LEADS_LOCK", "Not changed: TMT cannot write in "+root+" ("+cause.Error()+").")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, failed(err)
	}
	parent, oerr := os.Open(root)
	if oerr != nil {
		return nil, failed(oerr)
	}
	defer parent.Close()
	lock, oerr := sys.OpenEntryNoFollow(parent, "leads.lock", os.O_RDWR|os.O_CREATE, 0o600)
	if oerr != nil {
		return nil, failed(oerr)
	}
	held, oerr := sys.TryLockExclusive(lock)
	if oerr == nil && held {
		return lock, nil
	}
	lock.Close()
	if oerr != nil {
		return nil, failed(oerr)
	}
	return nil, leadsMovedMeanwhile()
}

// apply writes the squad, then Core, while no other lead change runs. Its error
// says what is true now, and half reports that the two still differ.
func (p *leadPlan) apply(core *Core) (applied *Object, half bool, err *SquadError) {
	lock, err := lockLeads(core)
	if err != nil {
		return nil, false, err
	}
	defer lock.Close()
	// The answer was read before the lock, or before the user said yes.
	fresh, err := planLeads(core, p.squad, p.want, p.action, p.command)
	if err != nil {
		return nil, false, err
	}
	if fresh.sameAs(p.preview) != nil || !slices.Equal(resolvedIDs(fresh.now), resolvedIDs(p.now)) {
		p.now = fresh.now
		return nil, false, leadsMovedMeanwhile()
	}
	*p = *fresh
	for _, lead := range p.want {
		saved, err := keepIdentity(core, lead)
		if err != nil {
			return nil, false, err
		}
		if saved {
			p.saved = lead.name
		}
	}
	for i, write := range p.writes {
		if err = recordLead(core, p.squad, write.member.id, write.lead); err == nil && write.joins {
			_, err = core.JSON("room", "join", p.squad.RoomID, "--identity", write.member.id)
		}
		if err != nil {
			return p.undo(core, p.writes[:i+1], err)
		}
	}
	applied, err = p.preview.apply(core)
	// Another setting saved meanwhile does not concern who leads: ask again.
	for tries := 0; tries < 3 && err != nil && err.Code == "ORCH_CONFLICT"; tries++ {
		reviewed := p.preview
		fresh, previewErr := previewLeads(core, leadChange{p.squad.RoomID, p.want})
		if previewErr != nil {
			err = p.refused(core, previewErr)
			break
		}
		p.preview = fresh
		if changed := p.sameAs(reviewed); changed != nil {
			err = changed
			break
		}
		applied, err = fresh.apply(core)
	}
	if err == nil {
		return applied, false, nil
	}
	// A lost answer may still have been a saved one.
	if _, leads, readErr := readLeads(core); readErr == nil {
		if _, after := p.preview.rows(); slices.Equal(rowIDs(leads), rowIDs(after)) {
			return p.preview.applied(), false, nil
		}
	}
	return p.undo(core, p.writes, err)
}

// undo puts the squad back and believes only what it then reads.
func (p *leadPlan) undo(core *Core, writes []leadWrite, cause *SquadError) (*Object, bool, *SquadError) {
	for _, write := range slices.Backward(writes) {
		if write.joins {
			core.JSON("room", "leave", p.squad.RoomID, "--identity", write.member.id)
		}
		if write.before != nil {
			core.JSON("identity", "meta", "set", p.squad.Prefix()+leadMarker, *write.before, "--identity", write.member.id)
		} else {
			core.JSON("identity", "meta", "rm", p.squad.Prefix()+leadMarker, "--identity", write.member.id)
		}
	}
	reason := strings.TrimRight(cause.Message, ".")
	if cause.Code == "ORCH_CONFLICT" {
		reason = "the settings changed at the same moment"
	}
	members, _, err := p.squad.RosterSnapshot(core, false)
	joined := slices.ContainsFunc(writes, func(write leadWrite) bool {
		return write.joins && slices.ContainsFunc(members, func(m *Member) bool { return m.ID == write.member.id })
	})
	if err == nil && !joined && slices.Equal(resolvedIDs(leadsOf(members)), resolvedIDs(p.now)) {
		back := "The squad was put back as it was"
		if p.saved != "" {
			back += "; " + p.saved + " stays saved"
		}
		return nil, false, hintedError(cause.Code, "Not changed: "+reason+". "+back+". Try again", ": ", p.command)
	}
	differs := "Who leads " + p.squad.Name + " could not be read back"
	if err == nil {
		named := "nobody"
		if leads := leadsOf(members); len(leads) > 0 {
			named = leads[0].name
		}
		differs = "The squad " + p.squad.Name + " now names " + named + " as lead, but the lead's rights did not change"
		if joined {
			differs += ", and " + p.want[0].name + " stayed in the squad"
		}
	}
	return nil, true, hintedError(cause.Code, "Only half changed: "+reason+". "+differs+
		". A current lead or the user repairs it in their own terminal", ": ", leadCommand(p.squad.Name, p.now))
}

func leadDocument(leads []resolved) any {
	if len(leads) == 0 {
		return nil
	}
	return Obj("id", leads[0].id, "name", leads[0].name)
}

// notChanged reports who still leads, and why.
func (p *leadPlan) notChanged(status string, half bool, err *SquadError) Outcome {
	leads := Obj("status", status)
	switch status {
	case "preview":
		leads = mustClone(p.preview.document)
	case "failed":
		leads.Set("error", errorObject(err))
	}
	leads.Set("message", err.Message)
	if _, hint := err.human(); hint != "" {
		leads.Set("command", hint)
	}
	return Outcome{Obj("squad", p.squad.Name, "lead", leadDocument(p.now), "replaced", []any{}, "changed", half, "coreLeads", leads), false}
}

func (p *leadPlan) changed(applied *Object) Outcome {
	replaced := []any{}
	for _, write := range p.writes {
		if !write.lead {
			replaced = append(replaced, write.member.name)
		}
	}
	outcome := done(Obj("squad", p.squad.Name, "lead", leadDocument(p.want), "replaced", replaced, "changed", true, "coreLeads", applied))
	if p.saved != "" {
		outcome.Document.Set("saved", p.saved)
	}
	return outcome
}

func leadChoice(core *Core, name *string) ([]resolved, *SquadError) {
	if name == nil {
		return nil, nil
	}
	leader, _, err := coreIdentity(core, *name)
	if err != nil {
		return nil, err
	}
	return []resolved{leader}, nil
}

// SetLead makes a saved identity the squad's lead, or clears leadership.
func SetLead(core *Core, squad *Squad, name *string, consent Consent, prompt asker) (Outcome, *SquadError) {
	want, err := leadChoice(core, name)
	if err != nil {
		return Outcome{}, err
	}
	plan, err := planLeads(core, squad, want, "", "")
	if err != nil {
		if plan == nil {
			return Outcome{}, err
		}
		return plan.notChanged("failed", false, err), nil
	}
	if plan.settled() {
		outcome := plan.changed(plan.preview.applied())
		outcome.Document.Set("changed", false)
		return outcome, nil
	}
	switch consent {
	case ConsentUnavailable:
		return plan.notChanged("preview", false, hintedError("SQUAD_CONSENT_REQUIRED",
			"Not changed: this needs a yes, and nobody can answer here. To say yes, run", ": ", plan.command)), nil
	case ConsentAsk:
		if err := prompt.ask(consent, plan.question(), "Change it?"); err != nil {
			return plan.notChanged("declined", false, err), nil
		}
	}
	applied, half, err := plan.apply(core)
	if err != nil {
		return plan.notChanged("failed", half, err), nil
	}
	return plan.changed(applied), nil
}

func (p *leadPlan) question() string {
	first := "Squad " + p.squad.Name + " gets no lead."
	if len(p.want) > 0 {
		first = p.want[0].name + " becomes the lead of " + p.squad.Name + "."
	}
	return first + "\n" + p.preview.Text()
}

// setReviewedLead is SetLead after a review on the board. Rights that would
// change for others and were not in that review come back as a preview.
func setReviewedLead(core *Core, squad *Squad, name *string, reviewed *LeadsPreview) (Outcome, *SquadError) {
	want, err := leadChoice(core, name)
	if err != nil {
		return Outcome{}, err
	}
	plan, err := planLeads(core, squad, want, "", "")
	if err != nil {
		if plan == nil {
			return Outcome{}, err
		}
		return plan.notChanged("failed", false, err), nil
	}
	if reviewed == nil && plan.othersMove() {
		return done(Obj("coreLeads", plan.preview.document)), nil
	}
	if reviewed != nil {
		if err := plan.sameAs(reviewed); err != nil {
			return plan.notChanged("preview", false, err), nil
		}
	}
	applied, half, err := plan.apply(core)
	if err != nil {
		// A changed preview is safe to show again only when there is
		// no partial change or saved identity to account for.
		if err.Code == "SQUAD_LEADS_PREVIEW_CHANGED" && !half && plan.saved == "" {
			if fresh, readErr := planLeads(core, squad, want, "", ""); readErr == nil {
				return fresh.notChanged("preview", false, err), nil
			}
		}
		return plan.notChanged("failed", half, err), nil
	}
	return plan.changed(applied), nil
}

// planStepDown is the lead change that taking member out of its squad needs;
// nil when member does not lead it.
func planStepDown(core *Core, squad *Squad, member resolved, action, command string) (*leadPlan, *SquadError) {
	fields, err := memberFields(core, squad, member.id)
	if err != nil {
		return nil, err
	}
	var marker *bool
	if value, ok := fields[leadMarker]; ok {
		lead := value == "true"
		marker = &lead
	}
	if !leadFromFields(fields, marker) {
		return nil, nil
	}
	members, _, err := squad.RosterSnapshot(core, false)
	if err != nil {
		return nil, err
	}
	leads := leadsOf(members)
	rest := slices.DeleteFunc(slices.Clone(leads), func(lead resolved) bool { return lead.id == member.id })
	if len(rest) == len(leads) {
		return nil, nil
	}
	plan, err := planLeads(core, squad, rest, action, command)
	if err != nil {
		return nil, err
	}
	if plan.othersMove() {
		return nil, hintedError("SQUAD_LEADS_PREVIEW_CHANGED", "Not changed: "+member.name+" leads "+squad.Name+
			", and taking it out would also change the rights of other leads. Clear the lead first, where you see them", ": ",
			strings.TrimSuffix(leadCommand(squad.Name, nil), " --yes"))
	}
	return plan, nil
}

// leadRights marks each squad that names two leads, or one that Core does not
// admit. Reading repairs nothing. An older Core leaves the documents as they are.
func leadRights(core *Core, documents []*Object) {
	named := func(document *Object) (string, bool) { return Str(Path(document, "squad", "lead", "id")) }
	if !slices.ContainsFunc(documents, func(document *Object) bool { _, ok := named(document); return ok }) {
		return
	}
	_, leads, err := readLeads(core)
	admitted := rowIDs(leads)
	for _, document := range documents {
		id, ok := named(document)
		if !ok {
			continue
		}
		squad := Path(document, "squad").(*Object)
		name, _ := Str(Path(squad, "name"))
		lead, _ := Str(Path(squad, "lead", "name"))
		status, message := "", ""
		if others := otherLeads(squad); len(others) > 0 {
			status = "several"
			message = "The squad names " + strconv.Itoa(len(others)+1) + " leads: " + strings.Join(append([]string{lead}, others...), ", ") + ". A squad has one."
		} else if err == nil && !slices.Contains(admitted, id) {
			status, message = "missing", lead+" is named as lead but does not have a lead's rights."
		} else {
			continue
		}
		squad.Set("leadRights", Obj("status", status, "message", message+" A current lead or the user repairs it in their own terminal.",
			"command", leadCommand(name, []resolved{{id, lead}})))
	}
}

// otherLeads are the leads after the first that a squad's document names.
func otherLeads(squad any) []string {
	values, _ := Arr(Path(squad, "otherLeads"))
	var names []string
	for _, value := range values {
		if name, ok := value.(string); ok {
			names = append(names, name)
		}
	}
	return names
}

// leadDoubt is the short word beside a lead that needs a repair, or "".
func leadDoubt(squad any) string {
	switch Path(squad, "leadRights", "status") {
	case "missing":
		return "without rights"
	case "several":
		return "one of " + strconv.Itoa(len(otherLeads(squad))+1) + " leads"
	}
	return ""
}
