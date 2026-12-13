package ops

import (
	"strconv"
	"strings"
	"unicode"
)

// The checklist service (checklist.rs): admission against Core, then
// one stored document per room or conversation.

type ChecklistRoomView struct {
	ID                 ChecklistID
	Name               *string
	Available, Manager bool
}

type ChecklistMemberView struct {
	ID      ChecklistID
	Name    *string
	Retired bool
}

type ChecklistItemView struct {
	Item              ChecklistItem
	AssigneeLabel     *string
	AssigneeAvailable bool
}

// ChecklistCurrent is a checklist as one caller may see it.
type ChecklistCurrent struct {
	Room              ChecklistRoomView
	Member            *ChecklistMemberView
	ChecklistID       *ChecklistID
	InventoryRevision *uint64
	Items             []ChecklistItemView
	Deletion          *ChecklistTombstone
}

type ChecklistFilter struct {
	IncludeArchived bool
	// Completion is "", "open" or "complete".
	Completion string
	Assignee   *ChecklistID
}

type ChecklistApplied struct {
	Current      ChecklistCurrent
	ItemID       *ChecklistID
	ItemRevision *uint64
	Changed      bool
}

type checklistAdmission struct {
	room   ChecklistRoomView
	member *ChecklistMemberView
	roster []*Member
}

// openItem is an item still to do.
func openItem(item ChecklistItem) bool { return !item.Archived && !item.Complete }

// ChecklistService admits one actor to one room's (or conversation's) checklist.
type ChecklistService struct {
	core    *Core
	actorID ChecklistID
	store   *checklistStore
	reading bool
}

func checklistPort(code ChecklistCode, err *SquadError) *ChecklistError {
	return checklistErr(code, err.Error())
}

func noChecklistActor() *ChecklistError {
	return checklistErr(ChecklistForbidden, "No admitted caller or recorded active user.")
}

func noChecklistPerson() *ChecklistError {
	return checklistErr(ChecklistForbidden, "No admitted caller or configured person.")
}

// Person is Core's configured person (user.person), nil if none.
func Person(core *Core) (*Me, *SquadError) {
	shown, err := core.API("user.person", Obj())
	if err != nil {
		if err.Code == "API_INPUT_INVALID" {
			return nil, newError("SQUAD_CORE_UNSUPPORTED", "This tmt does not offer user.person; update tmt.")
		}
		return nil, err
	}
	person := Path(shown, "person")
	if person == nil {
		return nil, nil
	}
	id, idOK := Str(Path(person, "identityId"))
	name, nameOK := Str(Path(person, "name"))
	if !idOK || !nameOK {
		return nil, unavailable("user.person returned no identity.")
	}
	return &Me{id, name}, nil
}

func (s *ChecklistService) user() (*Me, *ChecklistError) {
	if s.reading {
		return checklistPerson(s.core)
	}
	user, err := CurrentUser(s.core)
	if err != nil {
		return nil, checklistPort(ChecklistForbidden, err)
	}
	return user, nil
}

func checklistPerson(core *Core) (*Me, *ChecklistError) {
	person, err := Person(core)
	if err != nil {
		code := ChecklistForbidden
		if err.Code == "SQUAD_CORE_UNSUPPORTED" {
			code = ChecklistCoreUnsupported
		}
		return nil, checklistPort(code, err)
	}
	return person, nil
}

func buildChecklistService(core *Core, room ChecklistID, member *ChecklistID, reading bool) (*ChecklistService, *ChecklistError) {
	caller, err := CallerIdentity(core)
	if err != nil {
		return nil, checklistPort(ChecklistForbidden, err)
	}
	var actor *Me
	if caller != nil {
		actor = &caller.Me
	} else {
		service := &ChecklistService{core: core, reading: reading}
		user, cerr := service.user()
		if cerr != nil {
			return nil, cerr
		}
		if user == nil {
			return nil, nil
		}
		actor = user
	}
	shown, err := core.API("storage.root", Obj())
	if err != nil {
		return nil, checklistStorage(err.Error())
	}
	root, ok := Str(Path(shown, "dataRoot"))
	if !ok {
		return nil, checklistStorage("storage.root returned no dataRoot.")
	}
	actorID, cerr := ParseChecklistID(actor.ID)
	if cerr != nil {
		return nil, cerr
	}
	store, cerr := newChecklistStore(root, room, member)
	if cerr != nil {
		return nil, cerr
	}
	return &ChecklistService{core, actorID, store, reading}, nil
}

// NewChecklistService admits a writer to a room list.
func NewChecklistService(core *Core, room ChecklistID) (*ChecklistService, *ChecklistError) {
	service, err := buildChecklistService(core, room, nil, false)
	if err == nil && service == nil {
		err = noChecklistActor()
	}
	return service, err
}

// ReadingChecklistService admits a reader; nil without an actor.
func ReadingChecklistService(core *Core, room ChecklistID, member *ChecklistID) (*ChecklistService, *ChecklistError) {
	return buildChecklistService(core, room, member, true)
}

// ConversationChecklistService admits a writer to a member's conversation list.
func ConversationChecklistService(core *Core, room, member ChecklistID) (*ChecklistService, *ChecklistError) {
	service, err := buildChecklistService(core, room, &member, false)
	if err == nil && service == nil {
		err = noChecklistActor()
	}
	return service, err
}

func (s *ChecklistService) conversationChecklistID() *ChecklistID {
	if s.store.memberID == nil {
		return nil
	}
	id := ConversationChecklistID(s.store.roomID, *s.store.memberID)
	return &id
}

// activeIdentity is the identity's name when it exists and is not retired.
func activeIdentity(core *Core, id ChecklistID, code ChecklistCode) (string, *ChecklistError) {
	refs, err := core.API("references.resolve", Obj("identityIds", []any{string(id)}))
	if err != nil {
		return "", checklistPort(code, err)
	}
	identity := Path(refs, "identities", "0")
	if list, ok := Arr(Path(refs, "identities")); ok && len(list) > 0 {
		identity = list[0]
	} else {
		identity = nil
	}
	gotID, _ := Str(Path(identity, "id"))
	found, _ := Path(identity, "found").(bool)
	retired, isBool := Path(identity, "retired").(bool)
	if gotID != string(id) || !found || !isBool || retired {
		return "", checklistErr(code, "The exact identity is unavailable.")
	}
	name, ok := Str(Path(identity, "name"))
	if !ok {
		return "", checklistErr(code, "Core returned no identity name.")
	}
	return name, nil
}

func firstOf(value any) any {
	if list, ok := Arr(value); ok && len(list) > 0 {
		return list[0]
	}
	return nil
}

func (s *ChecklistService) admit(write, manager bool, assignment *ChecklistID) (checklistAdmission, *ChecklistAssignee, *ChecklistError) {
	if _, err := activeIdentity(s.core, s.actorID, ChecklistForbidden); err != nil {
		return checklistAdmission{}, nil, err
	}
	if s.reading && write {
		return checklistAdmission{}, nil, checklistErr(ChecklistForbidden, "This checklist service was admitted for reading only.")
	}
	person, cerr := s.user()
	if cerr != nil {
		return checklistAdmission{}, nil, cerr
	}
	user := person != nil && person.ID == string(s.actorID)
	refs, err := s.core.API("references.resolve", Obj("roomIds", []any{string(s.store.roomID)}))
	if err != nil {
		return checklistAdmission{}, nil, checklistPort(ChecklistRoomUnavailable, err)
	}
	room := firstOf(Path(refs, "rooms"))
	roomID, _ := Str(Path(room, "id"))
	found, foundOK := Path(room, "found").(bool)
	retired, retiredOK := Path(room, "retired").(bool)
	if roomID != string(s.store.roomID) || !foundOK || found && !retiredOK {
		return checklistAdmission{}, nil, checklistErr(ChecklistRoomUnavailable, "Core returned an incomplete room reference.")
	}
	conversation, cerr := s.memberView(write)
	if cerr != nil {
		return checklistAdmission{}, nil, cerr
	}
	if !found || retired {
		if write {
			return checklistAdmission{}, nil, checklistErr(ChecklistRoomUnavailable, "The exact room is absent or retired.")
		}
		if !user {
			return checklistAdmission{}, nil, checklistErr(ChecklistForbidden, "Only the recorded active user may inspect an unavailable room by UUID.")
		}
		return checklistAdmission{room: ChecklistRoomView{ID: s.store.roomID, Manager: true}, member: conversation}, nil, nil
	}
	shown, err := s.core.JSON("room", "show", string(s.store.roomID))
	if err != nil {
		return checklistAdmission{}, nil, checklistPort(ChecklistRoomUnavailable, err)
	}
	shownID, _ := Str(Path(shown, "room", "id"))
	full, _ := Str(Path(shown, "room", "name"))
	name, prefixed := cutPrefix(full, "squad-")
	if shownID != string(s.store.roomID) || !prefixed || !validSquadName(name) {
		return checklistAdmission{}, nil, checklistErr(ChecklistRoomUnavailable, "The exact room is not an active Squad room.")
	}
	squad := &Squad{Name: name, RoomID: string(s.store.roomID)}
	roster, _, err := squad.RosterSnapshot(s.core, false)
	if err != nil {
		return checklistAdmission{}, nil, checklistPort(ChecklistRoomUnavailable, err)
	}
	var self *Member
	for _, member := range roster {
		if member.ID == string(s.actorID) {
			self = member
			break
		}
	}
	isManager := user || self != nil && self.IsLead()
	if !user && self == nil || manager && !isManager {
		return checklistAdmission{}, nil, checklistErr(ChecklistForbidden, "The actor lacks current room or operation permission.")
	}
	var assignee *ChecklistAssignee
	if assignment != nil {
		label, cerr := activeIdentity(s.core, *assignment, ChecklistAssigneeUnavailable)
		if cerr != nil {
			return checklistAdmission{}, nil, cerr
		}
		inRoom := false
		for _, member := range roster {
			inRoom = inRoom || member.ID == string(*assignment)
		}
		if !inRoom {
			return checklistAdmission{}, nil, checklistErr(ChecklistAssigneeUnavailable, "The chosen assignee is not an active member of this room.")
		}
		assignee = &ChecklistAssignee{*assignment, label}
	}
	return checklistAdmission{ChecklistRoomView{s.store.roomID, &name, true, isManager}, conversation, roster}, assignee, nil
}

func cutPrefix(text, prefix string) (string, bool) {
	if len(text) >= len(prefix) && text[:len(prefix)] == prefix {
		return text[len(prefix):], true
	}
	return text, false
}

func (s *ChecklistService) memberView(write bool) (*ChecklistMemberView, *ChecklistError) {
	if s.store.memberID == nil {
		return nil, nil
	}
	member := *s.store.memberID
	refs, err := s.core.API("references.resolve", Obj("identityIds", []any{string(member)}))
	if err != nil {
		return nil, checklistPort(ChecklistMemberUnavailable, err)
	}
	identity := firstOf(Path(refs, "identities"))
	id, _ := Str(Path(identity, "id"))
	found, isBool := Path(identity, "found").(bool)
	if id != string(member) || !isBool {
		return nil, checklistErr(ChecklistMemberUnavailable, "Core returned an incomplete member reference.")
	}
	if !found {
		return nil, checklistErr(ChecklistMemberUnavailable, "No identity has the UUID "+string(member)+".")
	}
	retired, _ := Path(identity, "retired").(bool)
	if retired && write {
		return nil, checklistErr(ChecklistMemberUnavailable, "The member "+string(member)+" is retired: its conversation list stays readable and takes no writes.")
	}
	view := &ChecklistMemberView{ID: member, Retired: retired}
	if name, ok := Str(Path(identity, "name")); ok {
		view.Name = &name
	}
	return view, nil
}

func projectChecklist(admission checklistAdmission, document *ChecklistDocument, itemID *ChecklistID) ChecklistCurrent {
	current := ChecklistCurrent{Room: admission.room, Member: admission.member, Items: []ChecklistItemView{}}
	if document == nil {
		return current
	}
	id, revision := document.ChecklistID, document.InventoryRevision
	current.ChecklistID, current.InventoryRevision = &id, &revision
	for _, item := range document.Items {
		view := ChecklistItemView{Item: item.clone()}
		if item.Assignee != nil {
			for _, member := range admission.roster {
				if member.ID == string(item.Assignee.ID) {
					name := member.Name
					view.AssigneeLabel, view.AssigneeAvailable = &name, true
					break
				}
			}
			if view.AssigneeLabel == nil {
				label := item.Assignee.Label
				view.AssigneeLabel = &label
			}
		}
		current.Items = append(current.Items, view)
	}
	if itemID != nil {
		for _, tombstone := range document.Deleted {
			if tombstone.ItemID == *itemID {
				t := tombstone
				current.Deletion = &t
				break
			}
		}
	}
	return current
}

// List is the filtered checklist and its unfiltered item count.
func (s *ChecklistService) List(filter ChecklistFilter) (ChecklistCurrent, int, *ChecklistError) {
	admission, _, err := s.admit(false, false, nil)
	if err != nil {
		return ChecklistCurrent{}, 0, err
	}
	document, err := s.store.read()
	if err != nil {
		return ChecklistCurrent{}, 0, err
	}
	current := projectChecklist(admission, document, nil)
	total := len(current.Items)
	kept := current.Items[:0]
	for _, view := range current.Items {
		completion := "open"
		if view.Item.Complete {
			completion = "complete"
		}
		if (filter.IncludeArchived || !view.Item.Archived) && (filter.Completion == "" || filter.Completion == completion) &&
			(filter.Assignee == nil || view.Item.Assignee != nil && view.Item.Assignee.ID == *filter.Assignee) {
			kept = append(kept, view)
		}
	}
	current.Items = kept
	return current, total, nil
}

// Show is one item of the exact checklist.
func (s *ChecklistService) Show(checklistID, itemID ChecklistID) (ChecklistCurrent, *ChecklistError) {
	admission, _, err := s.admit(false, false, nil)
	if err != nil {
		return ChecklistCurrent{}, err
	}
	document, err := s.store.read()
	if err != nil {
		return ChecklistCurrent{}, err
	}
	current := projectChecklist(admission, document, &itemID)
	if document == nil || document.ChecklistID != checklistID {
		return ChecklistCurrent{}, checklistErr(ChecklistNotFound, "The exact checklist was not found.")
	}
	for _, tombstone := range document.Deleted {
		if tombstone.ItemID == itemID {
			failure := checklistErr(ChecklistDeleted, "The exact item is deleted.")
			failure.Current = &current
			return ChecklistCurrent{}, failure
		}
	}
	var items []ChecklistItemView
	for _, view := range current.Items {
		if view.Item.ID == itemID {
			items = append(items, view)
		}
	}
	if len(items) == 0 {
		return ChecklistCurrent{}, checklistErr(ChecklistNotFound, "The exact item was not found.")
	}
	current.Items = items
	return current, nil
}

// Events is a page of the list's mutation log.
func (s *ChecklistService) Events(after, limit uint64) (ChecklistPage, *ChecklistError) {
	if _, _, err := s.admit(false, false, nil); err != nil {
		return ChecklistPage{}, err
	}
	return s.store.events(after, limit)
}

// Apply admits, re-admits under the writer, and applies one request.
func (s *ChecklistService) Apply(request *ChecklistRequest) (ChecklistApplied, *ChecklistError) {
	if err := request.Action.validate(); err != nil {
		return ChecklistApplied{}, err
	}
	if request.RoomID != s.store.roomID {
		return ChecklistApplied{}, checklistInvalid("Request room differs from the admitted service room.")
	}
	if derived := s.conversationChecklistID(); derived != nil && request.ChecklistID != *derived {
		return ChecklistApplied{}, checklistInvalid("A conversation list has exactly one checklist UUID, derived from its room and member.")
	}
	// Refuse unauthorized operations before creating any storage.
	_, provisional, err := s.admit(true, request.Action.manager(), request.Action.assignment())
	if err != nil {
		return ChecklistApplied{}, err
	}
	var applied ChecklistApplied
	err = s.store.update(func(document **ChecklistDocument) (*AppliedChange, *ChecklistError) {
		before := (*document).clone()
		stamp := ChecklistStamp{s.actorID, nowMS()}
		outcome, mutationErr := applyChecklist(document, request, provisional, stamp)
		// A newly created list belongs to this conversation.
		if *document != nil && s.store.memberID != nil {
			member := *s.store.memberID
			(*document).MemberID = &member
		}
		// Recheck once under the writer; a refusal rolls the candidate back.
		admission, assignee, err := s.admit(true, request.Action.manager(), request.Action.assignment())
		if err != nil {
			return nil, err
		}
		if mutationErr != nil {
			if mutationErr.Code == ChecklistConflict || mutationErr.Code == ChecklistDeleted {
				current := projectChecklist(admission, before, request.Action.itemID())
				mutationErr.Current = &current
			}
			return nil, mutationErr
		}
		if assignee != nil && outcome.changed {
			for i := range (*document).Items {
				if id := request.Action.itemID(); id != nil && (*document).Items[i].ID == *id {
					label := *assignee
					(*document).Items[i].Assignee = &label
				}
			}
		}
		applied = ChecklistApplied{projectChecklist(admission, *document, request.Action.itemID()), request.Action.itemID(), outcome.itemRevision, outcome.changed}
		return outcome.event, nil
	})
	if err != nil {
		return ChecklistApplied{}, err
	}
	return applied, nil
}

// ResolveChecklistMember is a UUID or a name of an existing identity.
func ResolveChecklistMember(core *Core, selector string) (ChecklistID, *ChecklistError) {
	if id, err := ParseChecklistID(selector); err == nil {
		refs, serr := core.API("references.resolve", Obj("identityIds", []any{string(id)}))
		if serr != nil {
			return "", checklistPort(ChecklistMemberUnavailable, serr)
		}
		identity := firstOf(Path(refs, "identities"))
		got, _ := Str(Path(identity, "id"))
		if found, _ := Path(identity, "found").(bool); got == string(id) && found {
			return id, nil
		}
		return "", checklistErr(ChecklistMemberUnavailable, "No identity has the UUID "+string(id)+".")
	}
	found, err := lookupIdentity(core, selector)
	if err != nil {
		return "", checklistPort(ChecklistMemberUnavailable, err)
	}
	if found == nil {
		return "", checklistErr(ChecklistMemberUnavailable, "No active identity is named "+rustDebugString(selector)+".")
	}
	return ParseChecklistID(found.ID)
}

// rustDebugString quotes text as Rust's {:?} does for a str.
func rustDebugString(text string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, c := range text {
		switch c {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if unicode.IsPrint(c) || c == ' ' {
				b.WriteRune(c)
			} else {
				b.WriteString(`\u{` + strconv.FormatInt(int64(c), 16) + `}`)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// ChecklistPreview is the list as its reader sees it and the room's names.
type ChecklistPreview struct {
	ActorID ChecklistID
	Current ChecklistCurrent
	Members []ChecklistMemberName
}

type ChecklistMemberName struct {
	ID   ChecklistID
	Name string
}

// Preview is the whole list with the roster's names, for the board.
func (s *ChecklistService) Preview() (ChecklistPreview, *ChecklistError) {
	admission, _, err := s.admit(false, false, nil)
	if err != nil {
		return ChecklistPreview{}, err
	}
	document, err := s.store.read()
	if err != nil {
		return ChecklistPreview{}, err
	}
	preview := ChecklistPreview{ActorID: s.actorID, Current: projectChecklist(admission, document, nil)}
	for _, member := range admission.roster {
		id, err := ParseChecklistID(member.ID)
		if err != nil {
			return ChecklistPreview{}, err
		}
		preview.Members = append(preview.Members, ChecklistMemberName{id, member.Name})
	}
	return preview, nil
}
