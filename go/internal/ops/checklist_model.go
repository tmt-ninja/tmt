package ops

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

// The checklist document and its mutations (checklist/model.rs).

const (
	checklistVersion = 2
)

// ChecklistCode is a checklist failure class.
type ChecklistCode string

const (
	ChecklistInputInvalid        ChecklistCode = "CHECKLIST_INPUT_INVALID"
	ChecklistForbidden           ChecklistCode = "CHECKLIST_FORBIDDEN"
	ChecklistRoomUnavailable     ChecklistCode = "CHECKLIST_ROOM_UNAVAILABLE"
	ChecklistAssigneeUnavailable ChecklistCode = "CHECKLIST_ASSIGNEE_UNAVAILABLE"
	ChecklistMemberUnavailable   ChecklistCode = "CHECKLIST_MEMBER_UNAVAILABLE"
	ChecklistNotFound            ChecklistCode = "CHECKLIST_NOT_FOUND"
	ChecklistDeleted             ChecklistCode = "CHECKLIST_DELETED"
	ChecklistStateInvalid        ChecklistCode = "CHECKLIST_STATE_INVALID"
	ChecklistConflict            ChecklistCode = "CHECKLIST_CONFLICT"
	ChecklistStorageError        ChecklistCode = "CHECKLIST_STORAGE_ERROR"
	ChecklistOutcomeUnknown      ChecklistCode = "CHECKLIST_OUTCOME_UNKNOWN"
	ChecklistCoreUnsupported     ChecklistCode = "CHECKLIST_CORE_UNSUPPORTED"
)

// ChecklistError is a refused or failed checklist operation.
type ChecklistError struct {
	Code    ChecklistCode
	Message string
	Current *ChecklistCurrent
}

func (e *ChecklistError) Error() string { return e.Message + " (" + string(e.Code) + ")" }

func checklistErr(code ChecklistCode, message string) *ChecklistError {
	return &ChecklistError{Code: code, Message: message}
}

func checklistStorage(message string) *ChecklistError {
	return checklistErr(ChecklistStorageError, message)
}

func checklistInvalid(message string) *ChecklistError {
	return checklistErr(ChecklistInputInvalid, message)
}

func checklistConflict(message string) *ChecklistError {
	return checklistErr(ChecklistConflict, message)
}

// ChecklistID is a lowercase hyphenated UUID.
type ChecklistID string

func ParseChecklistID(text string) (ChecklistID, *ChecklistError) {
	valid := len(text) == 36
	for i := 0; valid && i < len(text); i++ {
		c := text[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			valid = c == '-'
		} else {
			valid = c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
		}
	}
	if !valid {
		return "", checklistInvalid("Expected a hyphenated UUID.")
	}
	return ChecklistID(strings.ToLower(text)), nil
}

// ShortIn is the shortest prefix (at least four characters, not ending in
// '-') no other id starts with.
func (id ChecklistID) ShortIn(ids []ChecklistID) string {
	text := string(id)
	for length := 4; length < len(text); length++ {
		prefix := text[:length]
		if strings.HasSuffix(prefix, "-") {
			continue
		}
		unique := true
		for _, other := range ids {
			if other != id && strings.HasPrefix(string(other), prefix) {
				unique = false
				break
			}
		}
		if unique {
			return prefix
		}
	}
	return text
}

// ConversationChecklistID is the fixed checklist id of one member's
// conversation in one room (a v5-style UUID from SHA-256).
func ConversationChecklistID(room, member ChecklistID) ChecklistID {
	digest := sha256.Sum256([]byte("tmt-ops/conversation-checklist/v1\n" + string(room) + "\n" + string(member)))
	var bytes [16]byte
	copy(bytes[:], digest[:16])
	bytes[6] = bytes[6]&0x0f | 0x50
	bytes[8] = bytes[8]&0x3f | 0x80
	h := hex.EncodeToString(bytes[:])
	return ChecklistID(h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32])
}

// ItemContent is an item's text.
type ItemContent struct {
	Title           string
	Body, Reference *string
}

func newItemContent(title string, body, reference *string) (ItemContent, *ChecklistError) {
	if body != nil && *body == "" {
		body = nil
	}
	content := ItemContent{title, body, reference}
	return content, content.validate()
}

func hasControl(text string, allowed string) bool {
	return strings.IndexFunc(text, func(c rune) bool { return isControl(c) && !strings.ContainsRune(allowed, c) }) >= 0
}

func (c ItemContent) validate() *ChecklistError {
	if len(c.Title) > 1024 || strings.TrimSpace(c.Title) == "" || hasControl(c.Title, "") || !utf8.ValidString(c.Title) {
		return checklistInvalid("Title must be nonblank, without controls, and at most 1024 UTF-8 bytes.")
	}
	if c.Body != nil && (len(*c.Body) > 65536 || hasControl(*c.Body, "\n\r\t")) {
		return checklistInvalid("Body must be at most 65536 UTF-8 bytes; only line breaks and tab controls are allowed.")
	}
	if c.Reference != nil {
		if len(*c.Reference) > 4096 {
			return checklistInvalid("Reference exceeds 4096 UTF-8 bytes.")
		}
		if _, err := webLink(*c.Reference); err != nil {
			return checklistInvalid(err.Error())
		}
	}
	return nil
}

type ChecklistAssignee struct {
	ID    ChecklistID
	Label string
}

type ChecklistStamp struct {
	By   ChecklistID
	AtMS uint64
}

type ChecklistItem struct {
	ID                 ChecklistID
	Revision           uint64
	Content            ItemContent
	Assignee           *ChecklistAssignee
	Complete, Archived bool
	Added, LastChanged *ChecklistStamp
}

func (i *ChecklistItem) clone() ChecklistItem {
	copied := *i
	if i.Assignee != nil {
		a := *i.Assignee
		copied.Assignee = &a
	}
	return copied
}

func equalString(a, b *string) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

func (i ChecklistItem) equal(o ChecklistItem) bool {
	stamp := func(a, b *ChecklistStamp) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
	assignee := (i.Assignee == nil) == (o.Assignee == nil) && (i.Assignee == nil || *i.Assignee == *o.Assignee)
	return i.ID == o.ID && i.Revision == o.Revision && i.Content.Title == o.Content.Title && equalString(i.Content.Body, o.Content.Body) &&
		equalString(i.Content.Reference, o.Content.Reference) && assignee && i.Complete == o.Complete && i.Archived == o.Archived &&
		stamp(i.Added, o.Added) && stamp(i.LastChanged, o.LastChanged)
}

type ChecklistTombstone struct {
	ItemID           ChecklistID
	DeletionRevision uint64
}

type ChecklistDocument struct {
	RoomID            ChecklistID
	MemberID          *ChecklistID
	ChecklistID       ChecklistID
	InventoryRevision uint64
	Items             []ChecklistItem
	Deleted           []ChecklistTombstone
}

func (d *ChecklistDocument) clone() *ChecklistDocument {
	if d == nil {
		return nil
	}
	copied := *d
	copied.Items = make([]ChecklistItem, len(d.Items))
	for i := range d.Items {
		copied.Items[i] = d.Items[i].clone()
	}
	copied.Deleted = slices.Clone(d.Deleted)
	return &copied
}

func (d *ChecklistDocument) equal(o *ChecklistDocument) bool {
	if d == nil || o == nil {
		return d == o
	}
	member := (d.MemberID == nil) == (o.MemberID == nil) && (d.MemberID == nil || *d.MemberID == *o.MemberID)
	return d.RoomID == o.RoomID && member && d.ChecklistID == o.ChecklistID && d.InventoryRevision == o.InventoryRevision &&
		slices.EqualFunc(d.Items, o.Items, ChecklistItem.equal) && slices.Equal(d.Deleted, o.Deleted)
}

// ChecklistEdit holds the supplied fields: nil leaves one; a nil inner
// pointer clears an optional one.
type ChecklistEdit struct {
	Title           *string
	Body, Reference **string
}

type MutationKind uint8

const (
	MutationEdit MutationKind = iota
	MutationAssign
	MutationUnassign
	MutationComplete
	MutationReopen
	MutationArchive
	MutationRestore
	MutationDelete
)

type ChecklistMutation struct {
	Kind              MutationKind
	Edit              ChecklistEdit
	Assignee          ChecklistID
	InventoryRevision uint64
	Confirm           struct {
		ItemID       ChecklistID
		ItemRevision uint64
	}
}

type ActionKind uint8

const (
	ActionCreate ActionKind = iota
	ActionItem
	ActionReorder
)

// ChecklistAction is one request against a checklist.
type ChecklistAction struct {
	Kind ActionKind
	// Create
	ItemID            ChecklistID
	InventoryAbsent   bool
	InventoryRevision uint64
	Content           ItemContent
	Assignee          *ChecklistID
	// Item
	Revision uint64
	Mutation ChecklistMutation
	// Reorder
	Order []ChecklistID
}

func (a *ChecklistAction) manager() bool {
	switch a.Kind {
	case ActionCreate:
		return a.Assignee != nil
	case ActionItem:
		switch a.Mutation.Kind {
		case MutationEdit, MutationComplete, MutationReopen:
			return false
		}
	}
	return true
}

func (a *ChecklistAction) assignment() *ChecklistID {
	switch {
	case a.Kind == ActionCreate:
		return a.Assignee
	case a.Kind == ActionItem && a.Mutation.Kind == MutationAssign:
		return &a.Mutation.Assignee
	}
	return nil
}

func (a *ChecklistAction) itemID() *ChecklistID {
	if a.Kind == ActionReorder {
		return nil
	}
	return &a.ItemID
}

type ChecklistRequest struct {
	RoomID, ChecklistID ChecklistID
	Action              ChecklistAction
}

func uniqueIDs(ids []ChecklistID) bool {
	seen := map[ChecklistID]bool{}
	for _, id := range ids {
		if seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func (a *ChecklistAction) validate() *ChecklistError {
	switch a.Kind {
	case ActionCreate:
		if err := a.Content.validate(); err != nil {
			return err
		}
		if !a.InventoryAbsent && a.InventoryRevision == 0 {
			return checklistInvalid("Inventory expectations must be positive.")
		}
	case ActionItem:
		if a.Revision == 0 {
			return checklistInvalid("Item expectations must be positive.")
		}
		m := a.Mutation
		if m.Kind == MutationDelete && (m.InventoryRevision == 0 || m.Confirm.ItemID != a.ItemID || m.Confirm.ItemRevision != a.Revision) {
			return checklistInvalid("Delete needs confirmation of this exact item UUID and revision.")
		}
		if m.Kind == MutationEdit {
			title := "unchanged"
			if m.Edit.Title != nil {
				title = *m.Edit.Title
			}
			var body, reference *string
			if m.Edit.Body != nil {
				body = *m.Edit.Body
			}
			if m.Edit.Reference != nil {
				reference = *m.Edit.Reference
			}
			if _, err := newItemContent(title, body, reference); err != nil {
				return err
			}
		}
	case ActionReorder:
		if a.InventoryRevision == 0 || !uniqueIDs(a.Order) {
			return checklistInvalid("Reorder needs a positive revision and unique UUIDs.")
		}
	}
	return nil
}

func nextRevision(revision uint64) (uint64, *ChecklistError) {
	if revision == ^uint64(0) {
		return 0, checklistStorage("Checklist revision space exhausted.")
	}
	return revision + 1, nil
}

var eventActions = [...]string{"add", "edit", "assign", "unassign", "complete", "reopen", "archive", "restore", "delete", "reorder"}

// AppliedChange is one logged mutation.
type AppliedChange struct {
	Action   string
	ItemID   *ChecklistID
	Revision uint64
	By       ChecklistID
	AtMS     uint64
}

type checklistOutcome struct {
	changed      bool
	itemRevision *uint64
	event        *AppliedChange
}

// applyChecklist is model.rs apply.
func applyChecklist(document **ChecklistDocument, request *ChecklistRequest, assignee *ChecklistAssignee, stamp ChecklistStamp) (checklistOutcome, *ChecklistError) {
	if err := request.Action.validate(); err != nil {
		return checklistOutcome{}, err
	}
	action := &request.Action
	d := *document
	if action.Kind == ActionCreate {
		switch {
		case d == nil && action.InventoryAbsent:
		case d != nil && !action.InventoryAbsent && d.ChecklistID == request.ChecklistID && d.InventoryRevision == action.InventoryRevision:
		default:
			return checklistOutcome{}, checklistConflict("Checklist identity or inventory expectation changed.")
		}
		if d != nil {
			for _, t := range d.Deleted {
				if t.ItemID == action.ItemID {
					return checklistOutcome{}, checklistErr(ChecklistDeleted, "A deleted item UUID cannot be reused.")
				}
			}
			for _, i := range d.Items {
				if i.ID == action.ItemID {
					return checklistOutcome{}, checklistConflict("The item UUID already exists.")
				}
			}
		}
		content, err := newItemContent(action.Content.Title, action.Content.Body, action.Content.Reference)
		if err != nil {
			return checklistOutcome{}, err
		}
		added := stamp
		changed := stamp
		item := ChecklistItem{ID: action.ItemID, Revision: 1, Content: content, Assignee: assignee, Added: &added, LastChanged: &changed}
		if d != nil {
			revision, err := nextRevision(d.InventoryRevision)
			if err != nil {
				return checklistOutcome{}, err
			}
			d.InventoryRevision = revision
			d.Items = append(d.Items, item)
		} else {
			*document = &ChecklistDocument{RoomID: request.RoomID, ChecklistID: request.ChecklistID, InventoryRevision: 1, Items: []ChecklistItem{item}}
		}
		one := uint64(1)
		id := action.ItemID
		return checklistOutcome{true, &one, &AppliedChange{"add", &id, 1, stamp.By, stamp.AtMS}}, nil
	}
	if d == nil {
		return checklistOutcome{}, checklistErr(ChecklistNotFound, "The checklist is absent.")
	}
	if d.ChecklistID != request.ChecklistID {
		return checklistOutcome{}, checklistConflict("The exact checklist UUID changed.")
	}
	if action.Kind == ActionReorder {
		if d.InventoryRevision != action.InventoryRevision {
			return checklistOutcome{}, checklistConflict("The inventory revision changed.")
		}
		current := make([]ChecklistID, len(d.Items))
		for i, item := range d.Items {
			current[i] = item.ID
		}
		sortedOrder := slices.Clone(action.Order)
		sortedCurrent := slices.Clone(current)
		sort.Slice(sortedOrder, func(i, j int) bool { return sortedOrder[i] < sortedOrder[j] })
		sort.Slice(sortedCurrent, func(i, j int) bool { return sortedCurrent[i] < sortedCurrent[j] })
		if len(action.Order) != len(d.Items) || !slices.Equal(sortedOrder, sortedCurrent) {
			return checklistOutcome{}, checklistInvalid("Reorder must include every nondeleted item, including archived items, exactly once.")
		}
		if slices.Equal(current, action.Order) {
			return checklistOutcome{}, nil
		}
		revision, err := nextRevision(d.InventoryRevision)
		if err != nil {
			return checklistOutcome{}, err
		}
		d.InventoryRevision = revision
		byID := map[ChecklistID]ChecklistItem{}
		for _, item := range d.Items {
			byID[item.ID] = item
		}
		d.Items = d.Items[:0]
		for _, id := range action.Order {
			d.Items = append(d.Items, byID[id])
		}
		return checklistOutcome{true, nil, &AppliedChange{"reorder", nil, d.InventoryRevision, stamp.By, stamp.AtMS}}, nil
	}
	for _, t := range d.Deleted {
		if t.ItemID == action.ItemID {
			return checklistOutcome{}, checklistErr(ChecklistDeleted, "The exact item is deleted.")
		}
	}
	index := slices.IndexFunc(d.Items, func(i ChecklistItem) bool { return i.ID == action.ItemID })
	if index < 0 {
		return checklistOutcome{}, checklistErr(ChecklistNotFound, "The exact item was not found.")
	}
	item := &d.Items[index]
	if item.Revision != action.Revision {
		return checklistOutcome{}, checklistConflict("The item revision changed.")
	}
	mutation := action.Mutation
	id := action.ItemID
	if mutation.Kind == MutationDelete {
		if d.InventoryRevision != mutation.InventoryRevision {
			return checklistOutcome{}, checklistConflict("The inventory revision changed.")
		}
		deletion, err := nextRevision(item.Revision)
		if err != nil {
			return checklistOutcome{}, err
		}
		inventory, err := nextRevision(d.InventoryRevision)
		if err != nil {
			return checklistOutcome{}, err
		}
		d.InventoryRevision = inventory
		d.Items = slices.Delete(d.Items, index, index+1)
		d.Deleted = append(d.Deleted, ChecklistTombstone{id, deletion})
		return checklistOutcome{true, &deletion, &AppliedChange{"delete", &id, deletion, stamp.By, stamp.AtMS}}, nil
	}
	if item.Archived && mutation.Kind != MutationArchive && mutation.Kind != MutationRestore {
		return checklistOutcome{}, checklistErr(ChecklistStateInvalid, "Restore the archived item before changing it.")
	}
	before := item.clone()
	switch mutation.Kind {
	case MutationEdit:
		title, body, reference := item.Content.Title, item.Content.Body, item.Content.Reference
		if mutation.Edit.Title != nil {
			title = *mutation.Edit.Title
		}
		if mutation.Edit.Body != nil {
			body = *mutation.Edit.Body
		}
		if mutation.Edit.Reference != nil {
			reference = *mutation.Edit.Reference
		}
		content, err := newItemContent(title, body, reference)
		if err != nil {
			return checklistOutcome{}, err
		}
		item.Content = content
	case MutationAssign:
		if item.Assignee == nil || item.Assignee.ID != assignee.ID {
			target := *assignee
			item.Assignee = &target
		}
	case MutationUnassign:
		item.Assignee = nil
	case MutationComplete:
		item.Complete = true
	case MutationReopen:
		item.Complete = false
	case MutationArchive:
		item.Archived = true
	case MutationRestore:
		item.Archived = false
	}
	changed := !before.equal(*item)
	var event *AppliedChange
	if changed {
		revision, err := nextRevision(item.Revision)
		if err != nil {
			return checklistOutcome{}, err
		}
		item.Revision = revision
		last := stamp
		item.LastChanged = &last
		names := [...]string{MutationEdit: "edit", MutationAssign: "assign", MutationUnassign: "unassign", MutationComplete: "complete",
			MutationReopen: "reopen", MutationArchive: "archive", MutationRestore: "restore"}
		event = &AppliedChange{names[mutation.Kind], &id, item.Revision, stamp.By, stamp.AtMS}
	}
	revision := item.Revision
	return checklistOutcome{changed, &revision, event}, nil
}

func optionalText(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

// encode is model.rs Document::encode.
func (d *ChecklistDocument) encode() *Object {
	items := make([]any, len(d.Items))
	for i, item := range d.Items {
		var assignee any
		if item.Assignee != nil {
			assignee = Obj("id", string(item.Assignee.ID), "label", item.Assignee.Label)
		}
		completion := "open"
		if item.Complete {
			completion = "complete"
		}
		var addedBy, addedAt, changedBy, changedAt any
		if item.Added != nil {
			addedBy, addedAt = string(item.Added.By), Num(item.Added.AtMS)
		}
		if item.LastChanged != nil {
			changedBy, changedAt = string(item.LastChanged.By), Num(item.LastChanged.AtMS)
		}
		items[i] = Obj("id", string(item.ID), "revision", Num(item.Revision), "title", item.Content.Title, "body", optionalText(item.Content.Body),
			"reference", optionalText(item.Content.Reference), "assignee", assignee, "completion", completion, "archived", item.Archived,
			"addedBy", addedBy, "addedAtMs", addedAt, "lastChangedBy", changedBy, "lastChangedAtMs", changedAt)
	}
	deleted := make([]any, len(d.Deleted))
	for i, t := range d.Deleted {
		deleted[i] = Obj("roomId", string(d.RoomID), "checklistId", string(d.ChecklistID), "itemId", string(t.ItemID), "deletionRevision", Num(t.DeletionRevision))
	}
	document := Obj("version", Num(checklistVersion), "roomId", string(d.RoomID), "checklistId", string(d.ChecklistID),
		"inventoryRevision", Num(d.InventoryRevision), "items", items, "deleted", deleted)
	// A room list's bytes are unchanged: only a conversation list has the field.
	if d.MemberID != nil {
		document.Set("memberId", string(*d.MemberID))
	}
	return document
}

func checkKeys(value any, expected []string) *ChecklistError {
	object, ok := value.(*Object)
	if !ok {
		return checklistStorage("Expected a checklist object.")
	}
	if object.Len() != len(expected) {
		return checklistStorage("Unexpected or missing checklist storage fields.")
	}
	for _, key := range expected {
		if !object.Has(key) {
			return checklistStorage("Unexpected or missing checklist storage fields.")
		}
	}
	return nil
}

func storedText(value any, key string) (string, *ChecklistError) {
	text, ok := Str(Path(value, key))
	if !ok {
		return "", checklistStorage("Invalid " + key + ".")
	}
	return text, nil
}

func storedID(value any, key string) (ChecklistID, *ChecklistError) {
	text, err := storedText(value, key)
	if err != nil {
		return "", err
	}
	id, perr := ParseChecklistID(text)
	if perr != nil {
		return "", checklistStorage(perr.Error())
	}
	if string(id) != text {
		return "", checklistStorage("Stored UUID is not canonical.")
	}
	return id, nil
}

func storedPositive(value any, key string) (uint64, *ChecklistError) {
	n, ok := U64(Path(value, key))
	if !ok || n == 0 {
		return 0, checklistStorage("Invalid " + key + ".")
	}
	return n, nil
}

func storedOptional(value any, key string) (*string, *ChecklistError) {
	if Path(value, key) == nil {
		return nil, nil
	}
	text, err := storedText(value, key)
	return &text, err
}

func storedStamp(value any, by, atMS string) (*ChecklistStamp, *ChecklistError) {
	byNull, atNull := Path(value, by) == nil, Path(value, atMS) == nil
	switch {
	case byNull && atNull:
		return nil, nil
	case !byNull && !atNull:
		id, err := storedID(value, by)
		if err != nil {
			return nil, err
		}
		at, ok := U64(Path(value, atMS))
		if !ok || at > maxSafeMS {
			return nil, checklistStorage("Invalid " + atMS + ".")
		}
		return &ChecklistStamp{id, at}, nil
	}
	return nil, checklistStorage(by + " and " + atMS + " are stored together.")
}

// decodeChecklist is model.rs Document::decode.
func decodeChecklist(value any) (*ChecklistDocument, *ChecklistError) {
	object, _ := value.(*Object)
	var member *ChecklistID
	expected := []string{"version", "roomId", "checklistId", "inventoryRevision", "items", "deleted"}
	if object != nil && object.Has("memberId") {
		id, err := storedID(value, "memberId")
		if err != nil {
			return nil, err
		}
		member = &id
		expected = append(expected, "memberId")
	}
	if err := checkKeys(value, expected); err != nil {
		return nil, err
	}
	version, ok := U64(Path(value, "version"))
	if !ok || version != 1 && version != checklistVersion {
		return nil, checklistStorage("Unsupported checklist storage version.")
	}
	room, err := storedID(value, "roomId")
	if err != nil {
		return nil, err
	}
	checklist, err := storedID(value, "checklistId")
	if err != nil {
		return nil, err
	}
	rawItems, ok := Arr(Path(value, "items"))
	if !ok {
		return nil, checklistStorage("Invalid items.")
	}
	document := &ChecklistDocument{RoomID: room, MemberID: member, ChecklistID: checklist}
	for _, raw := range rawItems {
		keys := []string{"id", "revision", "title", "body", "reference", "assignee", "completion", "archived"}
		if version == checklistVersion {
			keys = append(keys, "addedBy", "addedAtMs", "lastChangedBy", "lastChangedAtMs")
		}
		if err := checkKeys(raw, keys); err != nil {
			return nil, err
		}
		var item ChecklistItem
		if assignee := Path(raw, "assignee"); assignee != nil {
			if err := checkKeys(assignee, []string{"id", "label"}); err != nil {
				return nil, err
			}
			id, err := storedID(assignee, "id")
			if err != nil {
				return nil, err
			}
			label, err := storedText(assignee, "label")
			if err != nil {
				return nil, err
			}
			item.Assignee = &ChecklistAssignee{id, label}
		}
		if item.ID, err = storedID(raw, "id"); err != nil {
			return nil, err
		}
		if item.Revision, err = storedPositive(raw, "revision"); err != nil {
			return nil, err
		}
		if item.Content.Title, err = storedText(raw, "title"); err != nil {
			return nil, err
		}
		if item.Content.Body, err = storedOptional(raw, "body"); err != nil {
			return nil, err
		}
		if item.Content.Reference, err = storedOptional(raw, "reference"); err != nil {
			return nil, err
		}
		completion, err := storedText(raw, "completion")
		if err != nil {
			return nil, err
		}
		switch completion {
		case "open":
		case "complete":
			item.Complete = true
		default:
			return nil, checklistStorage("Invalid completion.")
		}
		archived, ok := Path(raw, "archived").(bool)
		if !ok {
			return nil, checklistStorage("Invalid archive flag.")
		}
		item.Archived = archived
		if item.Added, err = storedStamp(raw, "addedBy", "addedAtMs"); err != nil {
			return nil, err
		}
		if item.LastChanged, err = storedStamp(raw, "lastChangedBy", "lastChangedAtMs"); err != nil {
			return nil, err
		}
		document.Items = append(document.Items, item)
	}
	rawDeleted, ok := Arr(Path(value, "deleted"))
	if !ok {
		return nil, checklistStorage("Invalid deleted.")
	}
	for _, raw := range rawDeleted {
		if err := checkKeys(raw, []string{"roomId", "checklistId", "itemId", "deletionRevision"}); err != nil {
			return nil, err
		}
		tombRoom, err := storedID(raw, "roomId")
		if err != nil {
			return nil, err
		}
		tombList, err := storedID(raw, "checklistId")
		if err != nil {
			return nil, err
		}
		if tombRoom != room || tombList != checklist {
			return nil, checklistStorage("Tombstone identity differs from its document.")
		}
		itemID, err := storedID(raw, "itemId")
		if err != nil {
			return nil, err
		}
		revision, err := storedPositive(raw, "deletionRevision")
		if err != nil {
			return nil, err
		}
		document.Deleted = append(document.Deleted, ChecklistTombstone{itemID, revision})
	}
	if document.InventoryRevision, err = storedPositive(value, "inventoryRevision"); err != nil {
		return nil, err
	}
	if err := document.validate(); err != nil {
		return nil, err
	}
	return document, nil
}

func (d *ChecklistDocument) validate() *ChecklistError {
	if d.InventoryRevision == 0 || len(d.Items)+len(d.Deleted) > 100_000 {
		return checklistStorage("Invalid inventory revision or more than 100000 retained item identities.")
	}
	ids := map[ChecklistID]bool{}
	for _, item := range d.Items {
		if err := item.Content.validate(); err != nil {
			return checklistStorage(err.Error())
		}
		if item.Content.Body != nil && *item.Content.Body == "" {
			return checklistStorage("Stored empty body must be represented as absent.")
		}
		badLabel := item.Assignee != nil && (strings.TrimSpace(item.Assignee.Label) == "" || len(item.Assignee.Label) > 4096 || hasControl(item.Assignee.Label, ""))
		if item.Revision == 0 || ids[item.ID] || badLabel {
			return checklistStorage("Invalid item revision, duplicate UUID or assignee label.")
		}
		ids[item.ID] = true
	}
	for _, tombstone := range d.Deleted {
		if tombstone.DeletionRevision < 2 || ids[tombstone.ItemID] {
			return checklistStorage("Invalid tombstone revision or reused UUID.")
		}
		ids[tombstone.ItemID] = true
	}
	return nil
}
