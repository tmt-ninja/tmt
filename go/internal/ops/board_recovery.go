package ops

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Workspace snapshots window (board/recovery): the inventory, a
// snapshot's preview, save and delete, the restore review and its result.
// Core alone owns recovery: reads, saves and restores join with the input
// port's lane, which hands their outcomes here.

type recoveryScreen int

const (
	recoveryList recoveryScreen = iota
	recoveryPreviewScreen
	recoveryConfirm
	recoverySave
	recoveryDelete
	recoveryResults
)

const (
	recoveryFile     = "ops.recovery.xml"
	recoveryMarkup   = `<tmt-view version="1"><tmt-modal id="recovery" title="Workspace snapshots" placement="center" class="w-120 h-38"><tmt-scroll id="body"><tmt-repeat each="$.notes" as="note"><tmt-text id-bind="note.id" bind="note.text" wrap="true"/></tmt-repeat><tmt-list id="choices" bind="$.rows" empty=""><tmt-row class="flex-row gap-1"><tmt-text bind="row.cursor" class="w-1 shrink-0"/><tmt-text bind="row.label" wrap="true"/></tmt-row></tmt-list></tmt-scroll><tmt-text slot="query" bind="$.query" token="accent" wrap="true"/><tmt-text slot="status" bind="$.status" token="waiting" wrap="true"/><tmt-text slot="footer" bind="$.footer" token="muted" wrap="true"/></tmt-modal></tmt-view>`
	recoveryPageSize = 150
)

var recoveryTemplates = sync.OnceValue(func() [3]*tui.SurfaceTemplate[struct{}] {
	schema := func() tui.Schema { return pickerSchema([]string{"cursor", "label"}, nil) }
	return [3]*tui.SurfaceTemplate[struct{}]{
		compilePicker(recoveryFile, recoveryMarkup, schema()),
		compilePicker(recoveryFile, strings.Replace(recoveryMarkup, " h-38", "", 1), schema()),
		compilePicker(recoveryFile, strings.Replace(strings.Replace(recoveryMarkup, " h-38", "", 1), `placement="center"`, `placement="body"`, 1), schema()),
	}
})

type recoveryRow struct {
	id, label string
	disabled  bool
}

type recoveryController struct {
	team         *teamRestore
	active       bool
	zone         *time.Location
	screen       recoveryScreen
	store        *recoveryStore
	socketStores []string
	entries      []recoverySummary
	selected     *string
	preview      *recoveryPreview
	layoutOnly   bool
	fresh        bool
	confirmation bool
	// pending names a running Core job: "read", "save", "remove" or "restore".
	pending    string
	restored   *recoveryRestore
	details    []string
	detailPage int
	failure    *SquadError
	unknown    *string
	notice     string
	formFocus  bool
	reopened   bool
	name       tui.Editor
	// serial numbers issued tasks; task is the one running and
	// requestedRead the latest read asked for behind it.
	serial        uint64
	task          *recoveryTask
	requestedRead *recoveryJob
	// readable: the review's target, mode and both choices were painted whole.
	readable bool
	list     *pickerState
	panel    *pickerState
	form     *pickerState
}

func newRecoveryController(zone *time.Location) *recoveryController {
	return &recoveryController{active: true, zone: zone, layoutOnly: true, formFocus: true,
		list: newPickerState(nil), panel: newPickerState(nil), form: newPickerState(nil)}
}

func (c *recoveryController) writing() bool {
	return c.pending == "save" || c.pending == "remove" || c.pending == "restore"
}

func (c *recoveryController) selectedEntry() *recoverySummary {
	for index := range c.entries {
		if c.selected != nil && c.entries[index].id() == *c.selected {
			return &c.entries[index]
		}
	}
	return nil
}

func (c *recoveryController) hasLatest() bool {
	for _, entry := range c.entries {
		if entry.name == nil {
			return true
		}
	}
	return false
}

func (c *recoveryController) named() int {
	count := 0
	for _, entry := range c.entries {
		if entry.name != nil {
			count++
		}
	}
	return count
}

func recoverySafe(text string) string {
	var b strings.Builder
	for _, r := range text {
		if r == 0x61c || r == 0x180e || r == 0x200b || r >= 0x200e && r <= 0x200f || r >= 0x202a && r <= 0x202e ||
			r >= 0x2060 && r <= 0x2064 || r >= 0x2066 && r <= 0x206f || r == 0xfeff || r >= 0xfff9 && r <= 0xfffb {
			fmt.Fprintf(&b, "\\u{%x}", r)
			continue
		}
		b.WriteRune(r)
	}
	return sanitize(clistyle.Escape(b.String()))
}

func (c *recoveryController) captured(ms uint64) string {
	return time.UnixMilli(int64(ms)).In(c.zone).Format("2006-01-02 15:04:05 MST")
}

func recoveryMode(layoutOnly bool) string {
	if layoutOnly {
		return "Layout only — windows and shells; no agents or commands"
	}
	return "Full — layout, resume agents and rerun recorded tmt commands"
}

func (c *recoveryController) captureLabel(entry recoverySummary) string {
	if entry.name != nil {
		return *entry.name
	}
	for _, other := range c.entries {
		if other.name == nil {
			a, b := other.selector(), entry.selector()
			if a == nil && b == nil || a != nil && b != nil && *a == *b {
				return "Latest"
			}
			break
		}
	}
	return "Auto"
}

func (c *recoveryController) rows(now uint64) []recoveryRow {
	busy := c.writing()
	var rows []recoveryRow
	switch c.screen {
	case recoveryList:
		rows = append(rows, recoveryRow{"team", "Restore team…", false})
		for _, entry := range c.entries {
			label := ""
			if entry.name != nil {
				label = entry.label() + " · " + c.captured(entry.capturedAtMs) + " · immutable saved"
			} else {
				clock := time.UnixMilli(int64(entry.capturedAtMs)).In(c.zone).Format("15:04")
				label = c.captureLabel(entry) + " · " + clock + " · " + requestAge(now, entry.capturedAtMs) + " ago"
			}
			rows = append(rows, recoveryRow{entry.id(), label, false})
		}
		selected := c.selectedEntry()
		rows = append(rows,
			recoveryRow{"details", "Open selected preview", c.preview == nil},
			recoveryRow{"save", "Save latest capture", !c.hasLatest() || c.named() >= 16},
			recoveryRow{"delete", "Delete named snapshot…", selected == nil || selected.name == nil},
			recoveryRow{"refresh", "Refresh inventory", false},
			recoveryRow{"close", "Close", false})
	case recoveryPreviewScreen:
		rows = []recoveryRow{{"mode", "Restore mode: " + c.restoreMode(), false},
			{"review", "Review restore…", c.preview == nil || c.pending != ""}}
	case recoveryConfirm:
		rows = []recoveryRow{{"cancel", "Cancel", false}, {"confirm", "Restore", c.pending != ""}}
	case recoverySave:
		rows = []recoveryRow{{"back", "Back", false}}
		if c.reopened {
			rows = append(rows, recoveryRow{"discard", "Discard", false})
		}
		rows = append(rows, recoveryRow{"save-confirm", "Save latest capture", busy})
	case recoveryDelete:
		rows = []recoveryRow{{"cancel", "Cancel", false}, {"delete-confirm", "Delete snapshot", busy}}
	case recoveryResults:
		rows = []recoveryRow{{"back", "Back", busy}, {"close", "Close (retains this result)", false}}
	}
	if (c.screen == recoveryPreviewScreen || c.screen == recoveryResults) && len(c.details) > recoveryPageSize {
		rows = append([]recoveryRow{{"previous-details", "Previous detail page", c.detailPage == 0},
			{"next-details", "Next detail page", (c.detailPage+1)*recoveryPageSize >= len(c.details)}}, rows...)
	}
	// Back leads every inner screen's actions.
	at := -1
	for index, row := range rows {
		if row.id == "back" {
			at = index
		}
	}
	if at >= 0 {
		back := rows[at]
		rows = append([]recoveryRow{back}, append(rows[:at:at], rows[at+1:]...)...)
	} else if c.screen == recoveryPreviewScreen {
		rows = append([]recoveryRow{{"back", "Back", false}}, rows...)
	}
	if busy {
		closing := false
		for _, row := range rows {
			closing = closing || row.id == "close"
		}
		if !closing {
			rows = append(rows, recoveryRow{"close", "Close (submitted work continues)", false})
		}
		for index := range rows {
			rows[index].disabled = rows[index].id != "close"
		}
	}
	return rows
}

func (c *recoveryController) listRows() []tui.ListRow {
	var rows []tui.ListRow
	for _, row := range c.rows(0) {
		rows = append(rows, tui.ListRow{ID: row.id, Disabled: row.disabled})
	}
	return rows
}

func (c *recoveryController) detailNotes() []string {
	start := min(c.detailPage*recoveryPageSize, len(c.details))
	return c.details[start:min(start+recoveryPageSize, len(c.details))]
}

func (c *recoveryController) notes() []string {
	notes := []string{"Save which agents run where, and bring them back after a restart."}
	if c.store != nil {
		if c.store.builtin {
			notes = append(notes, "Built-in host members: restore starts each one again through tmt resume in its recorded folder.")
		} else {
			notes = append(notes, "Original tmux socket: "+recoverySafe(c.store.socket))
		}
	}
	selectedLabel := func() string {
		if entry := c.selectedEntry(); entry != nil {
			return c.captureLabel(*entry)
		}
		return "Latest"
	}
	switch c.screen {
	case recoveryList:
		if c.named() >= 16 {
			notes = append(notes, "16 named snapshots retained; explicitly delete a named save before saving another.")
		}
		if c.preview != nil {
			notes = append(notes, "Selected "+selectedLabel()+" · captured "+c.captured(c.preview.capturedAtMs), c.preview.countsFor(c.fresh))
		}
	case recoverySave:
		notes = append(notes, "Save latest capture — keeps the latest automatic snapshot under a name; it does not take a new capture.")
		for _, entry := range c.entries {
			if entry.name == nil {
				notes = append(notes, "Capture time retained: "+c.captured(entry.capturedAtMs))
				break
			}
		}
		notes = append(notes, "Name: 1–64 lowercase letters, digits, _ or -; latest is reserved.")
	case recoveryDelete:
		if entry := c.selectedEntry(); entry != nil {
			notes = append(notes, "Delete named snapshot "+entry.label()+" (captured "+c.captured(entry.capturedAtMs)+")?")
		}
		notes = append(notes, "This removes the named save only. It does not remove Latest or any live resource.")
	case recoveryPreviewScreen, recoveryConfirm:
		if p := c.preview; p != nil {
			notes = append(notes, "Snapshot: "+selectedLabel()+" · captured "+c.captured(p.capturedAtMs), "Digest: "+p.digest, "Mode: "+c.restoreMode(), p.countsFor(c.fresh))
			if p.members != nil {
				notes = append(notes, "Core starts members one at a time through tmt resume. Running members are left alone. Each start has 20 seconds, with 2 minutes total. Check the results for retry commands.")
			} else {
				candidates := 0
				for _, pane := range p.panePlans {
					if pane.action == "resumable" || pane.action == "relaunch_command" {
						candidates++
					}
				}
				start := "Full-mode pane candidates: " + strconv.Itoa(candidates) + "; existing-session skips and live rechecks still apply."
				if c.layoutOnly {
					start = "No agents or commands will start (layout only)."
				}
				notes = append(notes, start, "Restores only into the original tmux server. Existing sessions are skipped; nothing is overwritten, retried or rolled back. Live changes can still change what happens.")
			}
			if c.screen == recoveryPreviewScreen {
				notes = append(notes, c.detailNotes()...)
			} else {
				notes = append(notes, "Confirm restores exactly the snapshot shown. If it has changed, the restore is refused.")
			}
		}
	case recoveryResults:
		if p := c.preview; p != nil {
			notes = append(notes, "Showing "+p.countsFor(c.fresh)+" as it is now (digest "+p.digest+"). The earlier restore result is unchanged.")
		}
		if r := c.restored; r != nil {
			mode := recoveryMode(r.layoutOnly)
			if r.members != nil {
				mode = memberMode(r.fresh)
			}
			notes = append(notes, "Restore "+r.status+" · "+mode+" · digest "+r.digest)
			notes = append(notes, c.detailNotes()...)
		}
		if c.unknown != nil {
			notes = append(notes, clistyle.MarkWarning.Symbol()+" Unknown · "+recoverySafe(*c.unknown))
		}
		notes = append(notes, "Started means the agent was asked to start; check it before relying on it. Items marked Action needed say what to do. Nothing is retried automatically.")
	}
	if (c.screen == recoveryPreviewScreen || c.screen == recoveryResults) && len(c.details) > recoveryPageSize {
		pages := (len(c.details) + recoveryPageSize - 1) / recoveryPageSize
		page := "Detail page " + strconv.Itoa(c.detailPage+1) + " of " + strconv.Itoa(pages) + " — all recorded items are available through Previous/Next detail page."
		notes = append(notes[:1], append([]string{page}, notes[1:]...)...)
	}
	return notes
}

func recoveryNoteID(text string) string {
	sum := sha256.Sum256([]byte(text))
	return "context:" + hex.EncodeToString(sum[:])
}

func (a *boardApp) renderRecovery(buffer *tui.Buffer, body tui.Rect) {
	c := a.recovery
	if c == nil || !c.active {
		return
	}
	if c.team != nil {
		a.renderTeamRestore(buffer, body, c)
		return
	}
	review := c.screen == recoveryConfirm || c.screen == recoveryDelete
	short := review && body.Height < 10
	templates := recoveryTemplates()
	template := templates[0]
	switch {
	case short:
		template = templates[2]
	case review:
		template = templates[1]
	}
	rows := c.rows(a.nowMS)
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
	// The name field holds focus until ↓ reaches the actions.
	state.listFocus = !(c.screen == recoverySave && c.formFocus)
	selected, ok := state.list.Selected()
	var values []any
	for _, row := range rows {
		cursor := ""
		if ok && state.listFocus && selected == row.id {
			cursor = "›"
		}
		values = append(values, map[string]any{"id": row.id, "disabled": row.disabled, "label": row.label, "cursor": cursor})
	}
	notes := c.notes()
	var noteValues []any
	for _, text := range notes {
		noteValues = append(noteValues, map[string]any{"id": recoveryNoteID(text), "text": text})
	}
	status := recoverySafe(c.notice)
	switch {
	case c.pending == "restore":
		status = "Restoring… submitted once; closing will retain the result."
	case c.pending == "save":
		status = "Saving published capture…"
	case c.pending == "remove":
		status = "Deleting named snapshot…"
	case c.pending != "":
		status = "Reading workspace…"
	case c.failure != nil:
		message := recoverySafe(c.failure.Code) + ": " + recoverySafe(c.failure.Message)
		if c.failure.Code == "WORKSPACE_HOST_UNSUPPORTED" || c.failure.Code == "WORKSPACE_SELECTION_REQUIRED" {
			message = "This host has no local snapshot list. Choose Restore team to check all hosts."
		}
		status = message + " · " + recoverySafe(c.notice)
	}
	query := ""
	switch {
	case c.screen == recoverySave:
		query = "Name: " + recoverySafe(c.name.String())
	case short && c.screen == recoveryDelete:
		name := "Latest"
		if entry := c.selectedEntry(); entry != nil && entry.name != nil {
			name = *entry.name
		}
		query = "Delete snapshot: " + recoverySafe(name)
	case short:
		name := "Latest"
		if c.preview != nil && c.preview.name != nil {
			name = *c.preview.name
		}
		query = "Restore snapshot: " + recoverySafe(name)
	}
	reading := (c.screen == recoveryPreviewScreen || c.screen == recoveryResults) && c.formFocus
	var footer string
	switch {
	case c.screen == recoverySave && c.formFocus:
		footer = "type/paste · ↓ actions · Enter selects · Esc close"
	case c.screen == recoverySave:
		footer = "↑↓ actions · Enter selects · ↑ at the top: name · Esc close"
	case reading:
		footer = "↑↓ / PgUp/PgDn read · ↓ at the end: actions · Esc close"
	case c.screen == recoveryPreviewScreen || c.screen == recoveryResults:
		footer = "↑↓ actions · Enter selects · ↑ at the top: read · Esc close"
	default:
		footer = "↑↓ / PgUp/PgDn select · Enter opens/selects · Ctrl-R refresh · Esc close"
	}
	if review {
		placement, area := tui.PlacementCenter, body
		if short {
			placement, area = tui.PlacementBody, buffer.Area
		}
		width := tui.Modal{Placement: placement}.Areas(area, [2]uint16{120, 38}, true, false).Footer.Width
		footer = tui.Footer([]tui.KeyHint{{Key: "Esc", Description: "cancel"}, {Key: "Enter", Description: "select"},
			{Key: "↑↓", Description: "select"}, {Key: "Ctrl-R", Description: "refresh"}}, width, " · ")
	}
	value := map[string]any{"rows": values, "notes": noteValues, "query": query, "status": status, "footer": footer}
	switch {
	case short:
		body = buffer.Area
	case review:
		height := min(body.Height, 48)
		body = tui.NewRect(body.X, body.Y+(body.Height-height)/2, body.Width, height)
	}
	state.render(recoveryFile, template, value, buffer, a.look, body)
	c.readable = review && c.reviewReadable(state, notes)
}

func (c *recoveryController) reviewReadable(state *pickerState, notes []string) bool {
	confirm := "confirm"
	if c.screen == recoveryDelete {
		confirm = "delete-confirm"
	}
	return state.reviewReadable(notes, func(_ int, text string) string { return recoveryNoteID(text) }, confirm)
}

func recoveryStatus(value string) string {
	switch value {
	case "created", "merged", "started", "relaunched":
		return clistyle.MarkDone.Symbol() + " Applied"
	case "needs_you":
		return "◆ Action needed"
	case "failed":
		return clistyle.MarkFailed.Symbol() + " Failed"
	case "skip_existing", "skipped", "shell":
		return clistyle.MarkOffline.Symbol() + " Not applied"
	}
	return clistyle.MarkWarning.Symbol() + " Unknown"
}

func recoverySessionAction(action string) string {
	switch action {
	case "create":
		return "Create session"
	case "name_in_use":
		return "Name in use: restore adds to or beside it"
	case "skip_existing":
		return "Skip existing session"
	}
	return "Unknown live state"
}

// recoveryMemberAction is what a restore does for a built-in member now.
func recoveryMemberAction(action string) string {
	switch action {
	case "resumable":
		return clistyle.MarkResumable.Symbol() + " Will resume"
	case "live":
		return clistyle.MarkRunning.Symbol() + " Running: left alone"
	case "ended":
		return clistyle.MarkOffline.Symbol() + " Ended: not restored"
	case "no_remembered_session":
		return "◆ Action needed: no remembered conversation"
	case "stale_requires_retry":
		return "◆ Action needed: stale conversation"
	case "identity_missing":
		return "◆ Action needed: original identity missing"
	case "folder_missing":
		return "◆ Action needed: folder missing"
	}
	return clistyle.MarkWarning.Symbol() + " Unknown"
}

func recoveryPaneAction(action string) string {
	switch action {
	case "shell":
		return "Shell"
	case "relaunch_command":
		return "Recorded command eligible"
	case "resumable":
		return "Remembered session eligible"
	case "identity_missing":
		return "◆ Action needed: original identity missing"
	case "no_remembered_session":
		return "◆ Action needed: no remembered session"
	case "stale_requires_retry":
		return "◆ Action needed: stale remembered session; no automatic retry"
	case "floating":
		return "Floating pane: not restored"
	}
	return "Unknown"
}

// recoveryTopology is a preview's sessions, windows and panes as notes.
func recoveryTopology(p *recoveryPreview) []string {
	var notes []string
	for _, session := range p.sessions {
		action := "unknown"
		for _, plan := range p.sessionPlans {
			if plan.target == session.id {
				action = plan.action
				break
			}
		}
		notes = append(notes, "Session "+recoverySafe(session.name)+" ("+recoverySafe(session.id)+") · "+recoverySessionAction(action))
		for _, link := range session.windows {
			active := ""
			if link.active {
				active = " · active"
			}
			notes = append(notes, "  session "+recoverySafe(session.id)+" window link "+strconv.FormatUint(link.index, 10)+" → "+recoverySafe(link.window)+active)
		}
	}
	for _, w := range p.windows {
		notes = append(notes, fmt.Sprintf("Window %s (%s) · %d×%d · active pane %s", recoverySafe(w.name), recoverySafe(w.id), w.width, w.height, recoverySafe(w.activePane)),
			"  window "+recoverySafe(w.id)+" layout: "+recoverySafe(w.layout)+" · visible layout: "+recoverySafe(w.visibleLayout))
	}
	for _, pane := range p.panes {
		var plan *recoveryPlan
		for index := range p.panePlans {
			if p.panePlans[index].target == pane.id {
				plan = &p.panePlans[index]
				break
			}
		}
		action := "unknown"
		if plan != nil {
			action = plan.action
		}
		id := recoverySafe(pane.id)
		notes = append(notes, fmt.Sprintf("Pane %s · window %s index %d · %d×%d at %d,%d · full-mode action: %s", id, recoverySafe(pane.window), pane.index, pane.width, pane.height, pane.left, pane.top, recoveryPaneAction(action)),
			"  pane "+id+" cwd: "+recoverySafe(pane.cwd))
		if i := pane.identity; i != nil {
			notes = append(notes, "  pane "+id+" recorded identity: "+recoverySafe(i.name)+" · "+recoverySafe(i.id)+" · "+recoverySafe(i.lifetime))
		}
		if plan != nil && plan.identity != nil {
			i := plan.identity
			notes = append(notes, "  pane "+id+" current identity: "+recoverySafe(i.name)+" · "+recoverySafe(i.id)+" · "+recoverySafe(i.lifetime))
		}
		if pane.argv != nil {
			// JSON keeps each argument's boundary; this is display, never executable text.
			encoded, _ := json.Marshal(pane.argv)
			notes = append(notes, "  pane "+id+" recorded TMT argv: "+recoverySafe(string(encoded)))
		}
	}
	return notes
}

// recoveryResultNotes is a restore result as notes.
func recoveryResultNotes(r *recoveryRestore) []string {
	var notes []string
	text := func(value *string, none string) string {
		if value == nil {
			return none
		}
		return recoverySafe(*value)
	}
	for _, m := range r.members {
		notes = append(notes, recoveryStatus(m.status)+" · member "+recoverySafe(m.name)+": "+recoverySafe(m.message))
		if m.retry != nil {
			notes = append(notes, "  retry: "+recoverySafe(*m.retry))
		}
		if m.tail != nil {
			notes = append(notes, "  output: "+recoverySafe(*m.tail))
		}
	}
	for _, s := range r.sessions {
		line := recoveryStatus(s.action) + " · session " + recoverySafe(s.name) + " (" + recoverySafe(s.recorded) + ") · " + text(s.native, "no native ID")
		if s.restoredAs != nil {
			line += " · restored as " + recoverySafe(*s.restoredAs)
		}
		if s.retainedBootstrap != nil {
			line += " · bootstrap retained: " + recoverySafe(*s.retainedBootstrap)
		}
		notes = append(notes, line)
	}
	for _, group := range []struct {
		kind     string
		mappings []recoveryMapping
	}{{"window", r.windows}, {"pane", r.panes}} {
		for _, m := range group.mappings {
			notes = append(notes, clistyle.MarkDone.Symbol()+" Applied · "+group.kind+" "+recoverySafe(m.recorded)+" → "+recoverySafe(m.native))
		}
	}
	for _, p := range r.revival {
		line := recoveryStatus(p.status) + " · revival " + recoverySafe(p.recorded)
		if p.native != nil {
			line += " → " + recoverySafe(*p.native)
		}
		if p.name != nil {
			line += " (" + recoverySafe(*p.name) + ")"
		}
		message := p.message
		if p.status == "needs_you" {
			if rest, ok := strings.CutPrefix(message, "needs you "); ok {
				message = rest
			} else if rest, ok := strings.CutPrefix(message, "Needs you "); ok {
				message = rest
			}
		}
		notes = append(notes, line+": "+recoverySafe(message))
	}
	counts := map[string]int{}
	for _, failure := range r.failures {
		counts[failure]++
	}
	keys := make([]string, 0, len(counts))
	for failure := range counts {
		keys = append(keys, failure)
	}
	sort.Strings(keys)
	for _, failure := range keys {
		notes = append(notes, fmt.Sprintf("%s Unknown · %s (%d occurrences)", clistyle.MarkWarning.Symbol(), recoverySafe(failure), counts[failure]))
	}
	return notes
}

func memberMode(fresh bool) string {
	if fresh {
		return "New conversation — start each eligible member fresh"
	}
	return "Resume — continue each member's remembered conversation"
}

func (c *recoveryController) restoreMode() string {
	if c.preview != nil && c.preview.members != nil {
		return memberMode(c.fresh)
	}
	return recoveryMode(c.layoutOnly)
}

func (m recoveryMember) startsFresh(fresh bool) bool {
	return fresh && (m.action == "resumable" || m.action == "no_remembered_session" || m.action == "stale_requires_retry")
}

func (p *recoveryPreview) countsFor(fresh bool) string {
	if p.members == nil {
		return p.counts()
	}
	start, live, need := 0, 0, 0
	for _, m := range p.members {
		switch {
		case m.startsFresh(fresh) || m.action == "resumable":
			start++
		case m.action == "live":
			live++
		case m.action != "ended":
			need++
		}
	}
	verb := "resume"
	if fresh {
		verb = "start fresh"
	}
	return fmt.Sprintf("%d members · %d to %s · %d running · %d need you", len(p.members), start, verb, live, need)
}

func memberDetails(members []recoveryMember, fresh bool) []string {
	notes := make([]string, 0, len(members))
	for _, m := range members {
		folder := "folder unknown"
		if m.cwd != nil {
			folder = recoverySafe(*m.cwd)
		}
		action := recoveryMemberAction(m.action)
		if m.startsFresh(fresh) {
			action = "Will start a new conversation"
		}
		notes = append(notes, "Member "+recoverySafe(m.name)+" · "+action+" · "+folder)
	}
	return notes
}
