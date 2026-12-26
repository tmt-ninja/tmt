package ops

import (
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The selected conversation's checklist: its keys and writes
// (board/conversation_checklist/overlay.rs). The items and the unsent form
// stay in notesState. This owns the dialog, cursor and notice.

type notesController struct {
	key   checklistKey
	cache notesProjection
	// deleting is the item asked to delete; Enter does it, Esc keeps it.
	deleting *ChecklistID
	// notice is one line for the last thing that went wrong, in Core's
	// words where it has them.
	notice *string
	// reveal is the item to put the cursor on once the list has it.
	reveal   *ChecklistID
	ui       *pickerState
	template *notesTemplate
	kindHits []notesKindHit
	// linkHits are where the last paint put each link's cells.
	linkHits []notesLinkHit
	// hovered is the link under the pointer: its item and which of the
	// item's links it is.
	hovered *notesLinkRef
	dialog  tui.DialogState
	hits    tui.DialogHits
	buttons []tui.Button
	hot     *tui.Rect
	closed  bool
}

type notesKindHit struct {
	area tui.Rect
	kind noteKind
}

type notesLinkRef struct {
	row  string
	link int
}

// notesLinkHit is one painted cell of a link: its row, which of the row's
// links it is (0 for the item's own link, then the title's bare links in
// order) and the address it opens.
type notesLinkHit struct {
	area tui.Rect
	notesLinkRef
	url string
}

func newNotesController(key checklistKey) *notesController {
	return &notesController{key: key, ui: newPickerState(nil)}
}

// ownsTyping: an unsent form takes every key, digits and letters included,
// until it is sent.
func (c *notesController) ownsTyping(notes *notesState) bool {
	draft := notes.draft(c.key)
	return draft != nil && !draft.sent()
}

func (c *notesController) seededForm(notes *notesState) bool {
	draft := notes.draft(c.key)
	return draft != nil && draft.seed != nil
}

// close is Esc or an outside press: the unsent form's text is kept for the
// next open, except an empty form or an unchanged edit.
func (c *notesController) close(notes *notesState) {
	if c.ownsTyping(notes) && notes.draft(c.key).untouched() {
		notes.dropDraft(c.key)
	}
}

func (c *notesController) modalOuter() *tui.Rect { return c.ui.outer() }

func (c *notesController) invalidate() {
	c.kindHits, c.linkHits = nil, nil
	c.hits, c.hot = tui.DialogHits{}, nil
	c.ui.frame = nil
}

func (c *notesController) linkAt(x, y uint16) *notesLinkHit {
	for i := range c.linkHits {
		if c.linkHits[i].area.Contains(tui.Position{X: x, Y: y}) {
			return &c.linkHits[i]
		}
	}
	return nil
}

// movePointer follows the pointer over the links; true when the
// highlighted link changed.
func (c *notesController) movePointer(x, y uint16) bool {
	c.hot = nil
	for _, r := range c.hits.Buttons {
		if r != nil && r.Contains(tui.Position{X: x, Y: y}) {
			c.hot = r
			break
		}
	}
	var next *notesLinkRef
	if hit := c.linkAt(x, y); hit != nil {
		ref := hit.notesLinkRef
		next = &ref
	}
	if (next == nil) == (c.hovered == nil) && (next == nil || *next == *c.hovered) {
		return false
	}
	c.hovered = next
	c.ui.frame = nil
	return true
}

// items are the open items as the list shows them; a painted list reports
// its ages to clock, input passes nil.
func (c *notesController) items(notes *notesState, clock *frameClock) []notesRow {
	preview := notes.preview(c.key)
	now := nowMS()
	if c.cache.preview != preview || now >= c.cache.deadline {
		var local frameClock
		local.begin()
		var rows []notesRow
		if preview != nil {
			rows = notesRows(preview, now, &local)
		}
		c.cache = notesProjection{preview: preview, rows: rows, deadline: local.deadline, list: notesListRows(rows)}
	}
	clock.changesAt(c.cache.deadline)
	return c.cache.rows
}

// notesListRows: an item's row is its own UUID.
func notesListRows(items []notesRow) []tui.ListRow {
	rows := make([]tui.ListRow, 0, len(items))
	for _, row := range items {
		rows = append(rows, tui.ListRow{ID: string(row.id)})
	}
	return rows
}

func (c *notesController) selected(items []notesRow) *notesRow {
	id, ok := c.ui.list.Selected()
	if !ok {
		return nil
	}
	for i := range items {
		if string(items[i].id) == id {
			return &items[i]
		}
	}
	return nil
}

func (c *notesController) say(words string) {
	c.notice = &words
	c.invalidate()
}

func (c *notesController) revision(notes *notesState, item ChecklistID) (uint64, bool) {
	if preview := notes.preview(c.key); preview != nil {
		for _, view := range preview.Current.Items {
			if view.Item.ID == item {
				return view.Item.Revision, true
			}
		}
	}
	return 0, false
}

func (c *notesController) inventory(notes *notesState) *uint64 {
	if preview := notes.preview(c.key); preview != nil {
		return preview.Current.InventoryRevision
	}
	return nil
}

// write puts a change on the action lane; false when it could not start.
func (c *notesController) write(a *boardApp, change notesChange) bool {
	task, ok := a.notes.startWrite(c.key, change)
	switch {
	case ok:
		c.notice, c.deleting = nil, nil
		c.invalidate()
		a.submit("", func(core *Core) func(*boardApp) {
			completed := completeNotes(core, task)
			return func(a *boardApp) { a.notesFinished(completed) }
		})
	case a.notes.writing(c.key):
		c.say("Saving the last change…")
	default:
		c.say("The checklist has not been read yet.")
	}
	return ok
}

func (c *notesController) ask(a *boardApp) {
	if key := a.conversationChecklistKey(); key == nil || *key != c.key {
		c.say("The selected agent changed. Reopen the checklist.")
		return
	}
	a.askChecklistUpdate()
}

// The dialog owns its buttons and dismissal. The editor and list keep
// their existing key handling, including Enter on a link and Shift+arrows.
func (c *notesController) dialogEvent(a *boardApp, event tui.Event) bool {
	var input tui.DialogInput
	draft := a.notes.draft(c.key)
	switch event.Kind {
	case tui.EventMouse:
		if c.hits.Outer.IsEmpty() {
			return true
		}
		input = c.dialog.Mouse(event.Mouse, c.hits, c.buttons)
	case tui.EventKey:
		if draft != nil || c.deleting != nil {
			return false
		}
		input = c.dialog.Key(tui.DialogList, event.Key, nil, c.buttons)
	}
	switch input.Kind {
	case tui.DialogInputCancel:
		c.close(&a.notes)
		c.closed = true
	case tui.DialogInputChoose:
		if input.Index == len(c.buttons)-1 {
			if c.deleting != nil {
				c.deleting = nil
				c.invalidate()
				return true
			}
			c.close(&a.notes)
			c.closed = true
		} else if draft != nil || c.deleting != nil {
			if draft != nil {
				c.form(a, tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyEnter}, 0))
			} else {
				c.delete(a, *c.deleting)
			}
		} else {
			switch input.Index {
			case 0:
				c.ask(a)
			case 1:
				c.begin(a, addNotesDraft())
			case 2:
				c.edit(a, c.items(&a.notes, nil))
			}
		}
		c.dialog = tui.DialogState{}
		c.invalidate()
	default:
		return false
	}
	return true
}

func (c *notesController) event(a *boardApp, event tui.Event) {
	if event.Kind == tui.EventResize {
		c.invalidate()
		return
	}
	if event.Kind == tui.EventKey && event.Key.Kind != tui.KeyRelease && event.Key.Modifiers == tui.KeyModControl && event.Key.Code == tui.CharKey('l') && a.ctrlLIsChecklist() {
		c.close(&a.notes)
		c.closed = true
		return
	}
	if a.tab == TabAgents && c.dialogEvent(a, event) {
		return
	}
	if a.notes.draft(c.key) != nil {
		c.form(a, event)
		return
	}
	items := c.items(&a.notes, nil)
	c.ui.reconcile(notesListRows(items))
	if event.Kind == tui.EventKey {
		key := event.Key
		if key.Kind == tui.KeyRelease {
			return
		}
		if c.deleting != nil {
			switch key.Code.Kind {
			case tui.KeyEnter:
				c.delete(a, *c.deleting)
			case tui.KeyEsc:
				c.deleting = nil
				c.invalidate()
			}
			return
		}
		char := key.Code.Kind == tui.KeyChar && notesPlain(key)
		switch {
		case char && key.Code.Char == 'U':
			c.ask(a)
			return
		case key.Code.Kind == tui.KeyEsc, char && key.Code.Char == 'q':
			c.closed = true
			return
		// #7256: n adds, x removes (with its confirm), # inserts a reference
		// as in Talk.
		case char && key.Code.Char == 'n':
			c.begin(a, addNotesDraft())
			return
		case char && key.Code.Char == 'e':
			c.edit(a, items)
			return
		case key.Code.Kind == tui.KeyChar && key.Code.Char == '#' && c.canReference(a):
			current, item := c.referenceSelection(&a.notes)
			if item == nil {
				return
			}
			before := 0
			if a.input != nil {
				before = a.input.text.Len()
			}
			a.addChatQuote("Checklist", checklistReferenceText(*current, *item))
			if a.input != nil && a.input.text.Len() > before {
				c.closed = true
			}
			return
		case char && key.Code.Char == 'x':
			if row := c.selected(items); row != nil {
				id := row.id
				c.notice, c.deleting = nil, &id
				c.invalidate()
			}
			return
		case (key.Code.Kind == tui.KeyUp || key.Code.Kind == tui.KeyDown) && key.Modifiers.Contains(tui.KeyModShift):
			c.reorder(a, items, key.Code.Kind == tui.KeyDown)
			return
		}
	}
	if event.Kind == tui.EventMouse && event.Mouse.Kind == tui.MouseDown && event.Mouse.Button == tui.MouseLeft {
		at := tui.Position{X: event.Mouse.Column, Y: event.Mouse.Row}
		// A press on a link opens it; the rest of the row still chooses it.
		if hit := c.linkAt(at.X, at.Y); hit != nil && hit.url != "" && slices.ContainsFunc(items, func(row notesRow) bool { return string(row.id) == hit.row }) {
			c.ui.list.Select(hit.row)
			c.ui.frame = nil
			a.openWebLink(hit.url)
			return
		}
	}
	input := c.ui.input(event)
	if input != nil && input.Kind == tui.PickerInputEvent && input.Event.Kind == tui.PickerConfirm && event.Kind == tui.EventKey {
		c.activate(a, items, input.Event.Value)
	}
}

// activate: Enter opens the selected item's reference, if it has one.
func (c *notesController) activate(a *boardApp, items []notesRow, id string) {
	for _, row := range items {
		if string(row.id) == id && row.reference != nil {
			a.openWebLink(*row.reference)
			return
		}
	}
}

func (c *notesController) canReference(a *boardApp) bool {
	key := a.conversationChecklistKey()
	return a.tab == TabAgents && key != nil && *key == c.key && (a.input == nil || a.checklistReferenceKey() != nil)
}

func (c *notesController) selectedCanReference(a *boardApp) bool {
	if c.deleting != nil || !c.canReference(a) {
		return false
	}
	_, item := c.referenceSelection(&a.notes)
	return item != nil
}

func (c *notesController) referenceSelection(notes *notesState) (*ChecklistCurrent, *ChecklistItemView) {
	preview := notes.preview(c.key)
	id, ok := c.ui.list.Selected()
	if preview == nil || !ok {
		return nil, nil
	}
	for i := range preview.Current.Items {
		if view := &preview.Current.Items[i]; !view.Item.Archived && string(view.Item.ID) == id {
			return &preview.Current, view
		}
	}
	return nil, nil
}

func (c *notesController) selectedHasLink(notes *notesState) bool {
	row := c.selected(c.items(notes, nil))
	return row != nil && row.reference != nil
}

func (c *notesController) delete(a *boardApp, item ChecklistID) {
	revision, ok := c.revision(&a.notes, item)
	inventory := c.inventory(&a.notes)
	if !ok || inventory == nil {
		c.deleting = nil
		c.say("That note was removed elsewhere.")
		return
	}
	c.write(a, notesChange{kind: notesDelete, item: item, revision: revision, inventory: inventory})
}

// reorder moves the item one place, which swaps it with that neighbour in
// the stored order.
func (c *notesController) reorder(a *boardApp, items []notesRow, down bool) {
	row, inventory, preview := c.selected(items), c.inventory(&a.notes), a.notes.preview(c.key)
	if row == nil || inventory == nil || preview == nil {
		return
	}
	at := slices.IndexFunc(items, func(other notesRow) bool { return other.id == row.id })
	neighbour := at + 1
	if !down {
		neighbour = at - 1
	}
	if at < 0 || neighbour < 0 || neighbour >= len(items) {
		return
	}
	order := make([]ChecklistID, 0, len(preview.Current.Items))
	for _, view := range preview.Current.Items {
		order = append(order, view.Item.ID)
	}
	i, j := slices.Index(order, row.id), slices.Index(order, items[neighbour].id)
	if i < 0 || j < 0 {
		return
	}
	order[i], order[j] = order[j], order[i]
	c.write(a, notesChange{kind: notesReorder, inventory: inventory, order: order})
}

func (c *notesController) begin(a *boardApp, draft *notesDraft) {
	if a.notes.preview(c.key) == nil {
		c.say("The checklist has not been read yet.")
		return
	}
	a.notes.keep(c.key, draft)
	c.notice = nil
	c.invalidate()
}

func (c *notesController) edit(a *boardApp, items []notesRow) {
	row := c.selected(items)
	if row == nil {
		return
	}
	revision, ok := c.revision(&a.notes, row.id)
	if !ok {
		return
	}
	c.begin(a, editNotesDraft(row.id, revision, row.title, row.reference))
}

// form takes the unsent form's keys: every key but Esc, Enter and the
// field switches.
func (c *notesController) form(a *boardApp, event tui.Event) {
	draft := a.notes.draft(c.key)
	sent := draft.sent()
	switch {
	case event.Kind == tui.EventKey && event.Key.Kind != tui.KeyRelease:
		key := event.Key
		switch {
		case key.Code.Kind == tui.KeyEsc:
			c.close(&a.notes)
			c.closed = true
			return
		case sent:
		case key.Code.Kind == tui.KeyEnter && draft.onDiscard():
			a.notes.dropDraft(c.key)
			c.invalidate()
			return
		case key.Code.Kind == tui.KeyEnter:
			c.submit(a)
			return
		case key.Code.Kind == tui.KeyUp || key.Code.Kind == tui.KeyDown:
			stops, step := draft.stops(), 1
			if key.Code.Kind == tui.KeyUp {
				step = draft.stops() - 1
			}
			draft.focus = (draft.focus + step) % stops
		case (key.Code.Kind == tui.KeyLeft || key.Code.Kind == tui.KeyRight) && draft.seed != nil && draft.focus == 0:
			if draft.seed.kind == noteTodo {
				draft.seed.kind = noteLink
			} else {
				draft.seed.kind = noteTodo
			}
		default:
			if field, ok := draft.field(); ok {
				draft.fields[field].Key(key, 65535, searchMaxBytes)
			}
		}
	case event.Kind == tui.EventMouse && !sent && event.Mouse.Kind == tui.MouseDown && event.Mouse.Button == tui.MouseLeft:
		at := tui.Position{X: event.Mouse.Column, Y: event.Mouse.Row}
		for _, hit := range c.kindHits {
			if hit.area.Contains(at) && draft.seed != nil {
				draft.seed.kind, draft.focus = hit.kind, 0
				break
			}
		}
	case event.Kind == tui.EventPaste && !sent:
		if field, ok := draft.field(); ok && !pasteField(&draft.fields[field], event.Paste) {
			c.say("That text is too long for one line.")
			return
		}
	}
	c.notice = nil
	c.invalidate()
}

func (c *notesController) submit(a *boardApp) {
	if a.notes.preview(c.key) == nil {
		c.say("The checklist has not been read yet; your draft is kept.")
		return
	}
	draft := a.notes.draft(c.key)
	if draft == nil {
		return
	}
	content, refusal := draft.content()
	if refusal != "" {
		c.say(refusal)
		return
	}
	if draft.seed != nil && !a.noteSeedCurrent(*draft.seed) {
		c.say("The conversation changed; your draft is kept.")
		return
	}
	change := notesChange{title: content.title, reference: content.reference}
	if draft.aim.edit {
		if _, ok := c.revision(&a.notes, draft.aim.item); !ok {
			c.say("That note was removed elsewhere; your draft is kept.")
			return
		}
		change.kind, change.item, change.revision = notesEdit, draft.aim.item, draft.aim.revision
	} else {
		change.kind, change.inventory = notesAdd, c.inventory(&a.notes)
		if draft.seed != nil {
			body := draft.seed.source.body()
			change.body = &body
		}
	}
	if c.write(a, change) {
		draft.send()
	}
}

// written: the cursor goes to the item a write made, or the notice says
// why not.
func (c *notesController) written(notes *notesState, written notesWritten) {
	if written.err == nil {
		c.notice = nil
		if preview := notes.preview(c.key); preview != nil && written.item != nil {
			for _, view := range preview.Current.Items {
				if view.Item.ID == *written.item && view.Item.Complete {
					text := "✓ Completed " + view.Item.Content.Title
					c.notice = &text
				}
			}
		}
		c.reveal = written.item
	} else {
		text := written.err.Message
		switch {
		case written.err.Code == ChecklistConflict && notes.draft(c.key) != nil:
			text = "Changed elsewhere. Your draft is kept; Enter applies it to the new version."
		case written.err.Code == ChecklistConflict:
			text = "Changed elsewhere. The list is refreshed; try again."
		case written.err.Code == ChecklistDeleted:
			text = "That note was removed elsewhere."
		}
		c.notice = &text
	}
	c.invalidate()
}

// checklistReferenceText is the reference sent in chat and quoted from the
// Checklist page.
func checklistReferenceText(current ChecklistCurrent, item ChecklistItemView) string {
	return "#" + singleLine(item.Item.Content.Title) + " (" + checklistShortID(current, item) + ")"
}

func checklistShortID(current ChecklistCurrent, item ChecklistItemView) string {
	ids := make([]ChecklistID, 0, len(current.Items))
	for _, view := range current.Items {
		ids = append(ids, view.Item.ID)
	}
	return item.Item.ID.ShortIn(ids)
}

// checklistItemReference is the selected conversation's one unarchived
// item whose UUID starts with prefix.
func (a *boardApp) checklistItemReference(prefix string) (checklistKey, *ChecklistItemView) {
	key := a.conversationChecklistKey()
	if key == nil {
		return checklistKey{}, nil
	}
	preview := a.notes.preview(*key)
	if preview == nil {
		return checklistKey{}, nil
	}
	var found *ChecklistItemView
	for i := range preview.Current.Items {
		if view := &preview.Current.Items[i]; len(view.Item.ID) >= len(prefix) && string(view.Item.ID[:len(prefix)]) == prefix {
			if found != nil {
				return checklistKey{}, nil
			}
			found = view
		}
	}
	if found == nil || found.Item.Archived {
		return checklistKey{}, nil
	}
	return *key, found
}

// checklistReferenceKey: a retained editor can outlive the selected row;
// never borrow another member's list.
func (a *boardApp) checklistReferenceKey() *checklistKey {
	if a.input == nil || a.input.compose != composeTalk {
		return nil
	}
	target := a.conversationTarget()
	if (a.input.target == nil) != (target == nil) || target != nil && *a.input.target != *target {
		return nil
	}
	return a.conversationChecklistKey()
}

func (a *boardApp) noteSeedCurrent(seed notesSeed) bool {
	key := a.conversationChecklistKey()
	me := a.view
	return key != nil && *key == seed.key && me != nil && equalString(me.meID, seed.actor) && !a.loading
}

func (a *boardApp) addToNotes(seed notesSeed) {
	if !a.noteSeedCurrent(seed) {
		a.say("The conversation changed; open Add to checklist again.")
		return
	}
	if a.searching || a.overlayOpen() {
		a.say("Close the current input or overlay before adding to the checklist.")
		return
	}
	key := seed.key
	if a.notes.draft(key) == nil && (len(seed.title) > searchMaxBytes || len(seed.reference) > searchMaxBytes) {
		a.say("That selection or link is too long for the checklist form; select a shorter title.")
		return
	}
	if !a.setAsideTalk() {
		a.say("Finish the current field before adding to the checklist.")
		return
	}
	controller := newNotesController(key)
	if draft := a.notes.draft(key); draft != nil {
		draft.reopened = !draft.untouched()
		notice := "Your existing checklist draft is kept; finish or discard it first."
		controller.notice = &notice
	} else {
		a.notes.keep(key, seededNotesDraft(seed))
	}
	a.menu = nil
	a.notesOverlay = controller
}

func (a *boardApp) openNotes() { a.openNotesWith(false) }

func (a *boardApp) openNotesFromInput() { a.openNotesWith(true) }

func (a *boardApp) openNotesWith(keepInput bool) {
	if a.searching || a.overlayOpen() {
		a.say("Close the current input or overlay before opening the checklist.")
		return
	}
	key := a.conversationChecklistKey()
	if key == nil {
		a.say("Select a squad member before opening the checklist.")
		return
	}
	if !keepInput && !a.setAsideTalk() {
		a.say("Finish the current field before opening the checklist.")
		return
	}
	a.menu = nil
	// A kept draft with text comes back with Discard.
	if draft := a.notes.draft(*key); draft != nil {
		draft.reopened = !draft.untouched()
	}
	a.notesOverlay = newNotesController(*key)
}

func (a *boardApp) openChecklistItem(key checklistKey, id ChecklistID) {
	if current, item := a.checklistItemReference(string(id)); item == nil || current != key {
		a.say("This checklist item is unavailable.")
		return
	}
	a.openNotesFromInput()
	if a.notesOverlay != nil {
		a.notesOverlay.reveal = &id
	}
}

// openNotesAdding opens key's checklist straight into a new item: the
// member frame's `+ Add item`.
func (a *boardApp) openNotesAdding(key checklistKey) {
	if a.searching || a.overlayOpen() || !a.setAsideTalk() {
		a.say("Close the current input or overlay before opening the checklist.")
		return
	}
	a.menu = nil
	controller := newNotesController(key)
	controller.begin(a, addNotesDraft())
	a.notesOverlay = controller
}

func (a *boardApp) askChecklistUpdate() {
	key := a.conversationChecklistKey()
	if key == nil || key.member == "" {
		return
	}
	recipient := key.member
	if a.notes.preview(*key) == nil {
		a.say("The checklist is unavailable; nothing was sent.")
		return
	}
	if ask := a.notes.asks[recipient]; ask != nil && ask.updatedMS == nil {
		return
	}
	if a.view == nil || a.view.meID == nil {
		a.say("No sender is available; nothing was sent.")
		return
	}
	sender := *a.view.meID
	snapshot := a.snapshot()
	if snapshot == nil {
		return
	}
	var squad string
	for _, s := range snapshot.Roster.Squads {
		if s.RoomID == key.room {
			squad = s.Name
		}
	}
	member := snapshot.Roster.Members[recipient]
	if squad == "" || member == nil {
		return
	}
	if a.notes.asks == nil {
		a.notes.asks = map[string]*notesAsk{}
	}
	a.notes.asks[recipient] = &notesAsk{sender: sender}
	a.sendChecklistAsk(sender, recipient, squad, member.Name)
}

func (a *boardApp) closeNotesPage() {
	if controller := a.notesOverlay; controller != nil {
		a.notesOverlay = nil
		controller.close(&a.notes)
	}
}

// notesEvent routes an event to the checklist; false when none is open.
func (a *boardApp) notesEvent(event tui.Event) bool {
	controller := a.notesOverlay
	if controller == nil {
		return false
	}
	a.notesOverlay = nil
	controller.event(a, event)
	if !controller.closed {
		a.notesOverlay = controller
	}
	return true
}

func (a *boardApp) notesModal() bool { return a.notesOverlay != nil }

// sendChecklistAsk asks the member, by chat, to go over its checklist.
func (a *boardApp) sendChecklistAsk(sender, recipient, squad, name string) {
	a.sendPlainChat("Checklist update/"+recipient, sender, recipient, name, notesAskText, inlineBody(&squad, &name, notesAskText, false), nil)
}

// sendPlainChat sends a message that the board wrote for the person's press.
// refused, when there is one, runs when Core did not take it.
func (a *boardApp) sendPlainChat(what, sender, recipient, name, text, fallback string, refused func(*boardApp)) {
	a.submit("Sending…", func(core *Core) func(*boardApp) {
		completed := sendCompleted{what: what, to: name}
		config, err := LoadConfig(core)
		if err == nil {
			completed.outcome.accepted, err = sendChat(core, config, sender, recipient, text, fallback, false)
		}
		completed.outcome.err = err
		return func(a *boardApp) {
			a.finishedSend(completed)
			if refused != nil && !completed.sendAccepted() {
				refused(a)
			}
		}
	})
}

func notesPlain(key tui.KeyEvent) bool {
	return !key.Modifiers.Intersects(tui.KeyModControl | tui.KeyModAlt)
}

// selectRightTab selects the Agents tab's right pane; choosing the pane
// already shown changes nothing.
func (a *boardApp) selectRightTab(tab rightTab) {
	if a.tab != TabAgents || a.rightTab == tab {
		return
	}
	a.rightTab = tab
}

// notesKey opens the checklist without dropping the composer draft.
func (a *boardApp) notesKey(key tui.KeyEvent) bool {
	ctrlL := key.Code == tui.CharKey('l') && key.Modifiers == tui.KeyModControl
	if a.input != nil && ctrlL && a.conversationChecklistKey() != nil && a.ctrlLIsChecklist() {
		if projection := a.composerProjection(); projection != nil && projection.focused {
			a.openNotesFromInput()
			return true
		}
	}
	return false
}

// openChecklistLink is a checklist caption's menu: Open in checklist.
func (a *boardApp) openChecklistLink(hit linkHit) {
	ref := hit.checklist
	if ref == nil {
		return
	}
	key, item := a.checklistItemReference(string(ref.id))
	if item == nil || key != ref.key {
		a.say("This checklist item is unavailable.")
		return
	}
	anchor := hit.area
	a.menu = &boardMenu{title: singleLine(item.Item.Content.Title), anchor: &anchor, entries: []boardMenuEntry{{label: "Open in checklist",
		id: "checklist-item:" + key.room + "\n" + key.member + "\n" + string(ref.id)}}}
}
