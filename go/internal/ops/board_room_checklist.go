package ops

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The room Checklist modal (board/checklist.rs, checklist/controller.rs,
// checklist/forms.rs, checklist/load.rs): one squad room's list with
// details, filters, authored forms and reviewed, revision-guarded updates.
// The checklist service stays the one owner of the items.

type roomAssignment struct {
	kind   uint8 // 0 all, 1 unassigned, 2 member
	member ChecklistID
}

type roomScreenKind uint8

const (
	roomUnknown roomScreenKind = iota
	roomRooms
	roomList
	roomDetails
	roomActions
	roomFilters
	roomMembers
	roomForm
	roomConfirm
	roomReorder
	roomOrderActions
)

// roomScreen is a screen and the item it is about, if any. Members with an
// item assigns it; without one it filters.
type roomScreen struct {
	kind roomScreenKind
	item *ChecklistID
}

func (s roomScreen) equal(o roomScreen) bool {
	return s.kind == o.kind && (s.item == nil) == (o.item == nil) && (s.item == nil || *s.item == *o.item)
}

type roomRow struct {
	id, label       string
	disabled, muted bool
}

func roomChoice(id, label string) roomRow { return roomRow{id: id, label: label} }
func roomText(id, label string) roomRow   { return roomRow{id: id, label: label, disabled: true} }
func roomContext(id, label string) roomRow {
	return roomRow{id: id, label: label, disabled: true, muted: true}
}

// roomLoadKey names one controller's task; a stale answer is dropped.
type roomLoadKey struct {
	controller, serial uint64
	room               *ChecklistID
}

func (k roomLoadKey) equal(o roomLoadKey) bool {
	return k.controller == o.controller && k.serial == o.serial && (k.room == nil) == (o.room == nil) && (k.room == nil || *k.room == *o.room)
}

type roomJobKind uint8

const (
	roomJobRooms roomJobKind = iota
	roomJobRead
	roomJobIDs
	roomJobApply
)

type roomLoaded struct {
	key     roomLoadKey
	kind    roomJobKind
	rooms   []roomChoiceName
	preview *ChecklistPreview
	ids     [2]ChecklistID
	applied *ChecklistApplied
	err     *ChecklistError
}

type roomChoiceName struct {
	id   ChecklistID
	name string
}

// roomDraft is the retained authored fields and their exact expectations,
// separate from live reads.
type roomDraft struct {
	actor                  ChecklistID
	request                ChecklistRequest
	title, body, reference string
	fresh                  bool
}

type roomReturn struct {
	pane Pane
}

type roomChecklist struct {
	active        bool
	owner, serial uint64
	room          *ChecklistID
	rooms         []roomChoiceName
	screen        roomScreen
	preview       *ChecklistPreview
	assignment    roomAssignment
	focus         int
	pending       *roomLoadKey
	draft         *roomDraft
	// formReopened: the Form shows a kept draft again; Discard drops it.
	formReopened bool
	// confirmFrom is the screen that asked for the open confirm.
	confirmFrom *roomScreen
	submit      *ChecklistRequest
	reviewed    bool
	targetLabel *string
	unknown     []string
	notice      *string
	failure     *ChecklistError
	template    *notesTemplate
	controls    [2]tui.Rect
	list        *pickerState
	panel       *pickerState
	reading     *pickerState
	readable    bool
	returnTo    *roomReturn
}

// roomReopen: Room Checklist has no key of its own; it opens from Actions
// or the squad's checklist count.
const (
	roomReopen  = "Checklist in Actions reopens it or its result."
	roomRunning = "⠋ Updating the checklist. Checklist in Actions reopens it or its result."
)

func newRoomChecklist(owner uint64, room *ChecklistID) *roomChecklist {
	screen := roomScreen{kind: roomRooms}
	if room != nil {
		screen = roomScreen{kind: roomList}
	}
	return &roomChecklist{active: true, owner: owner, room: room, screen: screen, list: newPickerState(nil), panel: newPickerState(nil),
		reading: newPickerState(nil)}
}

func (c *roomChecklist) invalidate() {
	c.list.frame, c.panel.frame, c.reading.frame = nil, nil, nil
	c.readable = false
	c.controls = [2]tui.Rect{}
}

func (c *roomChecklist) current() *ChecklistCurrent {
	if c.preview == nil {
		return nil
	}
	return &c.preview.Current
}

func (c *roomChecklist) manager() bool {
	current := c.current()
	return current != nil && current.Room.Available && current.Room.Manager
}

func (c *roomChecklist) writable() bool {
	current := c.current()
	return current != nil && current.Room.Available && c.failure == nil && c.pending == nil
}

func (c *roomChecklist) item(id ChecklistID) *ChecklistItemView {
	if current := c.current(); current != nil {
		for i := range current.Items {
			if current.Items[i].Item.ID == id {
				return &current.Items[i]
			}
		}
	}
	return nil
}

func (c *roomChecklist) matches(view ChecklistItemView) bool {
	if !openItem(view.Item) {
		return false
	}
	switch c.assignment.kind {
	case 1:
		return view.Item.Assignee == nil
	case 2:
		return view.Item.Assignee != nil && view.Item.Assignee.ID == c.assignment.member
	}
	return true
}

// submitting: a submitted update whose result has not arrived.
func (c *roomChecklist) submitting() bool { return c.pending != nil && c.submit != nil }

func (c *roomChecklist) holdsIntent() bool {
	return c.draft != nil || c.submit != nil || len(c.unknown) > 0
}

func (c *roomChecklist) ownsTyping() bool {
	if !c.active || c.screen.kind != roomForm || c.pending != nil || c.draft == nil {
		return false
	}
	field, ok := c.panel.list.Selected()
	return ok && (field == "title" || field == "body" || field == "reference")
}

// task starts a job; its answer applies only while it is the pending one.
func (a *boardApp) roomTask(c *roomChecklist, kind roomJobKind) {
	c.serial++
	key := roomLoadKey{controller: c.owner, serial: c.serial, room: c.room}
	c.pending = &key
	c.invalidate()
	var actor ChecklistID
	var request ChecklistRequest
	if kind == roomJobApply {
		actor, request = c.preview.ActorID, cloneRequest(*c.submit)
	}
	a.submit("", func(core *Core) func(*boardApp) {
		loaded := completeRoomJob(core, key, kind, actor, request)
		return func(a *boardApp) { a.finishedRoomChecklist(loaded) }
	})
}

func cloneRequest(request ChecklistRequest) ChecklistRequest {
	request.Action.Order = slices.Clone(request.Action.Order)
	return request
}

func (a *boardApp) roomRead(c *roomChecklist) {
	if c.room != nil {
		a.roomTask(c, roomJobRead)
	} else {
		a.roomTask(c, roomJobRooms)
	}
}

// completeRoomJob runs a job on the action lane. Reads are admitted by the
// caller or Core's configured person, which creates nobody; a write builds
// the writing service.
func completeRoomJob(core *Core, key roomLoadKey, kind roomJobKind, actor ChecklistID, request ChecklistRequest) roomLoaded {
	loaded := roomLoaded{key: key, kind: kind}
	switch kind {
	case roomJobRooms:
		squads, err := ListSquads(core)
		if err != nil {
			loaded.err = checklistPort(ChecklistRoomUnavailable, err)
			return loaded
		}
		for _, squad := range squads {
			id, cerr := ParseChecklistID(squad.RoomID)
			if cerr != nil {
				loaded.err = cerr
				return loaded
			}
			loaded.rooms = append(loaded.rooms, roomChoiceName{id, squad.Name})
		}
	case roomJobIDs:
		for index := range loaded.ids {
			text, err := newV4()
			if err != nil {
				loaded.err = checklistStorage(err.Error())
				return loaded
			}
			if loaded.ids[index], loaded.err = ParseChecklistID(text); loaded.err != nil {
				return loaded
			}
		}
	case roomJobRead, roomJobApply:
		if key.room == nil {
			loaded.err = checklistInvalid("No exact room selected.")
			return loaded
		}
		var service *ChecklistService
		var err *ChecklistError
		if kind == roomJobRead {
			service, err = ReadingChecklistService(core, *key.room, nil)
			if err == nil && service == nil {
				err = noChecklistPerson()
			}
		} else {
			service, err = NewChecklistService(core, *key.room)
		}
		if err != nil {
			loaded.err = err
			return loaded
		}
		preview, err := service.Preview()
		if err != nil {
			loaded.err = err
			return loaded
		}
		if kind == roomJobRead {
			loaded.preview = &preview
			return loaded
		}
		// Revalidate admitted identity and authority, but never recapture a
		// different caller.
		if preview.ActorID != actor {
			loaded.err = checklistErr(ChecklistForbidden, "The preview actor changed.")
			return loaded
		}
		applied, err := service.Apply(&request)
		if err != nil {
			loaded.err = err
			return loaded
		}
		loaded.applied = &applied
	}
	return loaded
}

func roomActionName(request ChecklistRequest) string {
	switch request.Action.Kind {
	case ActionCreate:
		return "create"
	case ActionReorder:
		return "reorder"
	}
	return [...]string{"edit", "assign", "unassign", "complete", "reopen", "archive", "restore", "delete"}[request.Action.Mutation.Kind]
}

// loaded takes a job's answer; true when it observed admitted room state.
func (c *roomChecklist) loaded(done roomLoaded) bool {
	if c.pending == nil || !c.pending.equal(done.key) {
		return false
	}
	observed := done.kind == roomJobRead && done.err == nil || done.kind == roomJobApply && (done.err == nil || done.err.Current != nil)
	c.pending = nil
	switch done.kind {
	case roomJobRooms:
		if done.err == nil {
			c.rooms, c.failure = done.rooms, nil
		} else {
			c.failure = done.err
		}
	case roomJobRead:
		if done.err == nil {
			c.preview, c.failure = done.preview, nil
			if len(c.unknown) > 0 {
				notice := "Current state refreshed; original update outcome remains unknown."
				c.notice = &notice
			}
		} else {
			c.failure = done.err
		}
	case roomJobIDs:
		if done.err != nil {
			c.failure = done.err
		} else if c.preview != nil {
			c.draft = createRoomDraft(c.preview, done.ids)
			c.screen = roomScreen{kind: roomForm}
			c.resetPanel("title")
		}
	case roomJobApply:
		if done.err == nil {
			applied := done.applied
			action := "update"
			if c.submit != nil {
				action = roomActionName(*c.submit)
			}
			hidden := false
			if applied.ItemID != nil {
				for _, view := range applied.Current.Items {
					if view.Item.ID == *applied.ItemID {
						hidden = !c.matches(view)
					}
				}
			}
			var notice string
			if c.submit != nil && c.submit.Action.Kind == ActionItem && c.submit.Action.Mutation.Kind == MutationComplete {
				label := "item"
				if c.targetLabel != nil {
					label = *c.targetLabel
				}
				notice = "✓ Completed " + label
				if len(c.unknown) > 0 {
					notice += ". Original update outcome remains unknown."
				}
			} else {
				notice = "✓ Checklist " + action + " acknowledged"
				if !applied.Changed {
					notice += "; nothing changed"
				}
				if hidden {
					notice += "; item now hidden by filters"
				}
				notice += "."
				if len(c.unknown) > 0 {
					notice += " Original update outcome remains unknown."
				}
			}
			c.notice = &notice
			if c.preview != nil {
				c.preview.Current = applied.Current
			}
			c.draft, c.submit, c.screen, c.focus, c.failure = nil, nil, roomScreen{kind: roomList}, 0, nil
		} else {
			c.reviewed = false
			if c.draft != nil {
				c.draft.fresh = false
			}
			if done.err.Code == ChecklistOutcomeUnknown {
				c.unknown = append(c.unknown, c.targetText())
			}
			// Authorized conflict current is separate from the retained intent.
			if done.err.Current != nil && c.preview != nil {
				c.preview.Current = *done.err.Current
			}
			c.failure = done.err
			c.resetPanel("cancel")
		}
	}
	c.reconcile()
	c.invalidate()
	return observed
}

func (c *roomChecklist) resetPanel(selected string) {
	c.panel, c.reading = newPickerState(nil), newPickerState(nil)
	c.readable = false
	if selected != "" {
		c.panel.reconcile(roomListRows(c.choiceRows()))
		c.panel.list.Select(selected)
	}
}

func roomListRows(rows []roomRow) []tui.ListRow {
	list := make([]tui.ListRow, 0, len(rows))
	for _, row := range rows {
		list = append(list, tui.ListRow{ID: row.id, Disabled: row.disabled})
	}
	return list
}

func (c *roomChecklist) reconcile() {
	state := c.panel
	if c.screen.kind == roomList {
		state = c.list
	}
	state.reconcile(roomListRows(c.choiceRows()))
}

func (c *roomChecklist) show(screen roomScreen, selected string) {
	c.screen, c.focus = screen, 0
	c.resetPanel(selected)
	c.reconcile()
}

func (c *roomChecklist) problem(message string) { c.notice = &message }

func (c *roomChecklist) readingScreen() bool {
	return c.screen.kind == roomUnknown || c.screen.kind == roomDetails && c.focus == 0
}

func (c *roomChecklist) modalOuter() *tui.Rect {
	switch {
	case c.readingScreen():
		return c.reading.outer()
	case c.screen.kind == roomList:
		return c.list.outer()
	}
	return c.panel.outer()
}

// roomFieldLimit is a form field's byte bound.
func roomFieldLimit(field string) int {
	switch field {
	case "body":
		return 65536
	case "title":
		return 1024
	}
	return 4096
}

func (d *roomDraft) text(field string) *string {
	switch field {
	case "title":
		return &d.title
	case "body":
		return &d.body
	case "reference":
		return &d.reference
	}
	return nil
}

func (a *boardApp) roomInput(c *roomChecklist, event tui.Event) {
	if event.Kind == tui.EventResize {
		c.invalidate()
		return
	}
	if event.Kind == tui.EventKey {
		key := event.Key
		if key.Kind == tui.KeyRelease {
			return
		}
		quit := key.Code.Kind == tui.KeyEsc || key.Code == tui.CharKey('q')
		if quit && !(c.screen.kind == roomForm && key.Code == tui.CharKey('q')) {
			if c.submitting() {
				c.active = false
				return
			}
			// A confirm or a menu is its own layer and closes first, back to
			// its parent; any other screen hides the dialog where it is.
			switch c.screen.kind {
			case roomConfirm:
				a.roomChoose(c, "cancel", nil)
			case roomActions, roomFilters:
				c.show(roomScreen{kind: roomList}, "")
			case roomMembers:
				if c.screen.item != nil {
					c.show(roomScreen{kind: roomDetails, item: c.screen.item}, "")
				} else {
					c.show(roomScreen{kind: roomList}, "")
				}
			case roomOrderActions:
				c.show(roomScreen{kind: roomReorder}, string(*c.screen.item))
			default:
				c.active = false
				c.invalidate()
			}
			return
		}
		if c.pending != nil {
			return
		}
		plain := key.Modifiers == 0
		if c.screen.kind == roomList && plain {
			// ↓ past the last row reaches the Filter and Actions chips below
			// the list; ←→ move between them and ↑ returns.
			var chips []int
			for index, rect := range c.controls {
				if rect.Width > 0 {
					chips = append(chips, index+1)
				}
			}
			last := ""
			rows := c.rows()
			for i := len(rows) - 1; i >= 0; i-- {
				if !rows[i].disabled {
					last = rows[i].id
					break
				}
			}
			selected, _ := c.list.list.Selected()
			if c.focus == 0 && key.Code.Kind == tui.KeyDown && len(chips) > 0 && (last == "" || selected == last) {
				c.focus = chips[0]
				return
			}
			if c.focus > 0 {
				switch {
				case key.Code.Kind == tui.KeyUp:
					c.focus = 0
				case (key.Code.Kind == tui.KeyLeft || key.Code.Kind == tui.KeyRight) && len(chips) > 0:
					at := max(slices.Index(chips, c.focus), 0)
					step := 1
					if key.Code.Kind == tui.KeyLeft {
						step = len(chips) - 1
					}
					c.focus = chips[(at+step)%len(chips)]
				}
				if key.Code.Kind != tui.KeyEnter {
					return
				}
			}
		}
		if c.screen.kind == roomDetails && plain {
			// ↓ past the end of the reading reaches the actions; ↑ on the
			// first one reads.
			first := ""
			for _, row := range c.rows() {
				if !row.disabled {
					first = row.id
					break
				}
			}
			scroll := &c.reading.list.Scroll
			toActions := c.focus == 0 && key.Code.Kind == tui.KeyDown && scroll.Offset() >= scroll.Limit()
			selected, _ := c.panel.list.Selected()
			toReading := c.focus == 1 && key.Code.Kind == tui.KeyUp && first != "" && selected == first
			if toActions || toReading {
				c.focus = 0
				if toActions {
					c.focus = 1
				}
				c.invalidate()
				return
			}
		}
		if c.screen.kind == roomList && c.focus > 0 {
			if key.Code.Kind == tui.KeyEnter && c.controls[c.focus-1].Width > 0 {
				if c.focus == 1 {
					c.show(roomScreen{kind: roomFilters}, "")
				} else {
					c.show(roomScreen{kind: roomActions}, "")
				}
			}
			return
		}
		if c.screen.kind == roomForm && c.draft != nil {
			if field, ok := c.panel.list.Selected(); ok {
				if text := c.draft.text(field); text != nil {
					limit := roomFieldLimit(field)
					switch {
					case key.Code == tui.CharKey('u') && key.Modifiers.Contains(tui.KeyModControl):
						*text = ""
					case key.Code.Kind == tui.KeyChar && !key.Modifiers.Intersects(tui.KeyModControl|tui.KeyModAlt) && !isControl(key.Code.Char):
						if len(*text)+utf8.RuneLen(key.Code.Char) <= limit {
							*text += string(key.Code.Char)
						}
					case key.Code.Kind == tui.KeyBackspace:
						if _, size := utf8.DecodeLastRuneInString(*text); size > 0 {
							*text = (*text)[:len(*text)-size]
						}
					case key.Code.Kind == tui.KeyEnter && field == "body" && len(*text) < limit:
						*text += "\n"
					}
					if key.Code.Kind == tui.KeyChar || key.Code.Kind == tui.KeyBackspace || key.Code.Kind == tui.KeyEnter && field == "body" {
						c.invalidate()
						return
					}
				}
			}
		}
	}
	if event.Kind == tui.EventPaste && c.screen.kind == roomForm {
		if field, ok := c.panel.list.Selected(); ok && c.draft != nil {
			if text := c.draft.text(field); text != nil {
				pasted := event.Paste
				if field != "body" {
					pasted = pastedLine(pasted)
				}
				clean := strings.IndexFunc(pasted, func(ch rune) bool {
					return isControl(ch) && ch != '\n' && ch != '\r' && ch != '\t'
				}) < 0
				if len(*text)+len(pasted) > roomFieldLimit(field) || !clean {
					c.problem("Pasted text exceeds the field limit or contains unsupported controls.")
					return
				}
				*text += pasted
				c.invalidate()
			}
		}
		return
	}
	if c.readingScreen() {
		if event.Kind == tui.EventKey && event.Key.Code.Kind == tui.KeyEnter && c.screen.kind != roomUnknown {
			c.focus = 1
			return
		}
		c.reading.list.Scroll.Input(event)
		return
	}
	if event.Kind == tui.EventMouse && c.screen.kind == roomList && event.Mouse.Kind == tui.MouseDown && event.Mouse.Button == tui.MouseLeft {
		for index, rect := range c.controls {
			if rect.Contains(tui.Position{X: event.Mouse.Column, Y: event.Mouse.Row}) {
				if index == 0 {
					c.show(roomScreen{kind: roomFilters}, "")
				} else {
					c.show(roomScreen{kind: roomActions}, "")
				}
				return
			}
		}
	}
	c.reconcile()
	state := c.panel
	if c.screen.kind == roomList {
		state = c.list
	}
	// input consumes the frame. Confirm must check visibility against the
	// same paint that routed this event, never a reconstructed list.
	painted := state.frame
	if input := state.input(event); input != nil && input.Kind == tui.PickerInputEvent && input.Event.Kind == tui.PickerConfirm {
		a.roomChoose(c, input.Event.Value, painted)
	}
}

func (a *boardApp) roomChoose(c *roomChecklist, id string, painted *tui.FrameMap) {
	switch c.screen.kind {
	case roomRooms:
		if id == "refresh" {
			a.roomRead(c)
		} else if room, err := ParseChecklistID(id); err == nil {
			c.room, c.screen = &room, roomScreen{kind: roomList}
			a.roomRead(c)
		}
	case roomList:
		if item, err := ParseChecklistID(id); err == nil {
			c.show(roomScreen{kind: roomDetails, item: &item}, "")
		}
	case roomActions:
		switch {
		case id == "refresh":
			a.roomRead(c)
		case id == "create" && c.writable():
			a.roomTask(c, roomJobIDs)
		case id == "unknown":
			c.show(roomScreen{kind: roomUnknown}, "")
		case id == "resume":
			c.formReopened = true
			c.show(roomScreen{kind: roomForm}, "")
		case id == "resume-operation":
			c.confirm()
		case id == "reorder" && c.manager() && c.writable():
			c.targetLabel = nil
			current := c.current()
			order := make([]ChecklistID, 0, len(current.Items))
			for _, view := range current.Items {
				order = append(order, view.Item.ID)
			}
			c.submit = &ChecklistRequest{RoomID: current.Room.ID, ChecklistID: *current.ChecklistID,
				Action: ChecklistAction{Kind: ActionReorder, InventoryRevision: *current.InventoryRevision, Order: order}}
			c.reviewed = true
			c.show(roomScreen{kind: roomReorder}, "")
		}
	case roomFilters:
		switch id {
		case "squad":
			c.assignment = roomAssignment{}
		case "unassigned":
			c.assignment = roomAssignment{kind: 1}
		case "member":
			c.show(roomScreen{kind: roomMembers}, "")
			return
		}
		c.show(roomScreen{kind: roomList}, "")
	case roomMembers:
		if member, err := ParseChecklistID(id); err == nil {
			if c.screen.item != nil {
				c.mutation(a, ChecklistMutation{Kind: MutationAssign, Assignee: member})
				return
			}
			c.assignment = roomAssignment{kind: 2, member: member}
		}
		c.show(roomScreen{kind: roomList}, "")
	case roomDetails:
		item := *c.screen.item
		switch {
		case id == "back":
			c.show(roomScreen{kind: roomList}, "")
		case id == "refresh":
			a.roomRead(c)
		case id == "edit" && c.writable():
			if c.preview != nil {
				c.draft = editRoomDraft(c.preview, item)
			}
			c.show(roomScreen{kind: roomForm}, "title")
		case id == "assign":
			c.show(roomScreen{kind: roomMembers, item: &item}, "")
		case id == "reference":
			if view := c.item(item); view != nil && view.Item.Content.Reference != nil {
				a.openWebLink(*view.Item.Content.Reference)
			}
		case id == "complete":
			c.mutation(a, ChecklistMutation{Kind: MutationComplete})
		case id == "unassign":
			c.mutation(a, ChecklistMutation{Kind: MutationUnassign})
		case id == "archive":
			c.mutation(a, ChecklistMutation{Kind: MutationArchive})
		case id == "delete":
			mutation := ChecklistMutation{Kind: MutationDelete, InventoryRevision: *c.current().InventoryRevision}
			mutation.Confirm.ItemID, mutation.Confirm.ItemRevision = item, c.item(item).Item.Revision
			c.mutation(a, mutation)
		}
	case roomForm:
		switch id {
		// Back keeps the draft for Actions → Resume; only Discard drops it.
		case "back":
			c.formReopened = false
			c.show(roomScreen{kind: roomList}, "")
		case "discard":
			c.draft, c.submit, c.formReopened = nil, nil, false
			c.show(roomScreen{kind: roomList}, "")
		case "review":
			c.review()
		case "refresh":
			a.roomRead(c)
		case "apply":
			request, err := c.draft.submitRequest()
			if err != nil {
				c.problem(err.Message)
				return
			}
			title := c.draft.title
			c.targetLabel, c.submit, c.reviewed = &title, &request, true
			c.confirm()
		}
	case roomConfirm:
		switch id {
		// Cancel returns to the screen that asked for the confirm. Reorder
		// keeps its moved order; any other source drops the request.
		case "cancel":
			from := c.confirmFrom
			c.confirmFrom = nil
			switch {
			case from != nil && from.kind == roomReorder:
				c.show(roomScreen{kind: roomReorder}, "")
			case from != nil && (from.kind == roomDetails || from.kind == roomMembers && from.item != nil) && c.item(*from.item) != nil:
				c.submit = nil
				c.show(roomScreen{kind: roomDetails, item: from.item}, "")
			case from != nil && (from.kind == roomForm || from.kind == roomActions):
				c.submit = nil
				c.show(*from, "")
			default:
				c.submit = nil
				if c.draft != nil {
					c.show(roomScreen{kind: roomForm}, "")
				} else {
					c.show(roomScreen{kind: roomList}, "")
				}
			}
		case "refresh":
			a.roomRead(c)
		case "review":
			c.review()
		case "confirm":
			c.apply(a, painted)
		}
	case roomReorder:
		switch id {
		case "cancel":
			c.submit = nil
			c.show(roomScreen{kind: roomList}, "")
		case "apply":
			c.confirm()
		default:
			if item, err := ParseChecklistID(id); err == nil {
				c.show(roomScreen{kind: roomOrderActions, item: &item}, "")
			}
		}
	case roomOrderActions:
		item := *c.screen.item
		visible := map[ChecklistID]bool{}
		if current := c.current(); current != nil {
			for _, view := range current.Items {
				if openItem(view.Item) {
					visible[view.Item.ID] = true
				}
			}
		}
		if c.submit != nil && c.submit.Action.Kind == ActionReorder {
			order := c.submit.Action.Order
			var positions []int
			for index, id := range order {
				if visible[id] {
					positions = append(positions, index)
				}
			}
			if at := slices.IndexFunc(positions, func(index int) bool { return order[index] == item }); at >= 0 {
				next := at + 1
				if id == "up" {
					next = at - 1
				}
				if next >= 0 && next < len(positions) {
					order[positions[at]], order[positions[next]] = order[positions[next]], order[positions[at]]
				}
			}
		}
		c.show(roomScreen{kind: roomReorder}, string(item))
	}
}

func (c *roomChecklist) mutation(a *boardApp, mutation ChecklistMutation) {
	if !c.writable() {
		c.problem("Read current admitted state before submitting.")
		return
	}
	if c.screen.item == nil || c.screen.kind != roomDetails && c.screen.kind != roomMembers {
		return
	}
	itemID := *c.screen.item
	current := c.current()
	view := c.item(itemID)
	if view == nil {
		c.problem("The exact item is no longer available.")
		return
	}
	title := view.Item.Content.Title
	c.targetLabel = &title
	c.submit = &ChecklistRequest{RoomID: current.Room.ID, ChecklistID: *current.ChecklistID,
		Action: ChecklistAction{Kind: ActionItem, ItemID: itemID, Revision: view.Item.Revision, Mutation: mutation}}
	c.reviewed = true
	c.confirm()
}

// confirm opens the confirm over the current screen, which Cancel returns
// to.
func (c *roomChecklist) confirm() {
	from := c.screen
	c.confirmFrom = &from
	c.show(roomScreen{kind: roomConfirm}, "cancel")
}

func (c *roomChecklist) review() {
	if c.failure != nil {
		c.problem("Refresh admitted current state first; draft remains retained.")
		return
	}
	if c.preview == nil {
		return
	}
	var err *ChecklistError
	switch {
	case c.draft != nil:
		err = c.draft.review(c.preview)
	case c.submit != nil:
		err = reviewRoomRequest(c.submit, c.preview)
	default:
		return
	}
	if err != nil {
		c.problem(err.Message)
		return
	}
	if c.draft != nil && c.submit != nil {
		request, err := c.draft.submitRequest()
		if err != nil {
			c.problem(err.Message)
			return
		}
		c.submit = &request
	}
	c.reviewed = true
	c.problem("Current expectations reviewed; submit explicitly. Original Unknown stays unknown.")
	c.resetPanel("cancel")
}

func (c *roomChecklist) deleting() bool {
	return c.submit != nil && c.submit.Action.Kind == ActionItem && c.submit.Action.Mutation.Kind == MutationDelete
}

func (c *roomChecklist) apply(a *boardApp, frame *tui.FrameMap) {
	visible := false
	if frame != nil && frame.List != nil {
		for _, row := range frame.List.Geometry {
			visible = visible || row.ID == "confirm" && row.Visible.Height > 0 && row.Visible.Width >= 14
		}
	}
	switch {
	case !visible:
		c.problem("Confirm is not visible in the current frame; enlarge or scroll before submitting.")
	case c.deleting() && !c.readable:
		c.problem("Exact target and Cancel/Confirm do not fit readably; enlarge the terminal.")
	case !c.writable():
		c.problem("Refresh and review admitted current state before submitting.")
	case !c.reviewed || c.draft != nil && !c.draft.fresh:
		c.problem("Review the retained draft against current state first.")
	default:
		a.roomTask(c, roomJobApply)
	}
}

func createRoomDraft(preview *ChecklistPreview, ids [2]ChecklistID) *roomDraft {
	current := preview.Current
	checklist := ids[0]
	if current.ChecklistID != nil {
		checklist = *current.ChecklistID
	}
	action := ChecklistAction{Kind: ActionCreate, ItemID: ids[1], InventoryAbsent: current.InventoryRevision == nil}
	if current.InventoryRevision != nil {
		action.InventoryRevision = *current.InventoryRevision
	}
	return &roomDraft{actor: preview.ActorID, request: ChecklistRequest{RoomID: current.Room.ID, ChecklistID: checklist, Action: action}, fresh: true}
}

func editRoomDraft(preview *ChecklistPreview, id ChecklistID) *roomDraft {
	current := preview.Current
	if current.ChecklistID == nil {
		return nil
	}
	for _, view := range current.Items {
		if view.Item.ID != id {
			continue
		}
		item := view.Item
		draft := &roomDraft{actor: preview.ActorID, title: item.Content.Title, fresh: true,
			request: ChecklistRequest{RoomID: current.Room.ID, ChecklistID: *current.ChecklistID,
				Action: ChecklistAction{Kind: ActionItem, ItemID: id, Revision: item.Revision, Mutation: ChecklistMutation{Kind: MutationEdit}}}}
		if item.Content.Body != nil {
			draft.body = *item.Content.Body
		}
		if item.Content.Reference != nil {
			draft.reference = *item.Content.Reference
		}
		return draft
	}
	return nil
}

func (d *roomDraft) submitRequest() (ChecklistRequest, *ChecklistError) {
	if !d.fresh {
		return ChecklistRequest{}, checklistInvalid("Review current state before making a fresh preview.")
	}
	body := d.body
	var reference *string
	if d.reference != "" {
		value := d.reference
		reference = &value
	}
	content, err := newItemContent(d.title, &body, reference)
	if err != nil {
		return ChecklistRequest{}, err
	}
	request := cloneRequest(d.request)
	switch {
	case request.Action.Kind == ActionCreate:
		request.Action.Content = content
	case request.Action.Kind == ActionItem && request.Action.Mutation.Kind == MutationEdit:
		title := content.Title
		request.Action.Mutation.Edit = ChecklistEdit{Title: &title, Body: &content.Body, Reference: &content.Reference}
	default:
		return ChecklistRequest{}, checklistInvalid("This draft is not an authored content operation.")
	}
	if err := request.Action.validate(); err != nil {
		return ChecklistRequest{}, err
	}
	return request, nil
}

// review adopts fresh expectations without overwriting authored fields.
func (d *roomDraft) review(preview *ChecklistPreview) *ChecklistError {
	if d.actor != preview.ActorID || d.request.RoomID != preview.Current.Room.ID {
		return checklistInvalid("Current actor or exact room differs from the retained draft.")
	}
	if err := reviewRoomRequest(&d.request, preview); err != nil {
		return err
	}
	d.fresh = true
	return nil
}

func reviewRoomRequest(request *ChecklistRequest, preview *ChecklistPreview) *ChecklistError {
	current := preview.Current
	if request.RoomID != current.Room.ID {
		return checklistInvalid("The exact room changed.")
	}
	action := &request.Action
	switch action.Kind {
	case ActionCreate:
		if current.ChecklistID != nil {
			request.ChecklistID = *current.ChecklistID
		}
		action.InventoryAbsent = current.InventoryRevision == nil
		if current.InventoryRevision != nil {
			action.InventoryRevision = *current.InventoryRevision
		}
	case ActionItem:
		if current.ChecklistID == nil || *current.ChecklistID != request.ChecklistID {
			return checklistInvalid("The exact checklist is no longer available.")
		}
		found := false
		for _, view := range current.Items {
			if view.Item.ID == action.ItemID {
				action.Revision, found = view.Item.Revision, true
			}
		}
		if !found {
			return checklistInvalid("The exact item is no longer available.")
		}
		if action.Mutation.Kind == MutationDelete {
			if current.InventoryRevision == nil {
				return checklistInvalid("No current inventory revision.")
			}
			action.Mutation.InventoryRevision = *current.InventoryRevision
			action.Mutation.Confirm.ItemRevision = action.Revision
		}
	case ActionReorder:
		if len(current.Items) != len(action.Order) {
			return checklistInvalid("The full inventory changed. Cancel and start a new reorder.")
		}
		for _, view := range current.Items {
			if !slices.Contains(action.Order, view.Item.ID) {
				return checklistInvalid("The full inventory changed. Cancel and start a new reorder.")
			}
		}
		if current.InventoryRevision == nil {
			return checklistInvalid("No current inventory revision.")
		}
		action.InventoryRevision = *current.InventoryRevision
	}
	return nil
}

// targetText is the exact target a confirm names.
func (c *roomChecklist) targetText() string {
	if c.submit == nil {
		return "No submitted update"
	}
	request := *c.submit
	actor := "unavailable"
	if c.draft != nil {
		actor = string(c.draft.actor)
	} else if c.preview != nil {
		actor = string(c.preview.ActorID)
	}
	var target string
	switch action := request.Action; action.Kind {
	case ActionCreate:
		inventory := "Absent"
		if !action.InventoryAbsent {
			inventory = "Revision(" + strconv.FormatUint(action.InventoryRevision, 10) + ")"
		}
		target = "item " + string(action.ItemID) + "\ninventory " + inventory
	case ActionItem:
		target = "item " + string(action.ItemID) + "\nitem revision " + strconv.FormatUint(action.Revision, 10)
		if action.Mutation.Kind == MutationDelete {
			target += "\ninventory revision " + strconv.FormatUint(action.Mutation.InventoryRevision, 10)
		}
	case ActionReorder:
		ids := make([]string, 0, len(action.Order))
		for _, id := range action.Order {
			ids = append(ids, string(id))
		}
		target = "inventory revision " + strconv.FormatUint(action.InventoryRevision, 10) + "\nfull order: " + strings.Join(ids, ", ")
	}
	text := fmt.Sprintf("%s\nactor %s\nroom %s\nchecklist %s\n%s", roomActionName(request), actor, request.RoomID, request.ChecklistID, target)
	if c.targetLabel != nil {
		text += "\nTitle: " + *c.targetLabel
	}
	return text
}

func roomAssignee(view ChecklistItemView) string {
	if view.Item.Assignee == nil {
		return "Unassigned"
	}
	label := string(view.Item.Assignee.ID)
	if view.AssigneeLabel != nil {
		label = *view.AssigneeLabel
	}
	if !view.AssigneeAvailable {
		label += " (unavailable)"
	}
	return label
}

func roomBodyPreview(body string) string {
	first, _, more := strings.Cut(body, "\n")
	first = strings.TrimRight(first, "\r")
	if more {
		return first + "…"
	}
	return first
}

func (c *roomChecklist) choiceRows() []roomRow {
	var rows []roomRow
	for _, row := range c.rows() {
		if c.screen.kind != roomConfirm || !row.disabled {
			rows = append(rows, row)
		}
	}
	return rows
}

func (c *roomChecklist) rows() []roomRow {
	var rows []roomRow
	if len(c.unknown) > 0 && c.screen.kind != roomUnknown {
		rows = append(rows, roomText("unknown-status", fmt.Sprintf("%d original outcome(s) unknown · Actions → Original unknown outcomes", len(c.unknown))))
	}
	current := c.current()
	switch c.screen.kind {
	case roomUnknown:
		for index, target := range c.unknown {
			rows = append(rows, roomText(fmt.Sprintf("unknown-%d", index), "Original outcome unknown: "+target))
		}
	case roomRooms:
		for _, room := range c.rooms {
			rows = append(rows, roomChoice(string(room.id), room.name+" · "+string(room.id)))
		}
		rows = append(rows, roomChoice("refresh", "Refresh room choices"))
	case roomList:
		if current == nil {
			break
		}
		anyOpen := slices.ContainsFunc(current.Items, func(view ChecklistItemView) bool { return openItem(view.Item) })
		switch {
		case current.ChecklistID == nil:
			rows = append(rows, roomText("empty", "No checklist yet · Actions → Create"))
		case !anyOpen:
			rows = append(rows, roomText("empty", "Checklist is empty · Actions → Create"))
		case !slices.ContainsFunc(current.Items, c.matches):
			rows = append(rows, roomText("empty", "No items match these filters · Filter to change scope"))
		}
		for _, view := range current.Items {
			if c.matches(view) {
				rows = append(rows, roomChoice(string(view.Item.ID), "○ "+view.Item.Content.Title+" · "+roomAssignee(view)))
			}
		}
	case roomActions:
		rows = append(rows, roomChoice("refresh", "Refresh"))
		if len(c.unknown) > 0 {
			rows = append(rows, roomChoice("unknown", "Original unknown outcomes"))
		}
		if c.draft != nil {
			rows = append(rows, roomChoice("resume", "Resume retained draft"))
		}
		if c.submit != nil {
			rows = append(rows, roomChoice("resume-operation", "Review retained update"))
		}
		if c.draft == nil && c.submit == nil && c.writable() {
			rows = append(rows, roomChoice("create", "Create item (unassigned)"))
			if c.manager() && slices.ContainsFunc(current.Items, func(view ChecklistItemView) bool { return openItem(view.Item) }) {
				rows = append(rows, roomChoice("reorder", "Reorder open items"))
			}
		}
	case roomFilters:
		rows = append(rows, roomChoice("squad", "Squad-wide"), roomChoice("unassigned", "Unassigned"), roomChoice("member", "Choose member filter"))
	case roomMembers:
		if c.preview != nil {
			for _, member := range c.preview.Members {
				rows = append(rows, roomChoice(string(member.ID), member.Name+" · "+string(member.ID)))
			}
		}
	case roomDetails:
		id := *c.screen.item
		view := c.item(id)
		if view == nil {
			rows = append(rows, roomText("missing", "The exact item is no longer available."), roomChoice("back", "Back"), roomChoice("refresh", "Refresh"))
			break
		}
		item := view.Item
		state := "Open"
		if item.Complete {
			state = "Complete"
		}
		archived := ""
		if item.Archived {
			archived = " · archived"
		}
		rows = append(rows, roomText("detail-title", item.Content.Title), roomText("detail-state", state+" · "+roomAssignee(*view)+archived),
			roomContext("detail-item", fmt.Sprintf("Item %s · revision %d", id, item.Revision)))
		if current != nil {
			checklist := "absent"
			if current.ChecklistID != nil {
				checklist = string(*current.ChecklistID)
			}
			inventory := uint64(0)
			if current.InventoryRevision != nil {
				inventory = *current.InventoryRevision
			}
			rows = append(rows, roomContext("detail-context", fmt.Sprintf("Room %s\nChecklist %s · inventory revision %d", current.Room.ID, checklist, inventory)))
		}
		if item.Content.Body != nil {
			rows = append(rows, roomText("detail-body", *item.Content.Body))
		}
		if item.Content.Reference != nil {
			rows = append(rows, roomText("detail-reference", *item.Content.Reference))
		}
		rows = append(rows, roomChoice("back", "Back"))
		if item.Content.Reference != nil {
			rows = append(rows, roomChoice("reference", "Open reference"))
		}
		if c.writable() && c.draft == nil && c.submit == nil && openItem(item) {
			rows = append(rows, roomChoice("edit", "Edit title, body and reference"), roomChoice("complete", "Complete"))
			if c.manager() {
				rows = append(rows, roomChoice("assign", "Assign to member"))
				if item.Assignee != nil {
					rows = append(rows, roomChoice("unassign", "Unassign"))
				}
				rows = append(rows, roomChoice("archive", "Archive"), roomChoice("delete", "Delete permanently…"))
			}
		}
		rows = append(rows, roomChoice("refresh", "Refresh"))
	case roomForm:
		if d := c.draft; d != nil {
			rows = append(rows, roomChoice("title", "Title: "+d.title), roomChoice("body", "Body: "+roomBodyPreview(d.body)),
				roomChoice("reference", "Reference: "+d.reference), roomChoice("back", "Back"))
			if c.formReopened {
				rows = append(rows, roomChoice("discard", "Discard"))
			}
			rows = append(rows, roomChoice("refresh", "Refresh current state"), roomChoice("review", "Review current expectations"),
				roomChoice("apply", "Preview update…"))
		}
	case roomConfirm:
		rows = append(rows, roomChoice("cancel", "Cancel"))
		if c.targetLabel != nil {
			rows = append(rows, roomText("target-title", *c.targetLabel))
		}
		index := 0
		for _, line := range strings.Split(c.targetText(), "\n")[1:] {
			if !strings.HasPrefix(line, "Title: ") {
				rows = append(rows, roomContext(fmt.Sprintf("target-%d", index), line))
				index++
			}
		}
		if c.submit != nil {
			action := c.submit.Action
			deref := func(value **string) string {
				if value == nil || *value == nil {
					return ""
				}
				return **value
			}
			switch {
			case action.Kind == ActionCreate:
				rows = append(rows, roomText("authored", "Title: "+action.Content.Title+"\nBody: "+deref(&action.Content.Body)+"\nReference: "+deref(&action.Content.Reference)))
			case action.Kind == ActionItem && action.Mutation.Kind == MutationEdit:
				title := ""
				if action.Mutation.Edit.Title != nil {
					title = *action.Mutation.Edit.Title
				}
				rows = append(rows, roomText("authored", "Title: "+title+"\nBody: "+deref(action.Mutation.Edit.Body)+"\nReference: "+deref(action.Mutation.Edit.Reference)))
			}
		}
		confirm := "Confirm disabled until fresh review"
		if c.reviewed {
			confirm = "Confirm update"
			if c.deleting() {
				confirm = "Confirm delete"
			}
		}
		rows = append(rows, roomChoice("confirm", confirm), roomChoice("refresh", "Refresh current state"), roomChoice("review", "Review current expectations"))
	case roomReorder:
		rows = append(rows, roomChoice("cancel", "Back"))
		if c.submit != nil && c.submit.Action.Kind == ActionReorder {
			for _, id := range c.submit.Action.Order {
				if view := c.item(id); view != nil && openItem(view.Item) {
					rows = append(rows, roomChoice(string(id), view.Item.Content.Title+" · "+string(id)))
				}
			}
		}
		rows = append(rows, roomChoice("apply", "Preview full order…"))
	case roomOrderActions:
		rows = append(rows, roomChoice("up", "Move up"), roomChoice("down", "Move down"))
	}
	return rows
}

const (
	roomFile          = "squad.checklist.xml"
	roomListMarkup    = `<tmt-view version="1"><tmt-modal id="checklist" title="Checklist" placement="center" class="w-100 h-30"><tmt-scroll id="body"><tmt-list id="choices" bind="$.rows" empty="(no matching items)"><tmt-row class="flex-row gap-1"><tmt-text bind="row.cursor" class="w-1 shrink-0"/><tmt-text bind="row.label" token-bind="row.role" wrap="true"/></tmt-row></tmt-list></tmt-scroll><tmt-text slot="query" bind="$.query" token="accent" wrap="true"/><tmt-text slot="status" bind="$.status" token="waiting" wrap="true"/><tmt-text slot="footer" bind="$.footer" token="muted" class="truncate"/></tmt-modal></tmt-view>`
	roomReadingMarkup = `<tmt-view version="1"><tmt-modal id="checklist" title="Checklist" placement="center" class="w-100 h-30"><tmt-scroll id="body"><tmt-repeat each="$.notes" as="note"><tmt-text id-bind="note.id" bind="note.text" token-bind="note.role" wrap="true"/></tmt-repeat></tmt-scroll><tmt-text slot="query" bind="$.query" token="accent" wrap="true"/><tmt-text slot="status" bind="$.status" token="waiting" wrap="true"/><tmt-text slot="footer" bind="$.footer" token="muted" class="truncate"/></tmt-modal></tmt-view>`
	roomConfirmMarkup = `<tmt-view version="1"><tmt-modal id="checklist" title="Checklist" placement="center" class="w-100 h-30"><tmt-scroll id="body"><tmt-repeat each="$.notes" as="note"><tmt-text id-bind="note.id" bind="note.text" token-bind="note.role" wrap="true"/></tmt-repeat><tmt-list id="choices" bind="$.rows" empty="(no matching items)"><tmt-row class="flex-row gap-1"><tmt-text bind="row.cursor" class="w-1 shrink-0"/><tmt-text bind="row.label" token-bind="row.role" wrap="true"/></tmt-row></tmt-list></tmt-scroll><tmt-text slot="query" bind="$.query" token="accent" wrap="true"/><tmt-text slot="status" bind="$.status" token="waiting" wrap="true"/><tmt-text slot="footer" bind="$.footer" token="muted" class="truncate"/></tmt-modal></tmt-view>`
)

func roomSchema() tui.Schema {
	schema := pickerSchema([]string{"cursor", "label", "role"}, nil)
	schema.Fields["notes"] = tui.CollectionSchema(tui.ObjectSchema(map[string]tui.Schema{"id": tui.StableIDSchema(), "text": tui.ScalarSchema(), "role": tui.ScalarSchema()}))
	return schema
}

func (c *roomChecklist) heading() string {
	if c.screen.kind == roomRooms {
		return "Choose an exact Squad room · no room selected"
	}
	current := c.current()
	if current == nil {
		return "Awaiting admitted room state"
	}
	name := "Unavailable room"
	if current.Room.Name != nil {
		name = *current.Room.Name
	}
	if c.screen.kind != roomList {
		label := map[roomScreenKind]string{roomUnknown: "Original unknown outcomes", roomDetails: "Details", roomActions: "Actions", roomFilters: "Filters",
			roomForm: "Authored fields", roomConfirm: "Review exact update", roomReorder: "Open item order", roomOrderActions: "Move item"}[c.screen.kind]
		switch {
		case c.screen.kind == roomMembers && c.screen.item != nil:
			label = "Assign to member"
		case c.screen.kind == roomMembers:
			label = "Member filter"
		case c.screen.kind == roomConfirm && c.deleting():
			label = "Review delete"
		case label == "":
			label = "Checklist"
		}
		return name + " · " + label
	}
	total, visible := 0, 0
	for _, view := range current.Items {
		if openItem(view.Item) {
			total++
		}
		if c.matches(view) {
			visible++
		}
	}
	assignment := "Squad-wide"
	switch c.assignment.kind {
	case 1:
		assignment = "Unassigned"
	case 2:
		member := string(c.assignment.member)
		if c.preview != nil {
			for _, held := range c.preview.Members {
				if held.ID == c.assignment.member {
					member = held.Name
				}
			}
		}
		assignment = "Member " + member
	}
	readOnly := ""
	if !current.Room.Available {
		readOnly = " · read-only"
	}
	return fmt.Sprintf("%s · Open · %s · %d visible / %d todo%s", name, assignment, visible, total, readOnly)
}

func (c *roomChecklist) footer() string {
	switch kind := c.screen.kind; {
	case kind == roomList:
		filter, actions := " ", " "
		if c.focus == 1 {
			filter = "›"
		}
		if c.focus == 2 {
			actions = "›"
		}
		return filter + "Filter · " + actions + "Actions · ↓ at the end: these · Enter opens · Esc close"
	case kind == roomUnknown:
		return "↑↓ / PgUp/PgDn read · Esc close"
	case kind == roomDetails && c.focus == 0:
		return "↑↓ / PgUp/PgDn read · ↓ at the end: actions · Esc close"
	case kind == roomDetails:
		return "↑↓ choose · Enter select · ↑ at the top: read · Esc close"
	case kind == roomForm:
		return "↑↓ fields · type / Ctrl-U clear · Esc keeps the draft"
	case kind == roomConfirm:
		return "↑↓ choose · Enter select · Esc cancel"
	case kind == roomActions || kind == roomFilters || kind == roomMembers || kind == roomOrderActions:
		return "↑↓ choose · Enter select · Esc back"
	}
	return "↑↓ choose · Enter select · Esc close"
}

func (c *roomChecklist) render(buffer *tui.Buffer, look Look, body tui.Rect) {
	reading := c.readingScreen()
	name := "choose room"
	if current := c.current(); current != nil && current.Room.Name != nil {
		name = *current.Room.Name
	}
	title := "Checklist · " + name
	confirm, form := c.screen.kind == roomConfirm, c.screen.kind == roomForm
	key := fmt.Sprintf("%s/%t/%t/%t", title, reading, confirm, form)
	if c.template == nil || c.template.key != key {
		escaped := strings.NewReplacer("&", "&amp;", "<", "&lt;", `"`, "&quot;").Replace(clistyle.Escape(title))
		markup := roomListMarkup
		switch {
		case confirm:
			markup = roomConfirmMarkup
		case reading:
			markup = roomReadingMarkup
		}
		if form {
			markup = strings.ReplaceAll(markup, `token-bind="row.role" wrap="true"`, `token-bind="row.role" class="truncate"`)
		}
		markup = strings.Replace(markup, `title="Checklist"`, `title="`+escaped+`"`, 1)
		c.template = &notesTemplate{key, compilePicker(roomFile, markup, roomSchema())}
	}
	all := c.rows()
	var notes []roomRow
	for _, row := range all {
		if reading || confirm && row.disabled {
			notes = append(notes, row)
		}
	}
	rows := c.choiceRows()
	state := c.panel
	switch {
	case reading:
		state = c.reading
	case c.screen.kind == roomList:
		state = c.list
	}
	state.reconcile(roomListRows(rows))
	selected := ""
	if !reading {
		selected, _ = state.list.Selected()
	}
	role := func(row roomRow) string {
		if row.muted {
			return "muted"
		}
		return "text"
	}
	values := []any{}
	for _, row := range rows {
		cursor := ""
		if selected == row.id {
			cursor = "›"
		}
		values = append(values, surfaceValue("id", row.id, "disabled", row.disabled, "label", row.label, "role", role(row), "cursor", cursor))
	}
	status := ""
	switch {
	case c.pending != nil:
		status = "Loading…"
	case c.failure != nil:
		status = string(c.failure.Code) + ": " + c.failure.Message + " · Refresh explicitly"
	case c.notice != nil:
		status = *c.notice
	}
	noteValues := []any{}
	for _, row := range notes {
		for index, text := range strings.Split(row.label, "\n") {
			noteValues = append(noteValues, surfaceValue("id", fmt.Sprintf("%s:%d", row.id, index), "text", text, "role", role(row)))
		}
	}
	value := surfaceValue("rows", values, "query", c.heading(), "status", status, "notes", noteValues, "footer", c.footer())
	if reading {
		state.renderModal(roomFile, c.template.template, value, buffer, look, body)
	} else {
		state.render(roomFile, c.template.template, value, buffer, look, body)
	}
	c.controls = [2]tui.Rect{}
	if c.screen.kind == roomList && state.frame != nil {
		footer := state.frame.Areas.Footer
		for index, span := range [][2]uint16{{0, 7}, {10, 8}} {
			if footer.Height > 0 && footer.Width >= span[0]+span[1] {
				c.controls[index] = tui.NewRect(footer.X+span[0], footer.Y, span[1], 1)
			}
		}
	}
	// All exact-target lines and Cancel/Confirm must fit at once.
	c.readable = false
	if confirm && state.frame != nil && state.frame.Areas.Content.Width >= 38 && state.frame.List != nil {
		frame := state.frame
		readable := true
		for _, row := range notes {
			for index, text := range strings.Split(row.label, "\n") {
				id := fmt.Sprintf("%s:%d", row.id, index)
				height := tui.MeasureText(text, tui.WrapFlow(), tui.Space{Kind: tui.SpaceCells, Cells: frame.Areas.Content.Width})[1]
				readable = readable && slices.ContainsFunc(frame.Hits, func(hit tui.SurfaceHit) bool {
					return len(hit.ID) > 0 && hit.ID[len(hit.ID)-1] == id && hit.Rect.Height == height
				})
			}
		}
		for _, id := range []string{"cancel", "confirm"} {
			readable = readable && slices.ContainsFunc(frame.List.Geometry, func(row tui.RowGeometry) bool {
				return row.ID == id && int(row.Visible.Height) == row.Lines.End-row.Lines.Start && row.Visible.Width >= 38
			})
		}
		c.readable = readable
	}
}

func (a *boardApp) roomChecklistShown() bool { return a.roomChecklist != nil && a.roomChecklist.active }

// roomChecklistMouse: a squad's todo count is a control before the row.
func (a *boardApp) roomChecklistMouse(event tui.MouseEvent) bool {
	if !left(event, tui.MouseDown) {
		return false
	}
	at := tui.Position{X: event.Column, Y: event.Row}
	for _, hit := range a.roomCountHits {
		if hit.area.Contains(at) {
			a.openRoomChecklist(hit.room)
			return true
		}
	}
	return false
}

type roomCountHit struct {
	area tui.Rect
	room string
}

func (a *boardApp) openRoomChecklist(room string) {
	target := squadTarget(room)
	if a.snapshot() == nil || a.modalOpen() || !slices.ContainsFunc(a.rows(), func(row OpsTreeRow) bool { return row.Target == target }) {
		return
	}
	if c := a.roomChecklist; c != nil && (c.room == nil || string(*c.room) != room) && c.holdsIntent() {
		a.say("Finish the retained Checklist in its original room before opening another.")
		return
	}
	if a.setAsideTalk() {
		a.workspace.Selected = &target
		if a.selectionVisible() {
			a.openChecklist()
		}
	}
}

func (a *boardApp) openChecklist() {
	if a.settings != nil || a.coreSettings != nil || a.panels != nil || a.themePicker != nil || !a.setAsideTalk() {
		a.say("Close the current input or overlay before opening Checklist.")
		return
	}
	a.menu = nil
	var room *ChecklistID
	if selected := a.workspace.Selected; a.selectionVisible() && selected != nil && selected.Kind == TargetSquad {
		if id, err := ParseChecklistID(selected.Room); err == nil {
			room = &id
		}
	}
	// A retained draft belongs to its original room even after the board
	// navigates.
	if c := a.roomChecklist; c == nil || !sameChecklistRoom(c.room, room) && !c.holdsIntent() {
		a.roomChecklistGeneration++
		a.roomChecklist = newRoomChecklist(a.roomChecklistGeneration, room)
	}
	c := a.roomChecklist
	if !c.active && c.screen.kind == roomForm {
		c.formReopened = true
	}
	c.active = true
	c.returnTo = &roomReturn{pane: a.focused()}
	a.roomRead(c)
}

func sameChecklistRoom(a, b *ChecklistID) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

func (a *boardApp) roomChecklistEvent(event tui.Event) {
	c := a.roomChecklist
	a.roomInput(c, event)
	if !c.active && c.submitting() {
		a.say(roomRunning)
	}
}

// roomChecklistClose is Esc or an outside press: a running update hides
// and keeps going.
func (a *boardApp) roomChecklistClose() {
	c := a.roomChecklist
	if c == nil {
		return
	}
	c.active = false
	c.invalidate()
	if c.submitting() {
		a.say(roomRunning)
	}
}

func (a *boardApp) finishedRoomChecklist(done roomLoaded) {
	c := a.roomChecklist
	if c == nil {
		return
	}
	hidden := !c.active && c.submitting()
	if c.loaded(done) && c.current() != nil {
		a.notes.observeRoom(*c.current(), time.Now())
	}
	if hidden && !c.submitting() {
		line := ""
		switch {
		case c.failure != nil:
			line = "✕ " + c.failure.Message
		case c.notice != nil:
			line = *c.notice
		}
		if line != "" {
			a.say(line + " · " + roomReopen)
		}
	}
}
