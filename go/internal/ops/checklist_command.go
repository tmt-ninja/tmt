package ops

import (
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// `tmt ops checklist` (checklist_command.rs).

type checklistInvocation struct {
	roomID      *ChecklistID
	own         bool
	member      *string
	checklistID *ChecklistID
	action      string
	// operation: list, events, show, add, done or apply
	operation string
	filter    ChecklistFilter
	after     uint64
	limit     uint64
	item      itemRef
	content   ItemContent
	apply     ChecklistAction
}

type itemRef struct {
	exact  *ChecklistID
	prefix string
}

func parseItemRef(text string) (itemRef, *ChecklistError) {
	if len(text) == 36 {
		id, err := ParseChecklistID(text)
		return itemRef{exact: &id}, err
	}
	prefix := strings.ToLower(text)
	shaped := true
	for i := 0; i < len(prefix); i++ {
		c := prefix[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			shaped = shaped && c == '-'
		} else {
			shaped = shaped && (c >= '0' && c <= '9' || c >= 'a' && c <= 'f')
		}
	}
	if len(prefix) < 4 || len(prefix) > 36 || !shaped {
		return itemRef{}, checklistInvalid("That is not an item's code. Use the short code from tmt ops squad checklist ls, for example 3da1.")
	}
	return itemRef{prefix: prefix}, nil
}

func (r itemRef) resolve(service *ChecklistService) (ChecklistID, *ChecklistError) {
	if r.exact != nil {
		return *r.exact, nil
	}
	current, _, err := service.List(ChecklistFilter{IncludeArchived: true})
	if err != nil {
		return "", err
	}
	var matches []ChecklistItem
	for _, view := range current.Items {
		if strings.HasPrefix(string(view.Item.ID), r.prefix) {
			matches = append(matches, view.Item)
		}
	}
	switch len(matches) {
	case 0:
		return "", checklistErr(ChecklistNotFound, "No item in this list starts with \""+r.prefix+"\".")
	case 1:
		return matches[0].ID, nil
	}
	var named []string
	for _, item := range matches[:min(5, len(matches))] {
		title := item.Content.Title
		if utf8.RuneCountInString(title) > 40 {
			title = string([]rune(title)[:40])
		}
		named = append(named, string(item.ID)+" "+rustDebugString(title))
	}
	more := ""
	if len(matches) > 5 {
		more = "; and " + strconv.Itoa(len(matches)-5) + " more"
	}
	return "", checklistInvalid("\"" + r.prefix + "\" starts " + strconv.Itoa(len(matches)) + " items; give more characters. Candidates: " + strings.Join(named, "; ") + more + ".")
}

func checklistPositive(flags *Matches, name string) (uint64, *ChecklistError) {
	value, _ := flags.Value(name)
	if value == "" || strings.IndexFunc(value, func(c rune) bool { return c < '0' || c > '9' }) >= 0 {
		return 0, checklistInvalid("Revisions must be positive decimal integers.")
	}
	n, err := strconv.ParseUint(value, 10, 64)
	if err != nil || n == 0 {
		return 0, checklistInvalid("Revisions must be positive decimal integers within u64.")
	}
	return n, nil
}

func checklistCount(flags *Matches, name string, fallback, low, high uint64) (uint64, *ChecklistError) {
	value, ok := flags.Value(name)
	if !ok {
		return fallback, nil
	}
	digits := strings.IndexFunc(value, func(c rune) bool { return c < '0' || c > '9' }) < 0
	n, err := strconv.ParseUint(value, 10, 64)
	if !digits || err != nil || n < low || n > high {
		return 0, checklistInvalid("--" + name + " must be a decimal integer from " + strconv.FormatUint(low, 10) + " to " + strconv.FormatUint(high, 10) + ".")
	}
	return n, nil
}

func optionalChecklistID(flags *Matches, name string) (*ChecklistID, *ChecklistError) {
	value, ok := flags.Value(name)
	if !ok {
		return nil, nil
	}
	id, err := ParseChecklistID(value)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func requiredChecklistID(flags *Matches, name string) (ChecklistID, *ChecklistError) {
	value, _ := flags.Value(name)
	return ParseChecklistID(value)
}

func optionalValue(flags *Matches, name string) *string {
	if value, ok := flags.Value(name); ok {
		return &value
	}
	return nil
}

func editField(flags *Matches, name, clear string) **string {
	if flags.Flag(clear) {
		var none *string
		return &none
	}
	if value, ok := flags.Value(name); ok {
		v := &value
		return &v
	}
	return nil
}

func parseChecklist(sub *Matches) (*checklistInvocation, *ChecklistError) {
	flags := sub.Sub
	name := flags.Command.Spec.Name
	room, err := optionalChecklistID(flags, "room")
	if err != nil {
		return nil, err
	}
	member := optionalValue(flags, "member")
	title, _ := flags.Value("title")
	switch name {
	case "add":
		content, err := newItemContent(title, optionalValue(flags, "body"), optionalValue(flags, "reference"))
		if err != nil {
			return nil, err
		}
		return &checklistInvocation{roomID: room, own: true, action: "add", operation: "add", content: content}, nil
	case "done":
		value, _ := flags.Value("item")
		item, err := parseItemRef(value)
		if err != nil {
			return nil, err
		}
		return &checklistInvocation{roomID: room, own: true, action: "done", operation: "done", item: item}, nil
	case "ls":
		assignee, err := optionalChecklistID(flags, "assignee")
		if err != nil {
			return nil, err
		}
		completion, _ := flags.Value("completion")
		if completion != "" && completion != "open" {
			completion = "complete"
		}
		return &checklistInvocation{roomID: room, own: room == nil, member: member, action: "list", operation: "list",
			filter: ChecklistFilter{flags.Flag("include-archived"), completion, assignee}}, nil
	case "events":
		after, err := checklistCount(flags, "after", 0, 0, ^uint64(0))
		if err != nil {
			return nil, err
		}
		limit, err := checklistCount(flags, "limit", 100, 1, checklistMaxPage)
		if err != nil {
			return nil, err
		}
		return &checklistInvocation{roomID: room, member: member, action: "events", operation: "events", after: after, limit: limit}, nil
	}
	checklist, err := optionalChecklistID(flags, "checklist")
	if err != nil {
		return nil, err
	}
	invocation := &checklistInvocation{roomID: room, member: member, checklistID: checklist, action: name, operation: "apply"}
	if name == "show" {
		value, _ := flags.Value("item")
		item, err := parseItemRef(value)
		if err != nil {
			return nil, err
		}
		invocation.operation, invocation.item = "show", item
		return invocation, nil
	}
	action := &invocation.apply
	switch name {
	case "create":
		action.Kind = ActionCreate
		if action.ItemID, err = requiredChecklistID(flags, "item"); err != nil {
			return nil, err
		}
		if expect, _ := flags.Value("expect-inventory"); expect == "absent" {
			action.InventoryAbsent = true
		} else if action.InventoryRevision, err = checklistPositive(flags, "expect-inventory"); err != nil {
			return nil, err
		}
		if action.Content, err = newItemContent(title, optionalValue(flags, "body"), optionalValue(flags, "reference")); err != nil {
			return nil, err
		}
		if action.Assignee, err = optionalChecklistID(flags, "assignee"); err != nil {
			return nil, err
		}
	case "reorder":
		action.Kind = ActionReorder
		order, _ := flags.Value("order")
		value, derr := Decode([]byte(order))
		items, ok := value.([]any)
		if derr != nil || !ok {
			return nil, checklistInvalid("Order must be a JSON array of UUID strings.")
		}
		texts := make([]string, len(items))
		for i, item := range items {
			text, ok := item.(string)
			if !ok {
				return nil, checklistInvalid("Order must be a JSON array of UUID strings.")
			}
			texts[i] = text
		}
		if action.InventoryRevision, err = checklistPositive(flags, "expect-inventory"); err != nil {
			return nil, err
		}
		for _, text := range texts {
			id, err := ParseChecklistID(text)
			if err != nil {
				return nil, err
			}
			action.Order = append(action.Order, id)
		}
	default:
		action.Kind = ActionItem
		mutation := &action.Mutation
		switch name {
		case "edit":
			mutation.Kind = MutationEdit
			mutation.Edit = ChecklistEdit{optionalValue(flags, "title"), editField(flags, "body", "clear-body"), editField(flags, "reference", "clear-reference")}
		case "assign":
			mutation.Kind = MutationAssign
			if mutation.Assignee, err = requiredChecklistID(flags, "assignee"); err != nil {
				return nil, err
			}
		case "unassign":
			mutation.Kind = MutationUnassign
		case "complete":
			mutation.Kind = MutationComplete
		case "reopen":
			mutation.Kind = MutationReopen
		case "archive":
			mutation.Kind = MutationArchive
		case "restore":
			mutation.Kind = MutationRestore
		case "delete":
			mutation.Kind = MutationDelete
			if mutation.InventoryRevision, err = checklistPositive(flags, "expect-inventory"); err != nil {
				return nil, err
			}
			if mutation.Confirm.ItemID, err = requiredChecklistID(flags, "confirm-item"); err != nil {
				return nil, err
			}
			if mutation.Confirm.ItemRevision, err = checklistPositive(flags, "confirm-revision"); err != nil {
				return nil, err
			}
		}
		if action.ItemID, err = requiredChecklistID(flags, "item"); err != nil {
			return nil, err
		}
		if action.Revision, err = checklistPositive(flags, "expect-revision"); err != nil {
			return nil, err
		}
	}
	if err := action.validate(); err != nil {
		return nil, err
	}
	return invocation, nil
}

// ownChecklistTarget is the caller's room (given, or its one squad) and its UUID.
func ownChecklistTarget(core *Core, room *ChecklistID) (ChecklistID, ChecklistID, *ChecklistError) {
	caller, err := CallerIdentity(core)
	if err != nil {
		return "", "", checklistErr(ChecklistForbidden, err.Error())
	}
	if caller == nil {
		return "", "", checklistErr(ChecklistForbidden, "This shows an agent's own list, and this shell is not an agent's terminal. For another list add --room <id> (ids: tmt room ls).")
	}
	member, cerr := ParseChecklistID(caller.Me.ID)
	if cerr != nil {
		return "", "", cerr
	}
	if room != nil {
		return *room, member, nil
	}
	squads, err := ListSquads(core)
	if err != nil {
		return "", "", checklistErr(ChecklistRoomUnavailable, err.Error())
	}
	var rooms []Squad
	for _, squad := range squads {
		roster, _, err := squad.RosterSnapshot(core, false)
		if err != nil {
			return "", "", checklistErr(ChecklistRoomUnavailable, err.Error())
		}
		for _, listed := range roster {
			if listed.ID == caller.Me.ID {
				rooms = append(rooms, squad)
				break
			}
		}
	}
	switch len(rooms) {
	case 1:
		id, cerr := ParseChecklistID(rooms[0].RoomID)
		return id, member, cerr
	case 0:
		return "", "", checklistErr(ChecklistRoomUnavailable, caller.Me.Name+" is in no squad, so it has no list. Add it to a squad first: tmt ops squad add "+ShellWord(caller.Me.Name)+" --squad <name>")
	}
	var named []string
	for _, squad := range rooms {
		named = append(named, squad.Name+" "+squad.RoomID)
	}
	return "", "", checklistInvalid(caller.Me.Name + " is in several squads (" + strings.Join(named, ", ") + "). Say which one with --room <id>.")
}

func newV4() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&15 | 0x40
	b[8] = b[8]&63 | 0x80
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:], nil
}

// twice retries once after a revision conflict.
func twice(attempt func() (*Object, *ChecklistError)) (*Object, *ChecklistError) {
	result, err := attempt()
	if err != nil && err.Code == ChecklistConflict {
		return attempt()
	}
	return result, err
}

func checklistReference(current ChecklistCurrent, item ChecklistID) any {
	ids := make([]ChecklistID, len(current.Items))
	for i, view := range current.Items {
		ids[i] = view.Item.ID
	}
	for _, view := range current.Items {
		if view.Item.ID == item {
			return "#" + view.Item.Content.Title + " (" + item.ShortIn(ids) + ")"
		}
	}
	return nil
}

func ownApplied(action string, applied ChecklistApplied, item ChecklistID) *Object {
	result := Obj("action", action, "current", checklistCurrentDocument(applied.Current), "changed", applied.Changed,
		"itemId", string(item), "reference", checklistReference(applied.Current, item))
	if applied.ItemRevision != nil {
		result.Set("itemRevision", Num(*applied.ItemRevision))
	}
	return result
}

func runChecklist(core *Core, invocation *checklistInvocation) (*Object, *ChecklistError) {
	var room ChecklistID
	member := invocation.member
	if invocation.own {
		target, caller, err := ownChecklistTarget(core, invocation.roomID)
		if err != nil {
			return nil, err
		}
		room = target
		id := string(caller)
		member = &id
	} else {
		if invocation.roomID == nil {
			return nil, checklistInvalid("A room UUID is required.")
		}
		room = *invocation.roomID
	}
	reading := invocation.action == "list" || invocation.action == "show" || invocation.action == "events"
	build := func(member *ChecklistID) (*ChecklistService, *ChecklistError) {
		switch {
		case reading:
			service, err := ReadingChecklistService(core, room, member)
			if err == nil && service == nil {
				err = noChecklistPerson()
			}
			return service, err
		case member != nil:
			return ConversationChecklistService(core, room, *member)
		}
		return NewChecklistService(core, room)
	}
	var service *ChecklistService
	checklist := invocation.checklistID
	if member != nil {
		id, err := ResolveChecklistMember(core, *member)
		if err != nil {
			return nil, err
		}
		if service, err = build(&id); err != nil {
			return nil, err
		}
		derived := service.conversationChecklistID()
		if checklist != nil && derived != nil && *checklist != *derived {
			return nil, checklistInvalid("A conversation list has exactly one checklist UUID, derived from its room and member; omit --checklist.")
		}
		checklist = derived
	} else {
		var err *ChecklistError
		if service, err = build(nil); err != nil {
			return nil, err
		}
	}
	needList := func() (ChecklistID, *ChecklistError) {
		if checklist == nil {
			return "", checklistInvalid("A checklist UUID is required.")
		}
		return *checklist, nil
	}
	switch invocation.operation {
	case "list":
		current, total, err := service.List(invocation.filter)
		if err != nil {
			return nil, err
		}
		return Obj("action", invocation.action, "current", checklistCurrentDocument(current), "totalCount", Num(total), "matchedCount", Num(len(current.Items))), nil
	case "events":
		page, err := service.Events(invocation.after, invocation.limit)
		if err != nil {
			return nil, err
		}
		events := make([]any, len(page.Events))
		for i, e := range page.Events {
			events[i] = Obj("id", Num(e.ID), "roomId", e.RoomID, "memberId", optionalText(e.MemberID), "checklistId", e.ChecklistID,
				"itemId", optionalText(e.ItemID), "actorId", e.ActorID, "atMs", Num(e.AtMS), "action", e.Action, "revision", Num(e.Revision))
		}
		var gap any
		if page.Gap != "" {
			gap = page.Gap
		}
		return Obj("action", invocation.action, "roomId", string(service.store.roomID), "events", events,
			"nextCursor", Num(page.NextCursor), "more", page.More, "gap", gap), nil
	case "show":
		list, err := needList()
		if err != nil {
			return nil, err
		}
		item, err := invocation.item.resolve(service)
		if err != nil {
			return nil, err
		}
		current, err := service.Show(list, item)
		if err != nil {
			return nil, err
		}
		return Obj("action", invocation.action, "current", checklistCurrentDocument(current)), nil
	case "add":
		list, err := needList()
		if err != nil {
			return nil, err
		}
		text, gerr := newV4()
		if gerr != nil {
			return nil, checklistInvalid(rustIOError(gerr))
		}
		item, err := ParseChecklistID(text)
		if err != nil {
			return nil, err
		}
		return twice(func() (*Object, *ChecklistError) {
			current, _, err := service.List(ChecklistFilter{IncludeArchived: true})
			if err != nil {
				return nil, err
			}
			action := ChecklistAction{Kind: ActionCreate, ItemID: item, Content: invocation.content}
			if current.InventoryRevision != nil {
				action.InventoryRevision = *current.InventoryRevision
			} else {
				action.InventoryAbsent = true
			}
			applied, err := service.Apply(&ChecklistRequest{service.store.roomID, list, action})
			if err != nil {
				return nil, err
			}
			return ownApplied("add", applied, item), nil
		})
	case "done":
		list, err := needList()
		if err != nil {
			return nil, err
		}
		item, err := invocation.item.resolve(service)
		if err != nil {
			return nil, err
		}
		return twice(func() (*Object, *ChecklistError) {
			shown, err := service.Show(list, item)
			if err != nil {
				return nil, err
			}
			if len(shown.Items) == 0 {
				return nil, checklistErr(ChecklistNotFound, "The item was not found.")
			}
			action := ChecklistAction{Kind: ActionItem, ItemID: item, Revision: shown.Items[0].Item.Revision, Mutation: ChecklistMutation{Kind: MutationComplete}}
			applied, err := service.Apply(&ChecklistRequest{service.store.roomID, list, action})
			if err != nil {
				return nil, err
			}
			return ownApplied("done", applied, item), nil
		})
	}
	list, err := needList()
	if err != nil {
		return nil, err
	}
	applied, err := service.Apply(&ChecklistRequest{service.store.roomID, list, invocation.apply})
	if err != nil {
		return nil, err
	}
	result := Obj("action", invocation.action, "current", checklistCurrentDocument(applied.Current), "changed", applied.Changed)
	if applied.ItemID != nil {
		result.Set("itemId", string(*applied.ItemID))
	}
	if applied.ItemRevision != nil {
		result.Set("itemRevision", Num(*applied.ItemRevision))
	}
	return result, nil
}

func checklistOutcomeOf(result *Object, err *ChecklistError) Outcome {
	if err == nil {
		return done(result)
	}
	failure := Obj("code", string(err.Code), "message", err.Message)
	if err.Current != nil {
		failure.Set("current", checklistCurrentDocument(*err.Current))
	}
	return Outcome{Obj("error", failure), false}
}

func checklistCurrentDocument(view ChecklistCurrent) *Object {
	items := make([]any, len(view.Items))
	for i, v := range view.Items {
		item := v.Item
		var assignee any
		if item.Assignee != nil {
			assignee = Obj("id", string(item.Assignee.ID), "label", optionalText(v.AssigneeLabel), "available", v.AssigneeAvailable)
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
	var checklist, inventory, deletion any
	if view.ChecklistID != nil {
		checklist = string(*view.ChecklistID)
	}
	if view.InventoryRevision != nil {
		inventory = Num(*view.InventoryRevision)
	}
	if view.Deletion != nil {
		deletion = Obj("itemId", string(view.Deletion.ItemID), "deletionRevision", Num(view.Deletion.DeletionRevision))
	}
	document := Obj("room", Obj("id", string(view.Room.ID), "name", optionalText(view.Room.Name), "available", view.Room.Available, "manager", view.Room.Manager),
		"checklistId", checklist, "inventoryRevision", inventory, "items", items, "deletion", deletion)
	// Only a conversation list names its member.
	if view.Member != nil {
		document.Set("member", Obj("id", string(view.Member.ID), "name", optionalText(view.Member.Name), "retired", view.Member.Retired))
	}
	return document
}

func checklistDisplay(value any) string {
	if value == nil {
		return "absent"
	}
	if text, ok := value.(string); ok {
		return text
	}
	return Encode(value)
}

// checklistFailures is checklist_command.rs failure.
func checklistFailures(document any) [][2]string {
	failure := Path(document, "error")
	if failure == nil {
		return nil
	}
	what, _ := Str(Path(failure, "message"))
	if view := Path(failure, "current"); view != nil {
		what += " Room " + checklistDisplay(Path(view, "room", "id")) + "; checklist " + checklistDisplay(Path(view, "checklistId")) +
			"; inventory revision " + checklistDisplay(Path(view, "inventoryRevision")) + "."
		items, _ := Arr(Path(view, "items"))
		for _, item := range items {
			what += " Item " + checklistDisplay(Path(item, "id")) + " revision " + checklistDisplay(Path(item, "revision")) + "."
		}
		if deletion := Path(view, "deletion"); deletion != nil {
			what += " Deleted item " + checklistDisplay(Path(deletion, "itemId")) + " at revision " + checklistDisplay(Path(deletion, "deletionRevision")) + "."
		}
	}
	hint := ""
	switch code, _ := Str(Path(failure, "code")); code {
	case "CHECKLIST_OUTCOME_UNKNOWN":
		hint = "Observe current state; original operation outcome remains unknown. Do not blindly replay."
	case "CHECKLIST_CONFLICT":
		hint = "Review the admitted current revisions and submit a new explicit operation."
	case "CHECKLIST_STATE_INVALID":
		hint = "A manager must explicitly restore the archived item before this operation."
	}
	return [][2]string{{what, hint}}
}

func intPtr(n int) *int { return &n }

// checklistText is checklist_command.rs text_output.
func checklistText(document any, term clistyle.Terminal) string {
	object, _ := document.(*Object)
	if object == nil || object.Has("error") {
		return ""
	}
	var b strings.Builder
	action, _ := Str(object.Get("action"))
	if action == "events" {
		rows := clistyle.NewTable(clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnDetail, clistyle.ColumnFixed)
		events, _ := Arr(object.Get("events"))
		for _, event := range events {
			rows.AddRow(clistyle.Cell{Text: checklistDisplay(Path(event, "id"))}, clistyle.Cell{Text: checklistDisplay(Path(event, "action"))},
				clistyle.Cell{Text: "r" + checklistDisplay(Path(event, "revision"))}, clistyle.Cell{Text: checklistDisplay(Path(event, "itemId"))},
				clistyle.Cell{Text: checklistDisplay(Path(event, "actorId")) + " at " + checklistDisplay(Path(event, "atMs")), Token: clistyle.TokenDim})
		}
		note := ""
		switch gap, _ := Str(object.Get("gap")); {
		case gap == "legacy":
			note = "Changes made before the log existed are not listed."
		case gap == "pruned":
			note = "Retention removed events after this cursor."
		case object.Get("more") == true:
			note = "More events follow; ask again with --after " + checklistDisplay(object.Get("nextCursor")) + "."
		case len(events) == 0:
			note = "No events after this cursor."
		}
		clistyle.WriteList(&b, term, []clistyle.ListSection{{Title: "CHECKLIST EVENTS " + checklistDisplay(object.Get("roomId")), Count: intPtr(len(events)), Rows: rows, Note: note}})
		return b.String()
	}
	view := object.Get("current")
	if action == "add" || action == "done" {
		verb := map[string]string{"add": "Added", "done": "Done"}[action]
		named, ok := Str(object.Get("reference"))
		if !ok {
			named = checklistDisplay(object.Get("itemId"))
		}
		clistyle.WriteSuccess(&b, term, verb+" "+named)
		if object.Get("changed") == false {
			b.WriteString("Nothing changed; it was already so.\n")
		}
		return b.String()
	}
	if action != "list" && action != "show" {
		target := object.Get("itemId")
		if !object.Has("itemId") {
			target = Path(view, "checklistId")
		}
		revision := ""
		if object.Has("itemRevision") {
			revision = " revision " + checklistDisplay(object.Get("itemRevision"))
		}
		clistyle.WriteSuccess(&b, term, "Checklist "+action+": "+checklistDisplay(target)+revision+"; inventory revision "+checklistDisplay(Path(view, "inventoryRevision")))
		if object.Get("changed") == false {
			b.WriteString("Nothing changed; exact expectations and permission admitted.\n")
		}
	}
	title := "CHECKLIST " + checklistDisplay(Path(view, "room", "id"))
	if Path(view, "room", "available") == false {
		title += " (room unavailable; read-only)"
	}
	rows := clistyle.NewTable(clistyle.ColumnFixed, clistyle.ColumnDetail, clistyle.ColumnFixed, clistyle.ColumnDetail)
	items, _ := Arr(Path(view, "items"))
	for _, item := range items {
		state := checklistDisplay(Path(item, "completion"))
		if Path(item, "archived") == true {
			state += " archived"
		}
		assignee := "unassigned"
		if Path(item, "assignee") != nil {
			assignee = checklistDisplay(Path(item, "assignee", "label")) + " (" + checklistDisplay(Path(item, "assignee", "id")) + ")"
			if Path(item, "assignee", "available") == false {
				assignee += " unavailable"
			}
		}
		rows.AddRow(clistyle.Cell{Text: checklistDisplay(Path(item, "id")) + " r" + checklistDisplay(Path(item, "revision"))},
			clistyle.Cell{Text: checklistDisplay(Path(item, "title"))}, clistyle.Cell{Text: state}, clistyle.Cell{Text: assignee, Token: clistyle.TokenDim})
	}
	note := ""
	switch {
	case Path(view, "checklistId") == nil:
		note = "No checklist exists; this read created nothing."
	case Encode(object.Get("totalCount")) == "0":
		note = "The checklist is empty."
	case Encode(object.Get("matchedCount")) == "0":
		note = "No items match these filters; the checklist is not empty."
	}
	clistyle.WriteList(&b, term, []clistyle.ListSection{{Title: title, Count: intPtr(len(items)), Rows: rows, Note: note}})
	clistyle.WriteDetail(&b, term, "Identity and revisions", []clistyle.DetailField{
		{Label: "checklist", Value: checklistDisplay(Path(view, "checklistId"))},
		{Label: "inventory revision", Value: checklistDisplay(Path(view, "inventoryRevision"))}})
	if action == "show" {
		for _, item := range items {
			clistyle.WriteDetail(&b, term, checklistDisplay(Path(item, "id")), []clistyle.DetailField{
				{Label: "body", Value: checklistDisplay(Path(item, "body"))}, {Label: "reference", Value: checklistDisplay(Path(item, "reference"))}})
		}
	}
	return b.String()
}

// runChecklist parses before discovering Core: a refused parse is an outcome.
func (a *app) runChecklist(sub *Matches) int {
	outcome, err := func() (Outcome, *SquadError) {
		invocation, cerr := parseChecklist(sub)
		if cerr != nil {
			return checklistOutcomeOf(nil, cerr), nil
		}
		core, err := discoverCore()
		if err != nil {
			return Outcome{}, err
		}
		return checklistOutcomeOf(runChecklist(core, invocation)), nil
	}()
	return a.finishOutcome(outcome, err, func(term clistyle.Terminal) string {
		return checklistText(outcome.Document, term)
	}, checklistFailures(outcome.Document))
}
