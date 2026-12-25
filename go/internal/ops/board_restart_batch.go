package ops

import (
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Restart agents: several members of one squad with one change, on the
// layout of Resume offline members. It closes when it is confirmed; each
// member's row then shows its own restart.

type restartMember struct {
	id, name, tool, model, effort string
	state                         tui.Line
	on                            bool
	// inTurn: the restart waits for the member's turn to end.
	inTurn bool
	// refusal is why the member cannot restart from here.
	refusal string
}

type restartBatch struct {
	target        OpsTarget
	squad         string
	rows          []restartMember
	loaded        *launchLoaded
	model, effort string
	fresh         bool
	dialog        tui.DialogState
	hits          tui.DialogHits
	scroll        tui.ScrollState
	notice        string
}

const (
	batchModel = iota
	batchEffort
	batchContext
	batchFields
)

var batchLabels = [batchFields]string{"Model", "Effort", "Context"}

func (a *boardApp) openRestartBatch(target OpsTarget) {
	snapshot := a.snapshot()
	if snapshot == nil || target.Kind != TargetSquad {
		return
	}
	batch := &restartBatch{target: target}
	for index := range snapshot.Roster.Squads {
		squad := &snapshot.Roster.Squads[index]
		if squad.RoomID != target.Room {
			continue
		}
		batch.squad = squad.Name
		for _, id := range squad.Members {
			agent, ok := a.references.agents[id]
			if !ok {
				continue
			}
			row := restartMember{id: id, name: agent.name, tool: agent.lastTool(), state: a.memberState(memberTarget(&target.Room, id), 12),
				inTurn: inTurn(agent.parameters)}
			row.model, _ = Str(Path(agent.parameters, "resume", "model"))
			switch o := readMemberOperation(agent.parameters); {
			case row.tool == "" || row.tool == plainTool:
				row.refusal = "no agent to restart"
			case readMemberConflict(agent.parameters) != nil:
				row.refusal = "needs you in pane " + readMemberConflict(agent.parameters).pane
			case o != nil && !slices.Contains([]string{"done", "failed", "waiting"}, o.state):
				row.refusal = "already restarting"
			}
			row.on = row.refusal == ""
			batch.rows = append(batch.rows, row)
		}
	}
	if len(batch.rows) == 0 {
		a.say("This squad has no agents to restart.")
		return
	}
	batch.dialog = tui.NewDialogState(make([]tui.FieldKind, batchFields), batch.buttons())
	batch.dialog.Focus = tui.Focus{Kind: tui.FocusField, Index: batchFields}
	a.restartBatch = batch
	ids := make([]string, len(batch.rows))
	for index, row := range batch.rows {
		if row.refusal == "" {
			ids[index] = row.id
		}
	}
	a.submit("Reading the agents' settings…", func(core *Core) func(a *boardApp) {
		loaded, err := readLaunch(core)
		efforts := make([]string, len(ids))
		for index, id := range ids {
			if id == "" || err != nil {
				continue
			}
			if preset, _ := readLaunchPreset(core, id); preset != nil && preset.effort != nil {
				efforts[index] = *preset.effort
			}
		}
		return func(a *boardApp) {
			if a.restartBatch != batch {
				return
			}
			if err != nil {
				batch.notice = err.Message
				return
			}
			batch.loaded = loaded
			for index := range batch.rows {
				batch.rows[index].effort = efforts[index]
			}
		}
	})
}

func (b *restartBatch) chosen() []restartMember {
	var rows []restartMember
	for _, row := range b.rows {
		if row.on {
			rows = append(rows, row)
		}
	}
	return rows
}

// waits says which of the chosen members do not restart at once.
func (b *restartBatch) waits() string {
	count := 0
	for _, row := range b.chosen() {
		if row.inTurn {
			count++
		}
	}
	switch count {
	case 0:
		return ""
	case 1:
		return "1 working agent restarts when its turn ends."
	}
	return strconv.Itoa(count) + " working agents restart when their turns end."
}

// tools are the chosen members' different tools.
func (b *restartBatch) tools() []string {
	var tools []string
	for _, row := range b.chosen() {
		if !slices.Contains(tools, row.tool) {
			tools = append(tools, row.tool)
		}
	}
	slices.Sort(tools)
	return tools
}

// choices are the values every chosen member's tool takes; the first keeps
// each member's own.
func (b *restartBatch) choices(field int) []string {
	tools := b.tools()
	if b.loaded == nil || len(tools) == 0 || field == batchModel && len(tools) > 1 {
		return []string{""}
	}
	offered := func(tool string) []string {
		if field == batchModel {
			return b.loaded.choices[tool].models
		}
		return b.loaded.choices[tool].efforts
	}
	values := []string{""}
	for _, value := range offered(tools[0]) {
		if !slices.ContainsFunc(tools[1:], func(tool string) bool { return !slices.Contains(offered(tool), value) }) {
			values = append(values, value)
		}
	}
	return values
}

func (b *restartBatch) value(field int) string {
	switch {
	case field == batchContext && b.fresh:
		return "new conversations, from handoff notes"
	case field == batchContext:
		return "continue each conversation"
	case field == batchModel && b.model != "":
		return b.model
	case field == batchEffort && b.effort != "":
		return b.effort
	case field == batchModel && len(b.tools()) > 1:
		return "keep current · " + strings.Join(b.tools(), " and ") + " use different models"
	}
	return "keep current"
}

func (b *restartBatch) cycle(field int, back bool) {
	if field == batchContext {
		b.fresh = !b.fresh
		return
	}
	held := &b.model
	if field == batchEffort {
		held = &b.effort
	}
	choices := b.choices(field)
	step := 1
	if back {
		step = len(choices) - 1
	}
	*held = choices[(max(slices.Index(choices, *held), 0)+step)%len(choices)]
}

func (b *restartBatch) toggle(index int) {
	if index < 0 || index >= len(b.rows) || b.rows[index].refusal != "" {
		return
	}
	b.rows[index].on = !b.rows[index].on
	// A value the new set does not share goes back to keep current.
	if !slices.Contains(b.choices(batchModel), b.model) {
		b.model = ""
	}
	if !slices.Contains(b.choices(batchEffort), b.effort) {
		b.effort = ""
	}
}

func (b *restartBatch) buttons() []tui.Button {
	count := len(b.chosen())
	return []tui.Button{tui.PrimaryButton("Restart " + strconv.Itoa(count)).WithEnabled(count > 0), tui.SecondaryButton("Cancel")}
}

func (b *restartBatch) kinds() []tui.FieldKind {
	kinds := make([]tui.FieldKind, batchFields+len(b.rows))
	for index := range kinds {
		kinds[index] = tui.FieldChoice
	}
	return kinds
}

func (a *boardApp) restartBatchKey(key tui.KeyEvent) {
	b := a.restartBatch
	prior := b.dialog.Focus
	onField := prior.Kind == tui.FocusField
	entering, space := key.Code.Kind == tui.KeyEnter, key.Code == tui.CharKey(' ')
	switch key.Code {
	case tui.CharKey('j'):
		key = plainKey(tui.KeyCode{Kind: tui.KeyDown})
	case tui.CharKey('k'):
		key = plainKey(tui.KeyCode{Kind: tui.KeyUp})
	}
	horizontal := key.Code.Kind == tui.KeyLeft || key.Code.Kind == tui.KeyRight
	if onField && (entering || space || horizontal) {
		if prior.Index < batchFields {
			b.cycle(prior.Index, key.Code.Kind == tui.KeyLeft)
		} else if !horizontal {
			b.toggle(prior.Index - batchFields)
		}
		return
	}
	a.restartBatchInput(agentDialogKey(&b.dialog, tui.DialogForm, key, b.kinds(), b.buttons(), -1))
}

func (a *boardApp) restartBatchMouse(event tui.MouseEvent) {
	b := a.restartBatch
	at := tui.Position{X: event.Column, Y: event.Row}
	if left(event, tui.MouseDown) {
		for index, area := range b.hits.Fields {
			if !area.Contains(at) {
				continue
			}
			b.dialog.Focus = tui.Focus{Kind: tui.FocusField, Index: index}
			if index < batchFields {
				b.cycle(index, false)
			} else {
				b.toggle(index - batchFields)
			}
			return
		}
	}
	a.restartBatchInput(b.dialog.Mouse(event, b.hits, b.buttons()))
}

func (a *boardApp) restartBatchInput(input tui.DialogInput) {
	b := a.restartBatch
	switch {
	case input.Kind == tui.DialogInputCancel, input.Kind == tui.DialogInputChoose && input.Index == 1:
		a.restartBatch = nil
	case input.Kind == tui.DialogInputChoose && input.Index == 0 && len(b.chosen()) > 0:
		a.restartBatch = nil
		// The members' rows show the progress.
		a.workspace.Expanded[b.target.Room] = true
		a.sendRestarts(b)
	}
}

// sendRestarts records every chosen member's restart; Core carries them out
// one after another, and one refusal stops no other.
func (a *boardApp) sendRestarts(b *restartBatch) {
	rows := b.chosen()
	for _, row := range rows {
		delete(a.refusedRestarts, row.id)
	}
	a.submit("Restarting agents…", func(core *Core) func(a *boardApp) {
		var refused []refusedRestart
		var texts []string
		for _, row := range rows {
			request := restartRequest{identity: row.id, model: b.model, effort: b.effort, fresh: b.fresh, whenIdle: true}
			if _, err := request.send(core); err != nil {
				refused = append(refused, refusedRestart{request: request, name: row.name, err: err})
				texts = append(texts, row.name+": "+err.Message)
			}
		}
		return func(a *boardApp) {
			a.refreshWanted = true
			a.restartsRefused(refused, clistyle.MarkFailed.Symbol()+" Not restarted · "+strings.Join(texts, " · "))
		}
	})
}

func (a *boardApp) renderRestartBatch(buffer *tui.Buffer, body tui.Rect) {
	b := a.restartBatch
	if b == nil {
		return
	}
	look := a.look
	nameWidth := 0
	for _, row := range b.rows {
		nameWidth = max(nameWidth, clistyle.DisplayWidth(row.name))
	}
	nameWidth = min(nameWidth, 20)
	dialog := tui.Dialog{Title: "Restart agents · " + b.squad, Kind: tui.DialogForm, Placement: tui.PlacementCenter,
		Hints: "↑↓ select · Space on/off · Esc", Buttons: b.buttons()}
	type line struct {
		spans []tui.Span
		field int
	}
	var lines []line
	muted, text, dim := look.role(clistyle.RoleMuted), look.role(clistyle.RoleText), look.role(clistyle.RoleDim)
	for field := range batchFields {
		lines = append(lines, line{field: field})
	}
	lines = append(lines, line{field: -1})
	if b.notice != "" {
		lines = append(lines, line{spans: []tui.Span{tui.StyledSpan(clistyle.MarkFailed.Symbol()+" "+singleLine(b.notice), look.role(clistyle.RoleBlocked))}, field: -1})
	}
	for index, row := range b.rows {
		mark := tui.StyledSpan("○ ", dim)
		ink := dim
		if row.on {
			mark, ink = tui.StyledSpan(clistyle.MarkDone.Symbol()+" ", look.role(clistyle.RoleWorking)), muted
		}
		spans := []tui.Span{mark, tui.StyledSpan(fit(row.name, nameWidth)+"  ", text)}
		if row.refusal != "" {
			lines = append(lines, line{spans: append(spans, tui.StyledSpan(row.refusal, dim)), field: batchFields + index})
			continue
		}
		spans = append(spans, row.state.Spans...)
		if row.state.Spans == nil || row.state.Width() < 14 {
			spans = append(spans, tui.RawSpan(strings.Repeat(" ", 14-row.state.Width())))
		}
		part := func(old, next string) {
			if row.on && next != "" && next != old {
				spans = append(spans, tui.StyledSpan(textOr(old, "default")+" → ", dim), tui.StyledSpan(next, look.role(clistyle.RoleAccent)))
			} else {
				spans = append(spans, tui.StyledSpan(textOr(old, "default"), ink))
			}
		}
		spans = append(spans, tui.StyledSpan(row.tool+" · ", ink))
		part(row.model, b.model)
		spans = append(spans, tui.StyledSpan(" · ", ink))
		part(row.effort, b.effort)
		lines = append(lines, line{spans: spans, field: batchFields + index})
	}
	if waits := b.waits(); waits != "" {
		lines = append(lines, line{field: -1}, line{spans: []tui.Span{tui.StyledSpan(waits, muted)}, field: -1})
	}
	wide := 60
	for _, each := range lines {
		width := 4
		for _, span := range each.spans {
			width += span.Width()
		}
		wide = max(wide, width)
	}
	for field := range batchFields {
		wide = max(wide, 14+clistyle.DisplayWidth(b.value(field)))
	}
	areas := dialog.Areas(body, [2]uint16{formDialogWidth(wide), uint16(min(len(lines)+4, 0xffff))}, false)
	b.hits = dialog.Paint(areas, &b.dialog, buffer, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: true, Hovered: &a.pointerCue})
	a.frameDialogCard(buffer, areas, false)
	a.inputBand = &areas.Outer
	b.hits.Fields = make([]tui.Rect, batchFields+len(b.rows))
	content := areas.Content
	focused := -1
	if b.dialog.Focus.Kind == tui.FocusField {
		focused = b.dialog.Focus.Index
	}
	var selected *tui.LineRange
	for index, each := range lines {
		if each.field >= 0 && each.field == focused {
			selected = &tui.LineRange{Start: index, End: index + 1}
		}
	}
	b.scroll.Update(content, len(lines), selected)
	offset := b.scroll.Offset()
	for index := offset; index < len(lines) && index < offset+int(content.Height); index++ {
		each := lines[index]
		area := tui.NewRect(content.X, content.Y+uint16(index-offset), content.Width, 1)
		if each.field < 0 {
			tui.PaintLeft(buffer, area, tui.Line{Spans: each.spans})
			continue
		}
		b.hits.Fields[each.field] = area
		if each.field < batchFields {
			label, value := tui.NewRect(area.X, area.Y, min(area.Width, 10), 1), tui.NewRect(area.X+10, area.Y, satSub16(area.Width, 10), 1)
			tui.PaintLeft(buffer, label, tui.StyledLine(batchLabels[each.field], muted))
			ink, more := text, muted
			if each.field == focused {
				a.formFocus(buffer, area, value)
				ink, more = look.focusStyle(), look.focusStyle()
			}
			tui.PaintLeft(buffer, value, tui.StyledLine(fit(b.value(each.field), int(satSub16(value.Width, 2))), ink))
			if each.field == batchContext || len(b.choices(each.field)) > 1 {
				tui.PaintRight(buffer, value, tui.StyledLine("▾", more))
			}
			continue
		}
		cursor := "  "
		if each.field == focused {
			cursor = "› "
			buffer.SetStyle(area, look.selection())
		}
		spans := append([]tui.Span{tui.StyledSpan(cursor, look.role(clistyle.RoleAccent))}, each.spans...)
		for at := range spans {
			spans[at].Style = look.selected(each.field == focused, spans[at].Style)
		}
		tui.PaintLeft(buffer, area, tui.Line{Spans: spans})
	}
	if position, ok := b.scroll.OverflowPosition(); ok {
		tui.PaintLeft(buffer, areas.Position, tui.StyledLine(position, muted))
	}
}

func textOr(value, otherwise string) string {
	if value == "" {
		return otherwise
	}
	return value
}
