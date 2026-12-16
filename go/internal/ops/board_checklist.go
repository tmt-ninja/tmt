package ops

import (
	"slices"
	"sort"
	"time"
)

// Held room and conversation summaries, with conversation lists read and
// written on the lane (board/conversation_checklist.rs). The board keeps
// only what it paints; the admitted checklist service stays the one owner
// of the items.

const (
	// notesFresh is how long a read stays current while its conversation is
	// on screen: an agent can edit the same list through the CLI.
	notesFresh = 5 * time.Second
	// notesRetry spaces the reads of a list that failed.
	notesRetry      = 30 * time.Second
	notesBackground = 60 * time.Second
)

func checklistCountsOf(items []ChecklistItemView) checklistCounts {
	var counts checklistCounts
	for _, view := range items {
		if openItem(view.Item) {
			if view.Item.Content.Reference != nil {
				counts.links++
			}
			counts.todo++
		}
	}
	return counts
}

// checklistKeyOf is a squad member's list in its room; the Common pool has
// no room.
func checklistKeyOf(target OpsTarget) (checklistKey, bool) {
	if target.Kind != TargetMember || !target.HasRoom {
		return checklistKey{}, false
	}
	return checklistKey{target.Room, target.Identity}, true
}

// checklistListKey is the list a row shows: a member's, or its squad's room.
func checklistListKey(target OpsTarget) (checklistKey, bool) {
	switch {
	case target.Kind == TargetSquad:
		return checklistKey{room: target.Room}, true
	case target.Kind == TargetMember && target.HasRoom:
		return checklistKey{target.Room, target.Identity}, true
	}
	return checklistKey{}, false
}

type notesWorkKind uint8

const (
	notesRead notesWorkKind = iota
	notesCounts
	notesWrite
)

// notesTask is one job for the lane; epoch is the list generation a read
// began at, so a write in between makes its answer stale.
type notesTask struct {
	key   checklistKey
	kind  notesWorkKind
	after uint64
	write notesChange
	epoch uint64
}

// notesCompleted is a task's answer.
type notesCompleted struct {
	key      checklistKey
	epoch    uint64
	kind     notesWorkKind
	preview  *ChecklistPreview
	failure  *string
	activity notesActivityRead
	counts   checklistCounts
	applied  *ChecklistApplied
	refused  *ChecklistError
}

// notesWritten is how a write ended, for the overlay that asked for it.
type notesWritten struct {
	key  checklistKey
	item *ChecklistID
	err  *ChecklistError
}

type notesEntry struct {
	summary  checklistSummary
	activity notesHeld
	// preview is the last admitted list; the summary derives from it.
	preview   *ChecklistPreview
	at        time.Time
	previewAt *time.Time
	// epoch is bumped by every write, so a read begun before it cannot
	// overwrite what it changed.
	epoch   uint64
	writing bool
}

// adoptCurrent takes the list a write answered with, and counts it.
func (e *notesEntry) adoptCurrent(current ChecklistCurrent) {
	counts := checklistCountsOf(current.Items)
	e.summary = checklistSummary{counts: &counts}
	if e.preview != nil {
		// Each published preview owns one immutable list revision.
		next := *e.preview
		next.Current = current
		e.preview = &next
	}
	e.activity.present(e.preview)
}

// notesState holds every list the board reads. A board built without a
// lane (a test, a preview) reads nothing until enabled.
type notesState struct {
	reading bool
	lists   map[checklistKey]*notesEntry
	// read is the one quiet read on the lane.
	read *checklistKey
	// backgroundAt is the earliest background retry.
	backgroundAt *time.Time
	// scope is the admitted lists, independent of search and the viewport.
	scope  map[checklistKey]bool
	drafts map[checklistKey]*notesDraft
	asks   map[string]*notesAsk
}

func (s *notesState) entry(key checklistKey) *notesEntry {
	if s.lists == nil {
		return nil
	}
	return s.lists[key]
}

func (s *notesState) newEntry(key checklistKey, now time.Time) *notesEntry {
	if s.lists == nil {
		s.lists = map[checklistKey]*notesEntry{}
	}
	entry := &notesEntry{summary: checklistSummary{pending: true}, at: now}
	s.lists[key] = entry
	return entry
}

func (s *notesState) enable() { s.reading = true }

// observeRoster reconciles to the roster's lists when they changed.
func (s *notesState) observeRoster(targets []OpsTarget) {
	var keys []checklistKey
	for _, target := range targets {
		if key, ok := checklistListKey(target); ok {
			keys = append(keys, key)
		}
	}
	s.reconcile(keys)
}

func (s *notesState) reconcile(keys []checklistKey) {
	scope := map[checklistKey]bool{}
	for _, key := range keys {
		scope[key] = true
	}
	if s.scope != nil && len(s.scope) == len(scope) {
		same := true
		for key := range scope {
			if !s.scope[key] {
				same = false
				break
			}
		}
		if same {
			return
		}
	}
	s.scope = scope
	s.retain()
	s.backgroundAt = nil
}

func (s *notesState) retain() {
	if s.scope == nil {
		return
	}
	for key, entry := range s.lists {
		if !s.scope[key] && !entry.writing && (s.read == nil || *s.read != key) && s.drafts[key] == nil {
			delete(s.lists, key)
		}
	}
}

func (s *notesState) rowLabel(target OpsTarget) (string, bool) {
	key, ok := checklistListKey(target)
	if !ok {
		return "", false
	}
	summary, ok := s.summary(key)
	if !ok || summary.counts == nil || summary.counts.todo == 0 {
		return "", false
	}
	if key.member == "" {
		return "○ " + itoa(summary.counts.todo) + " todo", true
	}
	return itoa(summary.counts.todo) + " todo", true
}

// offer is the read the conversation on screen needs now, if any: the
// first one, then one per notesFresh while it stays on screen (a failure
// waits notesRetry).
func (s *notesState) offer(shown *checklistKey, now time.Time) (notesTask, bool) {
	if shown == nil || !s.reading || s.read != nil {
		return notesTask{}, false
	}
	key := *shown
	var epoch uint64
	if entry := s.entry(key); entry != nil {
		if entry.writing {
			return notesTask{}, false
		}
		wait := notesFresh
		if entry.summary.unavailable != nil {
			wait = notesRetry
		}
		current := key.member == "" || entry.previewAt != nil
		at := entry.at
		if key.member != "" && entry.previewAt != nil {
			at = *entry.previewAt
		}
		if (current || entry.summary.unavailable != nil) && now.Sub(at) < wait {
			return notesTask{}, false
		}
		entry.at = now
		epoch = entry.epoch
	} else {
		s.newEntry(key, now)
	}
	s.read = &key
	task := notesTask{key: key, kind: notesCounts, epoch: epoch}
	if key.member != "" {
		task.kind, task.after = notesRead, s.lists[key].activity.cursor
	}
	return task, true
}

// offerBackground admits one due list's count read when no read is out.
func (s *notesState) offerBackground(shown *checklistKey, now time.Time) (notesTask, bool) {
	if !s.reading || s.read != nil || s.backgroundAt != nil && now.Before(*s.backgroundAt) || s.scope == nil {
		return notesTask{}, false
	}
	keys := make([]checklistKey, 0, len(s.scope))
	for key := range s.scope {
		if (shown == nil || key != *shown) && (s.entry(key) == nil || !s.entry(key).writing) {
			keys = append(keys, key)
		}
	}
	sortChecklistKeys(keys)
	var found *checklistKey
	var foundAt *time.Time
	for i := range keys {
		var at *time.Time
		if entry := s.entry(keys[i]); entry != nil {
			at = &entry.at
		}
		// The least recently read comes first; an unread list before any.
		if found == nil || at == nil && foundAt != nil || at != nil && foundAt != nil && at.Before(*foundAt) {
			found, foundAt = &keys[i], at
		}
	}
	if found == nil {
		next := now.Add(notesBackground)
		s.backgroundAt = &next
		return notesTask{}, false
	}
	if foundAt != nil && now.Sub(*foundAt) < notesBackground {
		next := foundAt.Add(notesBackground)
		s.backgroundAt = &next
		return notesTask{}, false
	}
	key := *found
	entry := s.entry(key)
	if entry == nil {
		entry = s.newEntry(key, now)
	}
	entry.at = now
	s.read = &key
	return notesTask{key: key, kind: notesCounts, epoch: entry.epoch}, true
}

func sortChecklistKeys(keys []checklistKey) {
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].room != keys[j].room {
			return keys[i].room < keys[j].room
		}
		// The room's own list sorts before its conversations.
		return keys[i].member < keys[j].member
	})
}

// startWrite is the write for the lane, or false while the list is unread
// or another write is on it.
func (s *notesState) startWrite(key checklistKey, write notesChange) (notesTask, bool) {
	entry := s.entry(key)
	if key.member == "" || entry == nil || entry.writing {
		return notesTask{}, false
	}
	entry.writing = true
	return notesTask{key: key, kind: notesWrite, write: write, epoch: entry.epoch}, true
}

func (s *notesState) finished(completed notesCompleted, now time.Time) *notesWritten {
	s.backgroundAt = nil
	written := s.adopt(completed, now)
	s.retain()
	return written
}

// observeRoom takes an admitted room-modal observation over any earlier
// quiet count read.
func (s *notesState) observeRoom(current ChecklistCurrent, now time.Time) {
	if current.Member != nil {
		return
	}
	key := checklistKey{room: string(current.Room.ID)}
	entry := s.entry(key)
	if entry == nil {
		entry = s.newEntry(key, now)
	}
	entry.epoch++
	entry.at = now
	counts := checklistCountsOf(current.Items)
	entry.summary = checklistSummary{counts: &counts}
	s.backgroundAt = nil
}

func (s *notesState) adopt(completed notesCompleted, now time.Time) *notesWritten {
	if completed.kind != notesWrite && s.read != nil && *s.read == completed.key {
		s.read = nil
	}
	entry := s.entry(completed.key)
	if entry == nil {
		return nil
	}
	switch completed.kind {
	case notesRead:
		entry.at = now
		entry.previewAt = &now
		if completed.epoch != entry.epoch {
			return nil
		}
		entry.activity.adopt(completed.activity)
		switch {
		case completed.preview != nil:
			counts := checklistCountsOf(completed.preview.Current.Items)
			entry.summary = checklistSummary{counts: &counts}
			entry.preview = completed.preview
		case entry.summary.pending:
			// A list already shown stays on a failed refresh; only a first
			// read reports it.
			entry.summary = checklistSummary{unavailable: completed.failure}
		}
		entry.activity.present(entry.preview)
	case notesCounts:
		entry.at = now
		if completed.epoch != entry.epoch {
			return nil
		}
		switch {
		case completed.failure == nil:
			counts := completed.counts
			entry.summary = checklistSummary{counts: &counts}
		case entry.summary.pending:
			entry.summary = checklistSummary{unavailable: completed.failure}
		}
	case notesWrite:
		entry.writing = false
		entry.epoch++
		draft := s.drafts[completed.key]
		if completed.refused == nil {
			entry.adoptCurrent(completed.applied.Current)
			entry.at, entry.previewAt = now, &now
			// A draft the write carried is sent.
			if draft != nil && draft.sent() {
				delete(s.drafts, completed.key)
			}
			return &notesWritten{key: completed.key, item: completed.applied.ItemID}
		}
		refused := completed.refused
		if refused.Current != nil {
			entry.adoptCurrent(*refused.Current)
		}
		// The draft stays, aimed at the item as it is now.
		if draft != nil && draft.sent() {
			draft.rejected(entry.preview)
		}
		// After a conflict or an unknown outcome the list is read again now.
		if refused.Code == ChecklistOutcomeUnknown || refused.Code == ChecklistConflict {
			entry.at = now.Add(-notesFresh)
		}
		return &notesWritten{key: completed.key, err: refused}
	}
	return nil
}

func (s *notesState) summary(key checklistKey) (checklistSummary, bool) {
	if entry := s.entry(key); entry != nil {
		return entry.summary, true
	}
	return checklistSummary{}, false
}

// preview is the last admitted list for this conversation.
func (s *notesState) preview(key checklistKey) *ChecklistPreview {
	if entry := s.entry(key); entry != nil {
		return entry.preview
	}
	return nil
}

func (s *notesState) activitySnapshot(key checklistKey) *notesActivity {
	if entry := s.entry(key); entry != nil {
		return entry.activity.snapshot
	}
	return nil
}

func (s *notesState) writing(key checklistKey) bool {
	entry := s.entry(key)
	return entry != nil && entry.writing
}

func (s *notesState) draft(key checklistKey) *notesDraft { return s.drafts[key] }

func (s *notesState) keep(key checklistKey, draft *notesDraft) {
	if s.drafts == nil {
		s.drafts = map[checklistKey]*notesDraft{}
	}
	s.drafts[key] = draft
}

func (s *notesState) dropDraft(key checklistKey) { delete(s.drafts, key) }

// The lane's side: one read, or one write at the revisions the rows were
// read at.

// notesChange is one change to a conversation list; each carries the
// revisions the board last read, so Core refuses it as a conflict when
// someone else changed the item or the list since.
type notesChange struct {
	kind      notesWriteKind
	item      ChecklistID
	revision  uint64
	inventory *uint64
	title     string
	body      *string
	reference *string
	order     []ChecklistID
}

type notesWriteKind uint8

const (
	notesAdd notesWriteKind = iota
	notesEdit
	notesDelete
	notesReorder
)

// notesJob runs a task on the lane and applies its answer.
func notesJob(task notesTask) LaneJob {
	return LaneJob{work: func(core *Core) func(*boardApp) {
		completed := completeNotes(core, task)
		return func(a *boardApp) { a.notesFinished(completed) }
	}}
}

func completeNotes(core *Core, task notesTask) notesCompleted {
	completed := notesCompleted{key: task.key, epoch: task.epoch, kind: task.kind}
	switch task.kind {
	case notesRead:
		service, err := notesReader(core, task.key)
		if err == nil {
			var preview ChecklistPreview
			if preview, err = service.Preview(); err == nil {
				completed.preview = &preview
			}
		}
		if err != nil {
			completed.failure = &err.Message
			service = nil
		}
		completed.activity = readNotesActivity(core, service, task.after)
	case notesCounts:
		service, err := notesReader(core, task.key)
		var preview ChecklistPreview
		if err == nil {
			preview, err = service.Preview()
		}
		if err != nil {
			completed.failure = &err.Message
		} else {
			completed.counts = checklistCountsOf(preview.Current.Items)
		}
	case notesWrite:
		applied, err := applyNotes(core, task.key, task.write)
		if err != nil {
			completed.refused = err
		} else {
			completed.applied = &applied
		}
	}
	return completed
}

// notesReader is a read admitted by the caller or Core's configured
// person, which creates nobody; with neither the list is unknown.
func notesReader(core *Core, key checklistKey) (*ChecklistService, *ChecklistError) {
	room, err := ParseChecklistID(key.room)
	if err != nil {
		return nil, err
	}
	var member *ChecklistID
	if key.member != "" {
		id, err := ParseChecklistID(key.member)
		if err != nil {
			return nil, err
		}
		member = &id
	}
	service, err := ReadingChecklistService(core, room, member)
	if err == nil && service == nil {
		err = noChecklistPerson()
	}
	return service, err
}

func applyNotes(core *Core, key checklistKey, write notesChange) (ChecklistApplied, *ChecklistError) {
	if key.member == "" {
		return ChecklistApplied{}, checklistInvalid("Room writes belong to Checklist.")
	}
	room, err := ParseChecklistID(key.room)
	if err != nil {
		return ChecklistApplied{}, err
	}
	member, err := ParseChecklistID(key.member)
	if err != nil {
		return ChecklistApplied{}, err
	}
	service, err := ConversationChecklistService(core, room, member)
	if err != nil {
		return ChecklistApplied{}, err
	}
	action := ChecklistAction{}
	switch write.kind {
	case notesAdd:
		id, failure := newV4()
		if failure != nil {
			return ChecklistApplied{}, checklistInvalid(failure.Error())
		}
		if action.ItemID, err = ParseChecklistID(id); err != nil {
			return ChecklistApplied{}, err
		}
		action.Kind = ActionCreate
		if write.inventory == nil {
			action.InventoryAbsent = true
		} else {
			action.InventoryRevision = *write.inventory
		}
		if action.Content, err = newItemContent(write.title, write.body, write.reference); err != nil {
			return ChecklistApplied{}, err
		}
	case notesEdit:
		title, reference := write.title, write.reference
		action.Kind, action.ItemID, action.Revision = ActionItem, write.item, write.revision
		action.Mutation = ChecklistMutation{Kind: MutationEdit, Edit: ChecklistEdit{Title: &title, Reference: &reference}}
	case notesDelete:
		action.Kind, action.ItemID, action.Revision = ActionItem, write.item, write.revision
		action.Mutation = ChecklistMutation{Kind: MutationDelete, InventoryRevision: *write.inventory}
		action.Mutation.Confirm.ItemID, action.Mutation.Confirm.ItemRevision = write.item, write.revision
	case notesReorder:
		action.Kind, action.InventoryRevision, action.Order = ActionReorder, *write.inventory, slices.Clone(write.order)
	}
	return service.Apply(&ChecklistRequest{RoomID: room, ChecklistID: ConversationChecklistID(room, member), Action: action})
}

// notesFinished adopts a lane answer and tells the list that asked how its
// write ended.
func (a *boardApp) notesFinished(completed notesCompleted) {
	written := a.notes.finished(completed, time.Now())
	if c := a.notesOverlay; written != nil && c != nil && c.key == written.key {
		c.written(&a.notes, *written)
	}
	if a.mentions.hash {
		a.updateMentions()
	}
}

// notesAskText asks a member to go over its conversation checklist.
const notesAskText = "Please review and update your checklist. You may complete any item, including those added by others, and add new items. In your reply, list what you changed."

// notesAsk follows one Ask to update: sending, waiting on the request, or
// answered at a time.
type notesAsk struct {
	sender    string
	request   string
	updatedMS *uint64
}

func (s *notesState) askFinished(recipient string, outcome *accepted, err *SquadError) {
	ask := s.asks[recipient]
	if ask == nil || ask.request != "" || ask.updatedMS != nil {
		return
	}
	delete(s.asks, recipient)
	if err == nil && outcome != nil && outcome.disposition != dispositionUncertain {
		s.asks[recipient] = &notesAsk{sender: ask.sender, request: outcome.request}
	}
}

func (s *notesState) awaitingAsk(sender, recipient string) bool {
	ask := s.asks[recipient]
	return ask != nil && ask.request != "" && ask.updatedMS == nil && ask.sender == sender
}

// observeAskFinals marks the ask answered once its request has a final.
func (s *notesState) observeAskFinals(sender, recipient string, replies []*Object) {
	if !s.awaitingAsk(sender, recipient) {
		return
	}
	request := s.asks[recipient].request
	for _, reply := range replies {
		recipientID, _ := Str(Path(reply, "recipientId"))
		requestID, _ := Str(Path(reply, "requestId"))
		_, answered := Str(Path(reply, "response"))
		if recipientID != recipient || requestID != request || !answered {
			continue
		}
		if at, ok := U64(Path(reply, "submittedAtMs")); ok {
			s.asks[recipient] = &notesAsk{sender: sender, updatedMS: &at}
		}
		return
	}
}

func (s *notesState) askCaption(recipient, name string, nowMS uint64, clock *frameClock) string {
	ask := s.asks[recipient]
	switch {
	case ask == nil:
		return "U  Ask " + name + " to update"
	case ask.updatedMS != nil:
		return "✓ updated " + clock.age(nowMS, *ask.updatedMS) + " ago"
	case ask.request != "":
		return "◆ asked · waiting"
	}
	return "Sending…"
}

// reconcileNotesScope follows membership publication, not a frame or a
// cursor turn.
func (a *boardApp) reconcileNotesScope() {
	snapshot := a.snapshot()
	if snapshot == nil {
		return
	}
	targets := make([]OpsTarget, 0, len(snapshot.Rows))
	for target := range snapshot.Rows {
		targets = append(targets, target)
	}
	a.notes.observeRoster(targets)
}

// notesShown is the list on screen: the framed member's (for its Checklist
// menu), the selected conversation's, or the selected squad's room list.
func (a *boardApp) notesShown() *checklistKey {
	if a.isFramed() {
		if key, ok := a.framedChecklistKey(); ok {
			return &key
		}
	}
	if key := a.conversationChecklistKey(); key != nil {
		return key
	}
	if a.snapshot() == nil || !a.selectionVisible() {
		return nil
	}
	if selected := a.workspace.Selected; selected != nil && selected.Kind == TargetSquad {
		return &checklistKey{room: selected.Room}
	}
	return nil
}

// notesReadJob is the shown list's read, else one due background read.
func (a *boardApp) notesReadJob(now time.Time) (LaneJob, bool) {
	shown := a.notesShown()
	task, ok := a.notes.offer(shown, now)
	if !ok {
		task, ok = a.notes.offerBackground(shown, now)
	}
	if !ok {
		return LaneJob{}, false
	}
	return notesJob(task), true
}
