package ops

import (
	"math"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Workspace snapshots window's jobs, input and results (board/recovery
// mod.rs, input.rs and load.rs). Input emits typed jobs; Core owns every
// effect, and the lane runs them.

type recoveryJobKind int

const (
	recoveryJobList recoveryJobKind = iota
	recoveryJobShow
	recoveryJobSave
	recoveryJobRemove
	recoveryJobRestore
	recoveryJobTeam
)

type recoveryJob struct {
	kind recoveryJobKind
	// Combined restore does not select an individual store.
	host       string
	plan       *teamPlan
	store      *recoveryStore
	name       *string
	digest     string
	layoutOnly bool
	fresh      bool
	members    []recoveryMember
}

func (j recoveryJob) restoreCommand() bool {
	return j.kind == recoveryJobRestore || j.kind == recoveryJobTeam
}

func (j recoveryJob) writes() bool {
	return j.kind == recoveryJobSave || j.kind == recoveryJobRemove || j.kind == recoveryJobRestore || j.plan != nil
}

func (j recoveryJob) argv() []string {
	if j.kind == recoveryJobTeam {
		argv := []string{"workspace", "restore"}
		if j.plan == nil {
			argv = append(argv, "--plan")
		} else {
			argv = append(argv, "--expect", j.plan.digest)
		}
		if j.host != "" {
			argv = append(argv, "--host", j.host)
		}
		return argv
	}
	argv := []string{"workspace", [...]string{"ls", "show", "save", "rm", "restore"}[j.kind]}
	if j.store != nil {
		if j.store.builtin {
			argv = append(argv, "--host", "pty")
		} else {
			argv = append(argv, "--socket", j.store.socket)
		}
	}
	if j.kind == recoveryJobRestore {
		argv = append(argv, "--expect", j.digest)
		if j.fresh {
			argv = append(argv, "--fresh")
		} else if j.layoutOnly {
			argv = append(argv, "--layout-only")
		}
	}
	if j.name != nil {
		argv = append(argv, *j.name)
	}
	return argv
}

type recoveryTask struct {
	dropped atomic.Bool
	serial  uint64
	job     recoveryJob
}

// recoveryOutcome is one finished job's decoded answer.
type recoveryOutcome struct {
	inventory *recoveryInventory
	preview   *recoveryPreview
	saved     *recoverySummary
	removed   bool
	restored  *recoveryRestore
	team      *teamPlan
}

func recoveryInvalid() *SquadError {
	return newError("SQUAD_WORKSPACE_INVALID", "Workspace returned an unsupported or inconsistent document.")
}

func uniqueRecoveryIDs(ids []string) bool {
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

// runRecoveryJob is load.rs execute.
func runRecoveryJob(core *Core, job recoveryJob) (*recoveryOutcome, *SquadError) {
	return runRecoveryWithin(core, job, coreTimeout)
}

func runRecoveryWithin(core *Core, job recoveryJob, within time.Duration) (*recoveryOutcome, *SquadError) {
	var value any
	success := true
	if job.restoreCommand() && job.writes() {
		// Only a submitted restore has no overall budget. Retain the board's
		// shutdown cancellation and byte limits even for a large team.
		document, ok, err := core.JSONFinished(job.argv(), math.MaxInt64)
		if err != nil {
			return nil, err
		}
		value, success = document, ok
	} else {
		document, err := core.JSONWithin(job.argv(), within)
		if err != nil {
			return nil, err
		}
		value = document
	}
	if failure, ok := Path(value, "error").(*Object); ok {
		code, okCode := Str(failure.Get("code"))
		message, okMessage := Str(failure.Get("message"))
		if !okCode || !okMessage {
			return nil, recoveryInvalid()
		}
		return nil, newError(code, message)
	}
	document, ok := value.(*Object)
	if !ok {
		return nil, recoveryInvalid()
	}
	version, _ := U64(document.Get("version"))
	if job.store != nil && job.store.builtin && (job.kind == recoveryJobShow || job.kind == recoveryJobRestore) {
		return builtinRecovery(document, job, success)
	}
	switch job.kind {
	case recoveryJobTeam:
		return decodeTeamPlan(document, job, success)
	case recoveryJobList:
		inventory := decodeRecoveryInventory(document)
		host, _ := Str(document.Get("host"))
		answered := host == "tmux" && inventory.socket != nil && *inventory.socket != "" && len(inventory.socketStores) == 0 ||
			host == "pty" && inventory.socket == nil
		ids := []string{}
		for _, entry := range inventory.snapshots {
			if !validDigest(entry.digest) || entry.name != nil && !validSnapshotName(*entry.name) ||
				entry.generation != nil && (entry.name != nil || !validDigest(strings.TrimPrefix(*entry.generation, "g:")) || !strings.HasPrefix(*entry.generation, "g:")) {
				return nil, recoveryInvalid()
			}
			ids = append(ids, entry.id())
		}
		if version != 1 || !answered || job.store != nil && *job.store != inventory.store() || len(inventory.socketStores) > 256 ||
			!uniqueRecoveryIDs(ids) || !uniqueRecoveryIDs(inventory.socketStores) {
			return nil, recoveryInvalid()
		}
		return &recoveryOutcome{inventory: &inventory}, nil
	case recoveryJobShow:
		preview := decodeRecoveryPreview(document)
		snapshot, _ := document.Get("snapshot").(*Object)
		inner := uint64(0)
		if snapshot != nil {
			inner, _ = U64(snapshot.Get("version"))
		}
		var sessions, panes, sessionPlans, panePlans []string
		for _, session := range preview.sessions {
			sessions = append(sessions, session.id)
		}
		for _, pane := range preview.panes {
			panes = append(panes, pane.id)
		}
		for _, plan := range preview.sessionPlans {
			sessionPlans = append(sessionPlans, plan.target)
			if !slices.Contains([]string{"create", "name_in_use", "skip_existing", "unknown"}, plan.action) {
				return nil, recoveryInvalid()
			}
		}
		for _, plan := range preview.panePlans {
			panePlans = append(panePlans, plan.target)
		}
		var windows []string
		for _, window := range preview.windows {
			windows = append(windows, window.id)
		}
		slices.Sort(sessions)
		slices.Sort(sessionPlans)
		slices.Sort(panes)
		slices.Sort(panePlans)
		if version != 1 || inner != 1 || !sameOptional(preview.name, job.name) || preview.socket != job.store.socket || !validDigest(preview.digest) ||
			len(sessions) > 1024 || len(windows) > 1024 || len(panes) > 1024 ||
			!uniqueRecoveryIDs(sessions) && len(sessions) > 0 || !uniqueRecoveryIDs(windows) && len(windows) > 0 || !uniqueRecoveryIDs(panes) && len(panes) > 0 ||
			!slices.Equal(sessions, sessionPlans) || !slices.Equal(panes, panePlans) {
			return nil, recoveryInvalid()
		}
		return &recoveryOutcome{preview: preview}, nil
	case recoveryJobSave:
		entry := recoverySummary{name: optionalString(document.Get("name")), digest: str(document, "digest"), capturedAtMs: jsonUint(document.Get("capturedAtMs"))}
		if version != 1 || !sameStore(document, job.store) || !sameOptional(entry.name, job.name) || !validDigest(entry.digest) {
			return nil, recoveryInvalid()
		}
		return &recoveryOutcome{saved: &entry}, nil
	case recoveryJobRemove:
		name, _ := Str(document.Get("name"))
		removed, _ := document.Get("removed").(bool)
		if version != 1 || !sameStore(document, job.store) || job.name == nil || name != *job.name || !removed {
			return nil, recoveryInvalid()
		}
		return &recoveryOutcome{removed: true}, nil
	}
	if !job.layoutOnly && document.Get("revival") == nil {
		return nil, recoveryInvalid()
	}
	restore := decodeRecoveryRestore(document)
	ids := func(mappings []recoveryMapping) []string {
		var out []string
		for _, mapping := range mappings {
			out = append(out, mapping.recorded)
		}
		return out
	}
	var sessions, revival []string
	for _, session := range restore.sessions {
		sessions = append(sessions, session.recorded)
	}
	for _, each := range restore.revival {
		revival = append(revival, each.recorded)
	}
	socket, _ := Str(document.Get("socket"))
	valid := func(list []string) bool { return len(list) == 0 || uniqueRecoveryIDs(list) }
	if version != 1 || socket != job.store.socket || !sameOptional(restore.name, job.name) || restore.digest != job.digest ||
		restore.layoutOnly != job.layoutOnly || restore.status != "completed" && restore.status != "partial" ||
		success != (restore.status == "completed") || restore.status == "completed" && len(restore.failures) > 0 ||
		!valid(sessions) || !valid(ids(restore.windows)) || !valid(ids(restore.panes)) || !valid(revival) {
		return nil, recoveryInvalid()
	}
	return &recoveryOutcome{restored: restore}, nil
}

func sameOptional(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

// sameStore: a save or remove answer names the store it was asked about.
func sameStore(document *Object, store *recoveryStore) bool {
	if store.builtin {
		host, _ := Str(document.Get("host"))
		return host == "pty" && !document.Has("socket")
	}
	socket, _ := Str(document.Get("socket"))
	return socket == store.socket
}

func (c *recoveryController) issue(job recoveryJob) *recoveryTask {
	c.serial++
	task := &recoveryTask{serial: c.serial, job: job}
	c.task, c.failure = task, nil
	c.pending = [...]string{"read", "read", "save", "remove", "restore", "read"}[job.kind]
	if job.plan != nil {
		c.pending = "restore"
	}
	c.invalidate()
	return task
}

// read keeps one active read and the latest requested one, never a queue.
func (c *recoveryController) read(job recoveryJob) *recoveryTask {
	if c.task != nil {
		c.requestedRead = &job
		return nil
	}
	return c.issue(job)
}

func (c *recoveryController) refresh() *recoveryTask {
	c.confirmation, c.preview, c.screen = false, nil, recoveryList
	return c.read(recoveryJob{kind: recoveryJobList, store: c.store})
}

func (c *recoveryController) invalidate() {
	c.readable = false
	if c.team != nil {
		c.team.hits = tui.DialogHits{}
	}
}

// listed takes an inventory read and selects the kept or first snapshot.
func (c *recoveryController) listed(inventory recoveryInventory) *recoveryTask {
	store := inventory.store()
	c.store, c.socketStores, c.entries = &store, inventory.socketStores, inventory.snapshots
	var id *string
	if c.selected != nil {
		for _, entry := range c.entries {
			if entry.id() == *c.selected {
				id = c.selected
			}
		}
	}
	if id == nil && len(c.entries) > 0 {
		id = ptr(c.entries[0].id())
	}
	if id != nil {
		c.list.reconcile(c.listRows())
		c.list.list.Select(*id)
		return c.selectSnapshot(*id)
	}
	c.selected = nil
	c.notice = "No snapshots here. Choose Restore team to check all hosts."
	if len(c.socketStores) > 0 {
		c.notice += " For individual tmux snapshots, run tmt workspace ls --socket " + ShellWord(c.socketStores[0]) + "."
	}
	c.list.reconcile(c.listRows())
	c.list.list.Select("team")
	return nil
}

// selectSnapshot selects a snapshot and reads its preview.
func (c *recoveryController) selectSnapshot(id string) *recoveryTask {
	c.confirmation, c.preview, c.selected = false, nil, &id
	entry := c.selectedEntry()
	if entry == nil || c.store == nil {
		return nil
	}
	if c.task == nil {
		// The read is asked for at once; its answer arrives through loaded.
		c.pending = "read"
	}
	return c.read(recoveryJob{kind: recoveryJobShow, store: c.store, name: entry.selector()})
}

// shown takes a preview read.
func (c *recoveryController) shown(preview *recoveryPreview) {
	c.pending, c.task = "", nil
	for index := range c.entries {
		if sameOptional(c.entries[index].selector(), preview.name) {
			c.entries[index].digest, c.entries[index].capturedAtMs = preview.digest, preview.capturedAtMs
		}
	}
	c.details, c.detailPage, c.preview = recoveryTopology(preview), 0, preview
	if preview.members != nil {
		c.details = memberDetails(preview.members, c.fresh)
	}
}

// stepList moves the list selection to the next snapshot below.
func (c *recoveryController) stepList() *recoveryTask {
	if c.selected == nil {
		return nil
	}
	for index, entry := range c.entries {
		if entry.id() == *c.selected && index+1 < len(c.entries) {
			next := c.entries[index+1].id()
			c.list.list.Select(next)
			return c.selectSnapshot(next)
		}
	}
	return nil
}

// selection is what Review would restore, while the preview still
// describes the selected entry.
func (c *recoveryController) selection() *recoveryJob {
	entry := c.selectedEntry()
	if c.preview == nil || entry == nil || !sameOptional(entry.selector(), c.preview.name) {
		return nil
	}
	store := recoveryStore{socket: c.preview.socket, builtin: c.preview.members != nil}
	if c.store == nil || *c.store != store || c.preview.digest != entry.digest {
		return nil
	}
	return &recoveryJob{kind: recoveryJobRestore, store: &store, name: c.preview.name,
		digest: c.preview.digest, layoutOnly: !store.builtin && c.layoutOnly, fresh: store.builtin && c.fresh, members: c.preview.members}
}

// close hides the window; open shows it again where it was.
func (c *recoveryController) close() {
	c.active, c.confirmation, c.requestedRead = false, false, nil
	c.invalidate()
}

func (c *recoveryController) open() *recoveryTask {
	c.active = true
	if c.team != nil {
		if c.task == nil && c.team.stage != teamResults && c.team.plan == nil && c.team.readError == "" {
			return c.read(recoveryJob{kind: recoveryJobTeam, host: c.team.host})
		}
		return nil
	}
	// A report survives closing its view. Reopening never replays the write.
	if c.restored != nil || c.unknown != nil {
		c.screen, c.detailPage, c.formFocus = recoveryResults, 0, true
		if c.restored != nil {
			c.details = recoveryResultNotes(c.restored)
		}
		c.invalidate()
		return nil
	}
	if c.task != nil && c.task.job.writes() {
		return nil
	}
	switch c.screen {
	case recoveryConfirm:
		c.screen = recoveryPreviewScreen
	case recoveryDelete:
		c.screen = recoveryList
	}
	if c.screen != recoveryList && len(c.entries) > 0 {
		c.reopened = c.screen == recoverySave && c.name.String() != ""
		c.invalidate()
		return nil
	}
	return c.refresh()
}

func (c *recoveryController) cancelConfirm() {
	c.confirmation = false
	if c.screen == recoveryConfirm {
		c.screen = recoveryPreviewScreen
	} else if c.screen == recoveryDelete {
		c.screen = recoveryList
	}
	c.invalidate()
}

// loaded applies a finished task; a stale task is ignored.
func (c *recoveryController) loaded(task *recoveryTask, outcome *recoveryOutcome, err *SquadError) *recoveryTask {
	if c.task != task {
		return nil
	}
	c.task, c.pending = nil, ""
	if !c.active && c.team == nil && !task.job.writes() {
		c.requestedRead = nil
		c.invalidate()
		return nil
	}
	if next := c.requestedRead; next != nil {
		c.requestedRead = nil
		return c.issue(*next)
	}
	c.confirmation, c.failure = false, nil
	c.invalidate()
	switch {
	case task.job.kind == recoveryJobTeam:
		return c.teamLoaded(task.job, outcome, err)
	case err != nil && task.job.kind == recoveryJobRestore:
		guarded := err.Code == "WORKSPACE_SNAPSHOT_CHANGED" || err.Code == "WORKSPACE_SNAPSHOT_NOT_FOUND"
		c.preview, c.details, c.detailPage = nil, nil, 0
		if guarded {
			c.notice = "○ Not applied: " + err.Message + ". Review a fresh preview before restoring."
			c.screen = recoveryList
		} else {
			c.screen, c.restored, c.formFocus = recoveryResults, nil, true
			target := "the original socket and live resources"
			if task.job.store.builtin {
				target = "the built-in members"
			}
			text := err.Code + ": " + err.Message + ". Inspect " + target + " before deciding any further action; no automatic retry."
			c.unknown = &text
		}
		// One fresh read after a restore failure.
		var next *recoveryTask
		if c.active {
			next = c.issue(recoveryJob{kind: recoveryJobShow, store: task.job.store, name: task.job.name})
		}
		c.failure = err
		return next
	case err != nil:
		if task.job.kind == recoveryJobShow {
			c.preview = nil
			if c.screen != recoveryResults {
				c.screen = recoveryList
			}
		}
		c.failure = err
	case outcome.inventory != nil:
		return c.listed(*outcome.inventory)
	case outcome.preview != nil:
		c.shown(outcome.preview)
	case outcome.saved != nil:
		c.notice = "Saved " + outcome.saved.label() + " from the published capture; capture time is unchanged."
		c.selected = ptr(outcome.saved.id())
		return c.refresh()
	case outcome.removed:
		c.notice = "Named snapshot deleted. Latest and live resources are unchanged."
		c.selected = nil
		return c.refresh()
	case outcome.restored != nil:
		c.screen, c.details, c.detailPage, c.formFocus = recoveryResults, recoveryResultNotes(outcome.restored), 0, true
		c.restored, c.preview, c.unknown = outcome.restored, nil, nil
		if outcome.restored.members != nil {
			c.notice = "Running members were left alone. Nothing is retried automatically."
		} else {
			c.notice = "Created resources remain. Startup requested is not conversation confirmed; nothing is rolled back or retried."
		}
	}
	return nil
}

func (c *recoveryController) choose(id string) *recoveryTask {
	if id != "close" && c.task != nil && c.task.job.writes() {
		return nil
	}
	defer c.invalidate()
	switch {
	case id == "team" && c.screen == recoveryList && c.team == nil:
		c.team = &teamRestore{}
		return c.read(recoveryJob{kind: recoveryJobTeam})
	case id == "close":
		c.close()
	case id == "refresh":
		return c.refresh()
	case id == "cancel" && (c.screen == recoveryConfirm || c.screen == recoveryDelete):
		c.cancelConfirm()
	case id == "back" || id == "cancel":
		c.confirmation, c.reopened, c.screen = false, false, recoveryList
	case id == "discard" && c.screen == recoverySave:
		c.reopened, c.screen, c.name = false, recoveryList, tui.Editor{}
		c.form = newPickerState(nil)
	case id == "details" && c.preview != nil:
		c.screen, c.formFocus = recoveryPreviewScreen, true
	case id == "previous-details" || id == "next-details":
		pages := max((len(c.details)+recoveryPageSize-1)/recoveryPageSize, 1)
		if id == "previous-details" {
			c.detailPage = max(c.detailPage-1, 0)
		} else {
			c.detailPage = min(c.detailPage+1, pages-1)
		}
		c.panel, c.formFocus = newPickerState(nil), true
	case id == "mode":
		c.confirmation = false
		if c.preview != nil && c.preview.members != nil {
			c.fresh = !c.fresh
			c.details = memberDetails(c.preview.members, c.fresh)
		} else {
			c.layoutOnly = !c.layoutOnly
		}
	case id == "review" && c.task == nil:
		if c.confirmation = c.selection() != nil; c.confirmation {
			c.screen, c.panel = recoveryConfirm, newPickerState(nil)
		}
	case id == "confirm" && c.screen == recoveryConfirm && c.task == nil && c.readable:
		if selection := c.selection(); c.confirmation && selection != nil {
			c.confirmation = false
			c.screen, c.restored, c.details, c.detailPage, c.formFocus, c.unknown = recoveryResults, nil, nil, 0, true, nil
			return c.issue(*selection)
		}
	case id == "confirm" && c.screen == recoveryConfirm:
		c.notice = "Resize or scroll back until the complete target, mode and both Cancel/Confirm choices are visible."
	case id == "save" && c.store != nil && c.hasLatest():
		c.screen, c.formFocus, c.reopened, c.name = recoverySave, true, false, tui.Editor{}
		c.form = newPickerState(nil)
	case id == "save-confirm" && c.screen == recoverySave && c.task == nil:
		name := c.name.String()
		if !validSnapshotName(name) {
			c.notice = "Use 1–64 lowercase letters, digits, _ or -, starting with a letter or digit; latest is reserved."
		} else if c.store != nil {
			return c.issue(recoveryJob{kind: recoveryJobSave, store: c.store, name: &name})
		}
	case id == "delete":
		if entry := c.selectedEntry(); entry != nil && entry.name != nil {
			c.screen, c.panel = recoveryDelete, newPickerState(nil)
		}
	case id == "delete-confirm" && c.screen == recoveryDelete && c.task == nil && c.readable:
		if entry := c.selectedEntry(); entry != nil && entry.name != nil && c.store != nil {
			return c.issue(recoveryJob{kind: recoveryJobRemove, store: c.store, name: entry.name})
		}
	case strings.HasPrefix(id, "snapshot:"):
		if c.selected == nil || *c.selected != id {
			return c.selectSnapshot(id)
		}
		if c.preview != nil {
			c.screen, c.formFocus = recoveryPreviewScreen, true
		}
	}
	return nil
}

// input is input.rs Controller::input.
func (c *recoveryController) input(event tui.Event, now uint64) *recoveryTask {
	if !c.active {
		return nil
	}
	if c.team != nil {
		return c.teamInput(event, now)
	}
	writing := c.task != nil && c.task.job.writes()
	if event.Kind == tui.EventKey {
		key := event.Key
		if key.Kind != tui.KeyPress {
			return nil
		}
		// Esc hides the window; a confirm is its own layer and returns first.
		if key.Code.Kind == tui.KeyEsc {
			if (c.screen == recoveryConfirm || c.screen == recoveryDelete) && !writing {
				c.cancelConfirm()
			} else {
				c.close()
			}
			return nil
		}
		if writing {
			return nil
		}
		if (c.screen == recoveryPreviewScreen || c.screen == recoveryResults || c.screen == recoverySave) && key.Modifiers == tui.KeyModNone {
			var first string
			for _, row := range c.rows(now) {
				if !row.disabled {
					first = row.id
					break
				}
			}
			panel := c.panel
			if c.screen == recoverySave {
				panel = c.form
			}
			scroll := &panel.list.Scroll
			selected, _ := panel.list.Selected()
			toActions := c.formFocus && key.Code.Kind == tui.KeyDown && (c.screen == recoverySave || scroll.Offset() >= scroll.Limit())
			toReading := !c.formFocus && key.Code.Kind == tui.KeyUp && first != "" && selected == first
			if toActions || toReading {
				c.formFocus = toReading
				c.invalidate()
				return nil
			}
		}
		if key.Code == tui.CharKey('r') && key.Modifiers == tui.KeyModControl {
			return c.refresh()
		}
		// The name field takes typing until ↓ reaches the actions.
		if c.screen == recoverySave && c.formFocus {
			if key.Code.Kind == tui.KeyEnter {
				return c.choose("save-confirm")
			}
			c.name.Key(key, 64, 64)
			c.invalidate()
			return nil
		}
	}
	if event.Kind == tui.EventPaste && c.screen == recoverySave && c.formFocus && !writing {
		c.name.Insert(pastedLine(event.Paste), 64)
		return nil
	}
	if (c.screen == recoveryPreviewScreen || c.screen == recoveryResults) && c.formFocus &&
		!(event.Kind == tui.EventMouse && event.Mouse.Kind != tui.MouseScrollUp && event.Mouse.Kind != tui.MouseScrollDown) {
		if c.panel.list.Scroll.Input(event) {
			return nil
		}
	}
	rows := c.rows(now)
	state := c.panel
	switch c.screen {
	case recoveryList:
		state = c.list
	case recoverySave:
		state = c.form
	}
	var listRows []tui.ListRow
	for _, row := range rows {
		listRows = append(listRows, tui.ListRow{ID: row.id, Disabled: row.disabled})
	}
	state.reconcile(listRows)
	// A press on a painted, enabled row activates it, even when selected.
	clicked := ""
	if event.Kind == tui.EventMouse && left(event.Mouse, tui.MouseDown) && state.frame != nil && state.frame.List != nil {
		frame := state.frame.List
		at := tui.Position{X: event.Mouse.Column, Y: event.Mouse.Row}
		if frame.Offset == state.list.Scroll.Offset() && frame.Viewport.Contains(at) {
			for index := len(frame.Geometry) - 1; index >= 0; index-- {
				if hit := frame.Geometry[index]; hit.Visible.Contains(at) {
					for _, row := range rows {
						if row.id == hit.ID && !row.disabled {
							clicked = row.id
						}
					}
					break
				}
			}
		}
	}
	input := state.input(event)
	if clicked != "" {
		if c.screen == recoveryList && strings.HasPrefix(clicked, "snapshot:") {
			return c.selectSnapshot(clicked)
		}
		return c.choose(clicked)
	}
	if input == nil || input.Kind != tui.PickerInputEvent {
		return nil
	}
	switch input.Event.Kind {
	case tui.PickerChanged:
		if c.screen == recoveryList && strings.HasPrefix(input.Event.Value, "snapshot:") {
			return c.selectSnapshot(input.Event.Value)
		}
	case tui.PickerConfirm:
		return c.choose(input.Event.Value)
	case tui.PickerCancel:
		if c.screen == recoveryList {
			c.close()
			return nil
		}
		return c.choose("cancel")
	}
	return nil
}

// openRecovery shows the Workspace snapshots window.
func (a *boardApp) openRecovery() {
	if a.input != nil || a.searching || a.overlayOpen() && (a.recovery == nil || !a.recovery.active) {
		a.say("Open snapshots after closing the current input or overlay.")
		return
	}
	a.menu = nil
	// The controller is never replaced while the board lives: its store and
	// submitted results survive closing the window.
	if a.recovery == nil {
		a.recovery = newRecoveryController(a.zone())
	}
	a.recoveryRun(a.recovery.open())
}

func (a *boardApp) recoveryEvent(event tui.Event) {
	a.recoveryRun(a.recovery.input(event, a.nowMS))
}

// recoveryRun hands a task to the lane; its result comes back to loaded.
func (a *boardApp) recoveryRun(task *recoveryTask) {
	if task == nil {
		return
	}
	a.jobs = append(a.jobs, LaneJob{aside: task.job.restoreCommand(), work: func(core *Core) func(a *boardApp) {
		if !task.job.writes() {
			stop := core.stop
			core = core.Cancellable(func() bool { return task.dropped.Load() || stop != nil && stop() })
		}
		outcome, err := runRecoveryJob(core, task.job)
		return func(a *boardApp) {
			if a.recovery != nil {
				a.recoveryRun(a.recovery.loaded(task, outcome, err))
			}
		}
	}})
}
