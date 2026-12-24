package ops

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Staged workspace forms (board/workspace/manage.rs): review freezes exact
// IDs before the action lane can write, and a result never resubmits a
// partial. The writes themselves join with the input port's action lane,
// which hands their outcomes here.

// boardInput is the open editor and its prompt (App.input).
type boardInput struct {
	prompt string
	text   tui.Editor
	// compose is what the input writes: a workspace field, or a message to
	// `to` at target in squad, its draft kept under draftKey (App.input).
	compose  inputCompose
	to       string
	squad    string
	target   *OpsTarget
	draftKey *draftKey
	// keepReply asks Core to keep the reply to this message.
	keepReply bool
	// inlineQuotes is each quote fold's provenance.
	inlineQuotes map[uint64]quoteSource
	// clicks counts presses on one cell; dragging: a press selects until its release.
	clicks   clickCounter
	dragging bool
}

type inputCompose int

const (
	composeWorkspace inputCompose = iota
	composeTalk
)

// draftKey is a draft's sender and recipient identities.
type draftKey struct{ sender, recipient string }

func (k draftKey) compare(other draftKey) int {
	return cmp.Or(cmp.Compare(k.recipient, other.recipient), cmp.Compare(k.sender, other.sender))
}

type workspaceKind int

const (
	kindCreate workspaceKind = iota
	kindAdd
	kindLead
	kindRenameSquad
	kindRenameMember
	kindRemoveMember
	kindRemove
	kindDeleteSquad
)

func (k workspaceKind) label() string {
	return [...]string{"Create squad", "Add member", "Set lead", "Rename squad", "Rename", "Close and delete", "Leave squad", "Delete squad"}[k]
}

type formStage int

const (
	stageFields formStage = iota
	stageReview
	stagePending
	stageResult
)

// workspaceOperation is a membership write frozen for review
// (membership::workspace::Operation).
type workspaceOperation struct {
	kind       string // create, add, lead, rename-squad, remove, assign, delete-squad
	room       *roomTarget
	source     *roomTarget
	name       string
	member     *string
	members    []string
	moveMember bool
}

// renameRequest is rename_member::Request.
type renameRequest struct{ identityID, expectedName, name string }

// workspaceChange is the operation a review shows.
type workspaceChange struct {
	membership *workspaceOperation
	rename     *renameRequest
	close      bool
	// leads is the second question of a lead change: rights that move for
	// agents the change does not name.
	leads *LeadsPreview
}

func (c *workspaceChange) confirmLabel() string {
	switch {
	case c.leads != nil:
		return "Change all"
	case c.rename != nil:
		return "Rename"
	case c.close:
		return "Close and delete"
	}
	switch op := c.membership; op.kind {
	case "create":
		return "Create squad"
	case "add":
		return "Add member"
	case "lead":
		if op.member != nil {
			return "Set lead"
		}
		return "Clear lead"
	case "rename-squad":
		return "Rename"
	case "remove":
		return "Leave squad"
	case "assign":
		if op.moveMember {
			return "Move"
		}
		return "Add"
	}
	return "Delete"
}

type reviewButton int

const (
	buttonCancel reviewButton = iota
	buttonApply
	buttonDiscard
	// buttonDelete leaves the Leave squad review for Close and delete.
	buttonDelete
)

// reviewButtons: Discard sits after Cancel on a reopened form.
func reviewButtons(reopened bool) []reviewButton {
	if reopened {
		return []reviewButton{buttonApply, buttonCancel, buttonDiscard}
	}
	return []reviewButton{buttonApply, buttonCancel}
}

func reviewCancel(reopened bool) tui.Focus {
	for index, button := range reviewButtons(reopened) {
		if button == buttonCancel {
			return tui.Focus{Kind: tui.FocusButtons, Index: index}
		}
	}
	return tui.Focus{Kind: tui.FocusButtons}
}

// reviewStart: destructive member reviews open on Cancel, others on their action.
func reviewStart(kind workspaceKind, reopened bool) tui.DialogState {
	if kind == kindRemove || kind == kindRemoveMember || kind == kindDeleteSquad {
		return tui.DialogState{Focus: reviewCancel(reopened)}
	}
	return tui.DialogState{Focus: tui.Focus{Kind: tui.FocusButtons}}
}

// buttons are the review's buttons; x's choice adds Close and delete.
func (d *workspaceDraft) buttons() []reviewButton {
	if d.offerDelete {
		return []reviewButton{buttonApply, buttonDelete, buttonCancel}
	}
	return reviewButtons(d.reopened)
}

// workspaceDraft is manage.rs Draft.
type workspaceDraft struct {
	kind        workspaceKind
	stage       formStage
	result      string
	room        *roomTarget
	member      *OpsMember
	identities  map[string]*OpsMember
	values      []string
	operation   *workspaceChange
	shown       bool
	timerImpact *int
	losesLead   bool
	scroll      tui.ScrollState
	// controls are the painted buttons, by reviewButton.
	controls     [4]*tui.Rect
	editorArea   tui.Rect
	typed        string
	reopened     bool
	review       tui.DialogState
	fieldsButton *reviewButton
	// close is the Close and delete dialog's state on a RemoveMember draft.
	close *closeDialog
	// offerDelete marks a Leave squad review opened by x, which also offers
	// Close and delete.
	offerDelete bool
	linked      []string
}

func (d *workspaceDraft) prompts() []string {
	switch d.kind {
	case kindCreate:
		return []string{"Squad name", "Lead (optional tmt/agent)", "Member (tmt/agent; blank reviews the chosen members)"}
	case kindAdd:
		return []string{"Agent name"}
	case kindLead:
		return []string{"Lead (agent name; blank for no lead)"}
	case kindRenameSquad:
		return []string{"New squad name"}
	case kindRenameMember:
		return []string{"New agent name"}
	}
	return nil
}

func (d *workspaceDraft) identity(text string) (string, error) {
	text = strings.TrimSpace(text)
	if rest, ok := strings.CutPrefix(text, "tmt/"); ok {
		text = rest
	} else if rest, ok := strings.CutPrefix(text, "@"); ok {
		text = rest
	}
	var matched []string
	for _, member := range d.identities {
		if member.ID == text || member.Name == text {
			matched = append(matched, member.ID)
		}
	}
	if len(matched) != 1 {
		return "", fmt.Errorf("Choose one known identity by its name.")
	}
	return matched[0], nil
}

func (d *workspaceDraft) validateField(text string) error {
	index := len(d.values)
	switch {
	case (d.kind == kindCreate || d.kind == kindRenameSquad) && index == 0 && !validSquadName(text):
		return fmt.Errorf("Choose a lowercase squad name of 1–24 bytes using letters, digits and hyphens.")
	case (d.kind == kindCreate && index >= 1 || d.kind == kindLead && index == 0) && text != "",
		d.kind == kindAdd && index == 0:
		_, err := d.identity(text)
		return err
	}
	return nil
}

func (d *workspaceDraft) operationOf() (*workspaceChange, error) {
	value := func(index int) string {
		if index < len(d.values) {
			return d.values[index]
		}
		return ""
	}
	if d.kind == kindRenameMember {
		if d.member == nil {
			return nil, fmt.Errorf("Select a named member.")
		}
		return &workspaceChange{rename: &renameRequest{d.member.ID, d.member.Name, value(0)}}, nil
	}
	room := func() (*roomTarget, error) {
		if d.room == nil {
			return nil, fmt.Errorf("A complete squad snapshot is required.")
		}
		return d.room, nil
	}
	optional := func(text string) (*string, error) {
		if strings.TrimSpace(text) == "" {
			return nil, nil
		}
		id, err := d.identity(text)
		return &id, err
	}
	op := &workspaceOperation{}
	switch d.kind {
	case kindCreate:
		if !validSquadName(value(0)) {
			return nil, fmt.Errorf("Squad name must use lowercase letters, digits and hyphens (1–24 bytes).")
		}
		op.kind, op.name = "create", value(0)
		for _, text := range d.values[min(2, len(d.values)):] {
			if text == "" {
				continue
			}
			id, err := d.identity(text)
			if err != nil {
				return nil, err
			}
			if !contains(op.members, id) {
				op.members = append(op.members, id)
			}
		}
		lead, err := optional(value(1))
		if err != nil {
			return nil, err
		}
		op.member = lead
	case kindAdd, kindLead, kindRenameSquad, kindRemove:
		target, err := room()
		if err != nil {
			return nil, err
		}
		op.room = target
		switch d.kind {
		case kindAdd:
			id, err := d.identity(value(0))
			if err != nil {
				return nil, err
			}
			op.kind, op.member = "add", &id
		case kindLead:
			lead, err := optional(value(0))
			if err != nil {
				return nil, err
			}
			op.kind, op.member = "lead", lead
		case kindRenameSquad:
			if !validSquadName(value(0)) {
				return nil, fmt.Errorf("Choose a valid lowercase squad name.")
			}
			op.kind, op.name = "rename-squad", value(0)
		default:
			if d.member == nil {
				return nil, fmt.Errorf("Select a named member.")
			}
			op.kind, op.member = "remove", &d.member.ID
		}
	}
	return &workspaceChange{membership: op}, nil
}

func contains(values []string, value string) bool {
	for _, each := range values {
		if each == value {
			return true
		}
	}
	return false
}

func (d *workspaceDraft) title() string {
	if d.operation != nil && d.operation.leads != nil {
		return "Other leads change too"
	}
	name := "Common pool"
	if d.room != nil {
		name = d.room.name
	}
	switch d.kind {
	case kindCreate:
		return "Create squad"
	case kindAdd:
		return "Add member · " + name
	case kindLead:
		return "Set/clear lead · " + name
	case kindRenameSquad:
		return "Rename squad " + name
	case kindRenameMember, kindRemoveMember:
		label := "Rename"
		if d.kind == kindRemoveMember {
			label = "Delete"
		}
		if d.member != nil {
			return label + " " + d.member.Name
		}
		return label
	case kindRemove:
		if d.member != nil {
			return "Remove " + d.member.Name + " from " + name
		}
		return "Leave squad " + name
	}
	return "Delete squad " + name
}

// reviewCommand is the copyable `tmt mv` of a member rename.
func (d *workspaceDraft) reviewCommand() (string, bool) {
	if d.operation == nil || d.operation.rename == nil {
		return "", false
	}
	request := d.operation.rename
	for _, word := range []string{request.expectedName, request.name} {
		if word == "" || strings.IndexFunc(word, isControl) >= 0 {
			return "", false
		}
	}
	words := []string{"tmt", "mv"}
	if strings.HasPrefix(request.expectedName, "-") || strings.HasPrefix(request.name, "-") {
		words = append(words, "--")
	}
	return ShellLine(append(words, request.expectedName, request.name)), true
}

func (d *workspaceDraft) timerOutcome() (string, bool) {
	switch {
	case d.timerImpact == nil:
		return "Its timers may pause; refresh to check.", true
	case *d.timerImpact == 0:
		return "", false
	}
	return strconv.Itoa(*d.timerImpact) + " timers pause until resumed.", true
}

func (d *workspaceDraft) reviewText() string {
	if d.operation == nil {
		return ""
	}
	if preview := d.operation.leads; preview != nil {
		return "Nothing has changed yet.\n" + preview.Text()
	}
	if request := d.operation.rename; request != nil {
		return request.expectedName + " becomes " + request.name + ".\nNothing changes if the name changed first."
	}
	op := d.operation.membership
	if op == nil {
		return ""
	}
	name := func(id string) string {
		if member, ok := d.identities[id]; ok {
			return member.Name
		}
		return id
	}
	var lines []string
	switch op.kind {
	case "create":
		lead := "not set"
		if op.member != nil {
			lead = name(*op.member)
		}
		lines = append(lines, "New squad: "+op.name, "Lead: "+lead, "Members: "+strconv.Itoa(len(op.members)))
		for _, id := range op.members {
			lines = append(lines, "  "+name(id))
		}
	case "add":
		lines = append(lines, name(*op.member)+" joins "+op.room.name+".", "It stays in its other squads.")
	case "lead":
		lead := "nobody"
		if op.member != nil {
			lead = name(*op.member)
		}
		lines = append(lines, "Squad: "+op.room.name, "Lead: "+lead)
	case "rename-squad":
		lines = append(lines, op.room.name+" becomes "+op.name+".", "Its timers and their pause state stay the same.")
	case "remove":
		lines = append(lines, name(*op.member)+" leaves "+op.room.name+"; it keeps running.")
		outcome := "Its history and other squads stay."
		if d.losesLead {
			outcome += " " + op.room.name + " loses its lead."
		}
		timers, ok := d.timerOutcome()
		// Leaving always pauses the member's timers here, counted or not.
		if d.offerDelete && d.timerImpact == nil {
			timers = "Any timers it has in " + op.room.name + " pause until resumed."
		}
		if ok {
			outcome += " " + timers
		}
		lines = append(lines, outcome)
		if d.offerDelete {
			if len(d.linked) > 0 {
				lines = append(lines, "Stays in   "+strings.Join(d.linked, " · "))
			}
			lines = append(lines, "Close and delete   Stops this agent and deletes it from every squad.")
		}
	case "assign":
		source := "Common pool"
		if op.source != nil {
			source = op.source.name
		}
		lines = append(lines, name(*op.member)+": "+source+" → "+op.room.name, "",
			ShellLine([]string{"tmt", "ops", "sq", "add", "--squad", op.room.name, "--", *op.member}))
		if op.moveMember && op.source != nil {
			lines = append(lines, ShellLine([]string{"tmt", "ops", "sq", "rm", "--squad", op.source.name, "--", *op.member}))
		}
		if op.moveMember {
			lines = append(lines, "", "History, drafts and timers stay; source timers pause until resumed.")
		} else {
			lines = append(lines, "", "History, drafts and timers stay.")
		}
	}
	return strings.Join(lines, "\n")
}

func (d *workspaceDraft) invalidate() {
	d.controls = [4]*tui.Rect{}
	d.editorArea = tui.Rect{}
}

// workspaceRoom is a squad whose roster and row are complete.
func (a *boardApp) workspaceRoom(id string) *roomTarget {
	snapshot := a.snapshot()
	if snapshot == nil {
		return nil
	}
	complete := false
	for _, squad := range snapshot.Roster.Squads {
		if squad.RoomID == id && squad.Observation == ObservationComplete {
			complete = true
		}
	}
	row, ok := snapshot.Rows[squadTarget(id)]
	if !complete || !ok {
		return nil
	}
	name, nameOK := Str(row.Get("name"))
	revision, revisionOK := U64(row.Get("revision"))
	if !nameOK || !revisionOK {
		return nil
	}
	return &roomTarget{id: id, name: name, revision: revision}
}

// say holds a notice for the operator (App::set_notice).
func (a *boardApp) say(text string) { a.notice = &boardNotice{text: a.noticeNames(text)} }

// noticeNames shows a held name for each UUID in a notice, never acquiring
// one (notice.rs names); Talk's reference names join with the conversation.
func (a *boardApp) noticeNames(text string) string {
	name := func(id string) string {
		if snapshot := a.snapshot(); snapshot != nil {
			if member, ok := snapshot.Roster.Members[id]; ok && member != nil {
				return member.Name
			}
			for _, squad := range snapshot.Roster.Squads {
				if squad.RoomID == id {
					return squad.Name
				}
			}
		}
		return "unavailable target"
	}
	var out strings.Builder
	offset := 0
	for start := range text {
		if start < offset || start+36 > len(text) {
			continue
		}
		if candidate := text[start : start+36]; uuidLike(candidate) {
			out.WriteString(text[offset:start])
			out.WriteString(name(candidate))
			offset = start + 36
		}
	}
	out.WriteString(text[offset:])
	return sanitize(out.String())
}

// workspaceBegin opens or reopens a staged form for the selection.
func (a *boardApp) workspaceBegin(kind workspaceKind) {
	if draft := a.form; draft != nil && (!draft.shown || draft.stage == stagePending) {
		if kind == draft.kind && !(kind == kindRemoveMember && draft.stage != stagePending) {
			draft.shown = true
			leads := draft.operation != nil && draft.operation.leads != nil
			draft.reopened = (draft.stage == stageFields || draft.stage == stageReview) && !leads
			draft.fieldsButton = nil
			if draft.stage == stageReview {
				draft.review = reviewStart(draft.kind, draft.reopened)
				if leads {
					draft.review.Focus = reviewCancel(draft.reopened)
				}
			}
			draft.invalidate()
			if draft.stage == stageFields {
				typed := draft.typed
				draft.typed = ""
				a.workspaceFormNext()
				if a.input != nil {
					a.input.text = tui.NewEditor(typed)
				}
			}
			return
		}
		if draft.stage == stagePending {
			a.say(draft.kind.label() + " is still pending. Open it from Actions to inspect its result.")
			return
		}
	}
	snapshot := a.snapshot()
	if snapshot == nil {
		a.say("The workspace has not loaded.")
		return
	}
	var room *roomTarget
	var member *OpsMember
	if selected := a.workspace.Selected; selected != nil {
		switch selected.Kind {
		case TargetSquad:
			room = a.workspaceRoom(selected.Room)
		case TargetMember:
			if selected.HasRoom {
				room = a.workspaceRoom(selected.Room)
			}
			if found, ok := snapshot.Roster.Members[selected.Identity]; ok && found != nil {
				copied := *found
				member = &copied
			}
		}
	}
	if (kind == kindRemove || kind == kindRenameMember || kind == kindRemoveMember) && member == nil {
		a.say("Select a named member first.")
		return
	}
	if kind == kindRenameMember || kind == kindRemoveMember {
		// Freeze the literal name displayed on this exact selected UUID.
		row := a.selectedRow()
		name, ok := Str(Path(row, "name"))
		if row == nil || Path(row, "id") != member.ID || !ok {
			a.say("The selected agent name is unavailable; refresh before Rename.")
			return
		}
		if kind == kindRemoveMember && a.reopenDeletion(member.ID) {
			return
		}
		member.Name = name
	}
	losesLead := false
	if kind == kindRemove && room != nil {
		for _, squad := range snapshot.Roster.Squads {
			if squad.RoomID == room.id && squad.Lead != nil && *squad.Lead == member.ID {
				losesLead = true
			}
		}
	}
	var timers *int
	if a.cron.failure == nil && a.cron.cron != nil {
		count := 0
		for _, job := range a.cron.cron.jobs {
			if room != nil && member != nil && job.Job.RoomID == room.id && job.Job.OwnerID != nil && *job.Job.OwnerID == member.ID {
				count++
			}
		}
		timers = &count
	}
	var dropped string
	if draft := a.form; draft != nil && !draft.shown && (draft.stage == stageFields || draft.stage == stageReview) {
		dropped = draft.kind.label()
	}
	a.form = &workspaceDraft{kind: kind, room: room, member: member, identities: snapshot.Roster.Members, shown: true,
		timerImpact: timers, losesLead: losesLead, review: reviewStart(kind, false)}
	if kind == kindRemoveMember {
		a.form.close = &closeDialog{viewer: a.viewer()}
	}
	a.workspaceFormNext()
	if dropped != "" {
		a.say("Dropped the kept " + dropped + " draft.")
	}
}

// removeMember is x on an agent: in a squad, one choice between leaving it
// and Close and delete; in Common pool, Close and delete.
func (a *boardApp) removeMember() {
	selected := a.workspace.Selected
	if a.form == nil && selected != nil && selected.Kind == TargetMember && a.reopenDeletion(selected.Identity) {
		return
	}
	if a.form != nil && a.form.stage == stagePending || selected == nil || selected.Kind != TargetMember ||
		!selected.HasRoom {
		a.workspaceBegin(kindRemoveMember)
		return
	}
	if a.workspaceRoom(selected.Room) == nil {
		a.say("Refresh this squad before changing membership.")
		return
	}
	// An unconfirmed review holds nothing typed, so x starts over quietly.
	if a.form != nil && (a.form.kind == kindRemove || a.form.kind == kindRemoveMember && a.form.stage == stageReview) {
		a.form = nil
	}
	a.workspaceBegin(kindRemove)
	if draft := a.form; draft != nil && draft.kind == kindRemove && draft.stage == stageReview {
		draft.offerDelete = true
		for _, squad := range a.snapshot().Roster.Squads {
			if squad.RoomID != selected.Room && slices.Contains(squad.Members, selected.Identity) {
				draft.linked = append(draft.linked, singleLine(squad.Name))
			}
		}
		// The choice opens on Leave squad, the outcome that deletes nothing.
		draft.review = tui.DialogState{Focus: tui.Focus{Kind: tui.FocusButtons}}
	}
}

// workspaceDeleteInstead turns x's choice into the Close and delete review of
// the same agent.
func (a *boardApp) workspaceDeleteInstead() {
	draft := a.form
	if draft == nil || !draft.offerDelete || draft.stage != stageReview || draft.member == nil {
		return
	}
	a.form = nil
	if selected := a.workspace.Selected; selected == nil || selected.Kind != TargetMember || selected.Identity != draft.member.ID {
		a.say("The selected agent changed; select it and try again.")
		return
	}
	a.workspaceBegin(kindRemoveMember)
}

// workspaceFormNext asks the next field, or freezes the operation for review.
func (a *boardApp) workspaceFormNext() {
	draft := a.form
	// Each step starts in its field: a button that kept the focus would take
	// the keys, and the typed text would go nowhere.
	draft.fieldsButton = nil
	prompts := draft.prompts()
	index := len(draft.values)
	if draft.kind == kindCreate && index >= 2 && !(draft.values[index-1] == "" && index > 2) {
		index = 2
	}
	if index < len(prompts) {
		a.input = &boardInput{prompt: draft.title() + " · " + prompts[index]}
		return
	}
	if draft.kind == kindRemoveMember {
		draft.stage, draft.review = stageReview, reviewStart(draft.kind, draft.reopened)
		draft.invalidate()
		return
	}
	// The last field is taken: its prompt must not stay in the footer.
	a.input = nil
	operation, err := draft.operationOf()
	if err != nil {
		draft.stage, draft.result = stageResult, "Not applied: "+err.Error()
		a.say(err.Error())
		return
	}
	draft.operation, draft.stage, draft.review = operation, stageReview, reviewStart(draft.kind, draft.reopened)
	draft.invalidate()
	draft.scroll = tui.ScrollState{}
}

// workspaceSubmitField takes the editor's text as the current field.
func (a *boardApp) workspaceSubmitField(text string) {
	draft := a.form
	if draft == nil || draft.stage != stageFields {
		a.say("This workspace form is no longer editable.")
		return
	}
	if err := draft.validateField(strings.TrimSpace(text)); err != nil {
		a.workspaceFormNext()
		if a.input != nil {
			a.input.text = tui.NewEditor(text)
		}
		a.say(err.Error())
		return
	}
	if draft.kind != kindRenameMember {
		text = strings.TrimSpace(text)
	}
	draft.values = append(draft.values, text)
	a.workspaceFormNext()
}

// workspaceClose hides the form with what it holds: the same key reopens
// it at its stage with the field's typed text. A result keeps nothing.
func (a *boardApp) workspaceClose() {
	draft := a.form
	if draft == nil {
		return
	}
	if draft.kind == kindRemoveMember && draft.stage != stageReview {
		// The member's row shows it and opens it again. A member that changed
		// meanwhile is a new question.
		if result := draft.close.result; result != nil && result.kind == "changed" {
			delete(a.deletions, draft.member.ID)
		}
		a.form = nil
		return
	}
	if draft.stage == stageReview && draft.operation != nil && draft.operation.leads != nil {
		message := "Nothing was changed."
		draft.stage, draft.result, draft.shown = stageResult, message, false
		draft.invalidate()
		a.say(message)
		return
	}
	// A Leave squad review holds nothing typed, so closing it keeps nothing.
	if draft.stage == stageResult || draft.stage == stageReview && draft.kind == kindRemove {
		a.form = nil
		return
	}
	if draft.stage == stageFields {
		if a.input != nil {
			draft.typed = a.input.text.String()
		}
		a.input = nil
	}
	draft.shown = false
	draft.invalidate()
}

// finishedMemberRename takes Core's rename outcome for the frozen request.
func (a *boardApp) finishedMemberRename(request renameRequest, outcome string, name string, changed bool, err *SquadError) {
	draft := a.form
	if draft == nil || draft.kind != kindRenameMember || draft.stage != stagePending || draft.operation == nil ||
		draft.operation.rename == nil || *draft.operation.rename != request {
		return
	}
	was := request.expectedName
	var message string
	switch {
	case err != nil:
		lead := "It is not known whether " + was + " was renamed"
		switch err.Code {
		case "INVALID_NAME", "NAME_ALREADY_ACTIVE", "API_INPUT_INVALID", "STORAGE_NOT_WRITABLE":
			lead = "Not renamed"
		}
		message = lead + ": " + strings.TrimSuffix(err.Message, ".") + ". Nothing is retried automatically."
	case outcome == "applied" && changed:
		message = was + " is " + name + " now. It keeps its squads, history and timers."
	case outcome == "applied":
		message = "Nothing to change: the name is " + name + " already."
	case outcome == "conflict":
		message = "Not renamed: somebody renamed " + was + " to " + name + " in the meantime. Close, then rename " + name + " if you still want to."
	default:
		message = "Not renamed: " + was + " was deleted in the meantime."
	}
	message = safe(message)
	draft.stage, draft.result = stageResult, message
	draft.invalidate()
	draft.scroll = tui.ScrollState{}
	a.say(message)
}
