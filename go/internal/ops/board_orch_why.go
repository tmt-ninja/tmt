package ops

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Why dialog (orchestration/why.rs): Core's recorded decisions for a
// member, newest first. Rows come from Core's why items and their sources;
// nothing is inferred locally.

const (
	whyFile = "orchestration.why.xml"
	// whyCovers is what Core's journal holds for a member when the page
	// names no producers: its Digest claims and settlements.
	whyCovers = "claims and settlements"
)

// whyCoverage is the footer's short words for what Core records.
func whyCoverage(producers []string) string {
	has := func(names ...string) bool {
		return slices.ContainsFunc(producers, func(p string) bool { return slices.Contains(names, p) })
	}
	var words []string
	for _, entry := range []struct {
		on   bool
		word string
	}{{has("digest_claim"), "claims"}, {has("digest_settlement"), "settlements"}, {has("route_restricted", "route_grant"), "routes"},
		{has("talk_limit", "talk_resumed", "talk_hold_expired"), "talk limits"}} {
		if entry.on {
			words = append(words, entry.word)
		}
	}
	switch len(words) {
	case 0:
		return ""
	case 1:
		return words[0]
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

type orchWhy struct {
	// identityID is the member whose decisions are read.
	identityID, name string
	// route is (sender, recipient) names when opened on a matrix cell.
	route *[2]string
	// other is the member a switches to: [id, name].
	other       *[2]string
	items       []any
	nextBefore  *uint64
	retentionMS *uint64
	producers   []string
	producersOK bool
	loading     bool
	failure     *string
	view        *pickerState
	template    *notesTemplate
}

func newOrchWhy(id, name string, route, other *[2]string) *orchWhy {
	return &orchWhy{identityID: id, name: name, route: route, other: other, loading: true, view: newPickerState(nil)}
}

// page takes one page: the first replaces, a later one appends.
func (w *orchWhy) page(before *uint64, page any) {
	items, _ := Arr(Path(page, "items"))
	if before != nil {
		w.items = append(w.items, items...)
	} else {
		w.items = items
	}
	w.nextBefore, w.retentionMS = nil, nil
	if n, ok := U64(Path(page, "nextBefore")); ok {
		w.nextBefore = &n
	}
	if n, ok := U64(Path(page, "coverage", "retentionMs")); ok {
		w.retentionMS = &n
	}
	w.producers, w.producersOK = orchStrings(Path(page, "coverage", "producers"))
	w.loading, w.failure = false, nil
}

func (w *orchWhy) fail(reason string) {
	w.loading, w.failure = false, &reason
}

// switchMember is a: read the cell's other member instead.
func (w *orchWhy) switchMember() bool {
	if w.other == nil {
		return false
	}
	current := [2]string{w.identityID, w.name}
	w.identityID, w.name = w.other[0], w.other[1]
	w.other = &current
	w.items, w.nextBefore, w.loading, w.failure = nil, nil, true, nil
	return true
}

func (w *orchWhy) onRecipient() bool { return w.route != nil && w.route[1] == w.name }

func (w *orchWhy) title() string {
	if w.onRecipient() {
		return "Why · " + w.route[0] + " → " + w.route[1] + " · " + w.route[1] + "'s receiving"
	}
	return "Why · " + w.name
}

// whyKept is " in the last N days" (or hours) for Core's retention.
func whyKept(ms uint64) string {
	const hour = uint64(3_600_000)
	const day = 24 * hour
	switch days, hours := ms/day, ms/hour; {
	case days == 1 && ms%day == 0:
		return " in the last day"
	case days > 0 && ms%day == 0:
		return fmt.Sprintf(" in the last %d days", days)
	case hours == 1:
		return " in the last hour"
	case hours == 0:
		return ""
	default:
		return fmt.Sprintf(" in the last %d hours", hours)
	}
}

// rows is each decision as pieces with their roles.
func (w *orchWhy) rows(snapshot *orchSnapshot, inner int) []any {
	row := func(id, at, result string, role clistyle.Role, to, reason, source string) any {
		return surfaceValue("id", id, "time", at, "result", result, "role", role.String(), "to", to, "reason", reason, "source", source)
	}
	note := func(id, text string, role clistyle.Role) any { return row(id, " ", text, role, "", "", "") }
	if w.failure != nil {
		return []any{note("failed", "✕ Could not read decisions · "+*w.failure, clistyle.RoleBlocked), note("retry", "ctrl-r retries", clistyle.RoleMuted)}
	}
	name := func(id string) string {
		if snapshot != nil {
			for _, member := range snapshot.document.members {
				if member.identityID == id {
					return member.name
				}
			}
		}
		return "a former member"
	}
	var zone *time.Location
	if snapshot != nil {
		zone, _ = time.LoadLocation(snapshot.document.timeZone)
	}
	day := func(ms uint64) (time.Time, bool) {
		if zone == nil {
			return time.Time{}, false
		}
		return time.UnixMilli(int64(ms)).In(zone), true
	}
	var selectedDay *time.Time
	if snapshot != nil {
		if at, ok := day(snapshot.document.atMS); ok {
			selectedDay = &at
		}
	}
	clock := func(ms uint64) string {
		at, ok := day(ms)
		if !ok {
			return "--:--"
		}
		if selectedDay != nil && at.Year() == selectedDay.Year() && at.YearDay() == selectedDay.YearDay() {
			return at.Format("15:04")
		}
		return at.Format("Mon 15:04")
	}
	plan := func(source any) string {
		switch kind, _ := Str(Path(source, "kind")); kind {
		case "plan":
			id, _ := Str(Path(source, "planId"))
			planName := id
			if snapshot != nil {
				planName = snapshot.document.planName(id)
			}
			start, ok1 := U64(Path(source, "slot", "startMs"))
			end, ok2 := U64(Path(source, "slot", "endMs"))
			if ok1 && ok2 {
				hm := func(ms uint64) string {
					if at, ok := day(ms); ok {
						return at.Format("15:04")
					}
					return ""
				}
				return fmt.Sprintf("← %s (%s–%s)", planName, hm(start), hm(end))
			}
			return "← " + planName
		case "focus":
			return "← Personal focus"
		case "member":
			return "← Member setting"
		}
		return "← Base"
	}
	recorded := func(item any) uint64 {
		at, _ := U64(Path(item, "recordedAtMs"))
		return at
	}
	timeW := 5
	if len(w.items) > 0 {
		timeW = 0
		for _, item := range w.items {
			timeW = max(timeW, clistyle.DisplayWidth(clock(recorded(item))))
		}
	}
	fit := func(text string, width int) string {
		return strings.TrimRight(clistyle.Fit(text, width, clistyle.AlignLeft, clistyle.TruncateEnd), " ")
	}
	var rows []any
	for _, item := range w.items {
		outcome, ok := Str(Path(item, "outcome"))
		if !ok {
			outcome = "?"
		}
		mark, role := "·", clistyle.RoleText
		switch outcome {
		case "allowed", "sent", "completed":
			mark, role = "✓", clistyle.RoleWorking
		case "held", "uncertain":
			mark, role = "◆", clistyle.RoleWaiting
		case "failed":
			mark, role = "✕", clistyle.RoleBlocked
		}
		to := ""
		if recipient, ok := Str(Path(item, "recipientId")); ok && recipient != w.identityID {
			to = name(recipient) + " "
		}
		var sources []string
		entries, _ := Arr(Path(item, "sources"))
		for _, entry := range entries {
			if text := plan(Path(entry, "source")); !slices.Contains(sources, text) {
				sources = append(sources, text)
			}
		}
		at := " " + padRight(clock(recorded(item)), timeW) + "  "
		result := mark + " " + padRight(outcome, 10) + " "
		code, ok := Str(Path(item, "reason"))
		if !ok {
			code = "?"
		}
		// Core's reason codes read as words.
		reason := strings.ReplaceAll(code, "_", " ") + " "
		source := strings.Join(sources, " ")
		// The source yields first, then the reason.
		left := max(inner-(clistyle.DisplayWidth(at)+clistyle.DisplayWidth(result)+clistyle.DisplayWidth(to)), 0)
		switch {
		case clistyle.DisplayWidth(reason)+clistyle.DisplayWidth(source) <= left:
		case clistyle.DisplayWidth(reason) < left:
			source = fit(source, left-clistyle.DisplayWidth(reason))
		default:
			reason, source = fit(reason, left), ""
		}
		id := Path(item, "id")
		rows = append(rows, row("d"+Encode(id), at, result, role, to, reason, source))
	}
	if len(rows) == 0 && !w.loading {
		kept := ""
		if w.retentionMS != nil {
			kept = whyKept(*w.retentionMS)
		}
		return []any{note("empty", "No recorded decision for "+w.name+kept, clistyle.RoleMuted)}
	}
	if len(rows) == 0 {
		return []any{note("loading", "◌ Reading decisions…", clistyle.RoleMuted)}
	}
	return rows
}

func padRight(text string, width int) string {
	return text + strings.Repeat(" ", max(width-clistyle.DisplayWidth(text), 0))
}

// footer is the keys and what the list holds; the parenthetical goes
// first when the footer would wrap past two lines.
func (w *orchWhy) footer(shown, inner int) string {
	all := ""
	if w.other != nil {
		if w.onRecipient() {
			all = " · a " + w.other[1] + "'s decisions"
		} else {
			all = " · a " + w.other[1] + "'s receiving"
		}
	}
	more := ""
	if w.nextBefore != nil {
		more = " · ↓ reads more"
	}
	covers := whyCovers
	if w.producersOK {
		if words := whyCoverage(w.producers); words != "" {
			covers = words
		}
	}
	plural := "s"
	if shown == 1 {
		plural = ""
	}
	line := func(covers string) string {
		return fmt.Sprintf("↑↓ scroll%s · Esc close · %d recorded decision%s, newest first%s%s", all, shown, plural, covers, more)
	}
	full := line(" (" + covers + ")")
	if (len([]rune(full))+max(inner, 1)-1)/max(inner, 1) > 2 {
		return line("")
	}
	return full
}

func (w *orchWhy) atEnd() bool {
	scroll := &w.view.list.Scroll
	return scroll.Offset()+int(scroll.Viewport().Height) >= scroll.Content()
}

func (a *boardApp) renderOrchWhy(buffer *tui.Buffer, body tui.Rect) {
	w := a.orch.why
	if w == nil {
		return
	}
	width := min(body.Width, 92)
	rows := w.rows(a.orch.snapshot(), int(satSub16(width, 4)))
	shown := 0
	for _, row := range rows {
		if id, _ := row.(map[string]any)["id"].(string); strings.HasPrefix(id, "d") {
			shown++
		}
	}
	inner := max(int(satSub16(width, 4)), 1)
	footer := w.footer(shown, inner)
	footerLines := (len([]rune(footer)) + inner - 1) / inner
	height := max(min(body.Height, uint16(len(rows)+3+footerLines)), 5)
	title := w.title()
	key := fmt.Sprintf("%s\x00%dx%d", title, width, height)
	if w.template == nil || w.template.key != key {
		escaped := strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;", ">", "&gt;").Replace(title)
		markup := fmt.Sprintf(`<tmt-view version="1"><tmt-modal id="orchestration-why" title="%s" placement="center" class="w-%d h-%d"><tmt-scroll id="orchestration-why-body"><tmt-repeat each="$.rows" as="row"><tmt-row id-bind="row.id" class="w-full h-1"><tmt-text bind="row.time" token="muted" class="shrink-0"/><tmt-text bind="row.result" token-bind="row.role" class="shrink-0"/><tmt-text bind="row.to" token="text" class="shrink-0"/><tmt-text bind="row.reason" token="text" class="shrink-0"/><tmt-text bind="row.source" token="muted" class="shrink-0"/></tmt-row></tmt-repeat></tmt-scroll><tmt-text slot="footer" token="muted" bind="$.footer" wrap="true"/></tmt-modal></tmt-view>`, escaped, width, height)
		row := tui.ObjectSchema(map[string]tui.Schema{"id": tui.StableIDSchema(), "time": tui.ScalarSchema(), "result": tui.ScalarSchema(),
			"role": tui.ScalarSchema(), "to": tui.ScalarSchema(), "reason": tui.ScalarSchema(), "source": tui.ScalarSchema()})
		schema := tui.ObjectSchema(map[string]tui.Schema{"rows": tui.CollectionSchema(row), "footer": tui.ScalarSchema()})
		w.template = &notesTemplate{key, compilePicker(whyFile, markup, schema)}
	}
	w.view.renderModal(whyFile, w.template.template, surfaceValue("rows", rows, "footer", footer), buffer, a.look, body)
}

// openOrchWhy is w: the selected member's decisions; on a matrix cell,
// the recipient's first, and a reads the sender's.
func (a *boardApp) openOrchWhy() {
	state := &a.orch
	snapshot := state.snapshot()
	if snapshot == nil {
		return
	}
	find := func(id *string) *orchMember {
		for i := range snapshot.document.members {
			if id != nil && snapshot.document.members[i].identityID == *id {
				return &snapshot.document.members[i]
			}
		}
		return nil
	}
	who, target := find(state.selected), find(state.target)
	cell := state.section == sectionMatrix
	if !cell && a.selectedMember() != nil {
		who, target = a.orchSelectedMember(snapshot), nil
	}
	if cell {
		from, to := a.matrixSelected()
		if from == nil {
			return
		}
		switch state.matrix.header {
		case matrixHeaderRecipient:
			who, target = to, nil
		case matrixHeaderSender:
			who, target = from, nil
		default:
			who, target = from, to
		}
	}
	if who == nil {
		return
	}
	if cell && target != nil && target.identityID != who.identityID {
		state.why = newOrchWhy(target.identityID, target.name, &[2]string{who.name, target.name}, &[2]string{who.identityID, who.name})
	} else {
		state.why = newOrchWhy(who.identityID, who.name, nil, nil)
	}
	a.readOrchWhy(nil)
}

// readOrchWhy reads one page of the dialog's member.
func (a *boardApp) readOrchWhy(before *uint64) {
	w := a.orch.why
	identity := w.identityID
	a.submit("", func(core *Core) func(*boardApp) {
		input := Obj("view", "why", "subject", Obj("kind", "identity", "id", identity), "limit", Num(100))
		if before != nil {
			input.Set("before", Num(*before))
		}
		page, err := core.API("orchestration.read", input)
		return func(a *boardApp) { a.orchWhyRead(identity, before, page, err) }
	})
}

// orchWhyRead takes a page; one for a closed or moved-on dialog is dropped.
func (a *boardApp) orchWhyRead(identity string, before *uint64, page any, err *SquadError) {
	w := a.orch.why
	if w == nil || w.identityID != identity {
		return
	}
	if err != nil {
		w.fail(err.Message)
	} else {
		w.page(before, page)
	}
}

// orchWhyEvent: Esc or q closes; a switches members; ctrl-r reads again;
// other input scrolls, and ↓ at the end reads one more page.
func (a *boardApp) orchWhyEvent(event tui.Event) bool {
	w := a.orch.why
	if w == nil {
		return false
	}
	if event.Kind == tui.EventKey {
		key := event.Key
		switch {
		case key.Code.Kind == tui.KeyEsc || key.Code == tui.CharKey('q'):
			a.orch.why = nil
			return true
		case key.Code == tui.CharKey('a') && key.Modifiers == 0:
			if w.switchMember() {
				w.view = newPickerState(nil)
				a.readOrchWhy(nil)
			}
			return true
		case key.Code == tui.CharKey('r') && key.Modifiers.Contains(tui.KeyModControl):
			w.loading, w.failure = true, nil
			a.readOrchWhy(nil)
			return true
		}
	}
	wasEnd := w.atEnd()
	if w.view.list.Scroll.Viewport().Height > 0 {
		w.view.list.Scroll.Input(event)
	}
	down := event.Kind == tui.EventKey && event.Key.Code.Kind == tui.KeyDown || event.Kind == tui.EventMouse && event.Mouse.Kind == tui.MouseScrollDown
	if wasEnd && down && !w.loading && w.failure == nil && w.nextBefore != nil {
		w.loading = true
		a.readOrchWhy(w.nextBefore)
	}
	return true
}
