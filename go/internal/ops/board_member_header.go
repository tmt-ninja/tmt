package ops

import (
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The member's pane header (board/agents_focus/member.rs render_header,
// talk_measure.rs paint_member_tabs) drawn from the model. Unread counts,
// kept replies, the conversation spinner and observed provider details
// join with S5 Talk; until then the header shows none of them.

// paintMemberTabs paints Talk, Measure and the member's Checklist chip.
func (a *boardApp) paintMemberTabs(buffer *tui.Buffer, area tui.Rect, target OpsTarget) uint16 {
	checklist := target.Kind == TargetMember && target.HasRoom
	label := "Checklist"
	if checklist {
		if summary, ok := a.notes.summary(checklistKey{target.Room, target.Identity}); ok {
			label = checklistChip(&summary)
		}
	}
	optional := func(key string) *string {
		if key == "" {
			return nil
		}
		return &key
	}
	entries := []struct {
		label string
		tab   rightTab
		key   *string
	}{
		{"Talk", RightTalk, optional(a.uiKey("PaneTalk", "T"))},
		{"Measure", RightMeasure, optional(a.uiKey("PaneMeasure", "M"))},
		{label, RightChecklist, optional(a.uiKey("MemberNotes", "ctrl-l"))},
	}
	if !checklist {
		entries = entries[:2]
	}
	var labels []string
	var keys []*string
	selected := len(entries)
	for index, entry := range entries {
		labels = append(labels, entry.label)
		keys = append(keys, entry.key)
		if entry.tab == a.rightTab && selected == len(entries) {
			selected = index
		}
	}
	text, hits := tabStripLine(labels, keys, selected, area, a.look, false)
	if len(hits) != len(entries) {
		text, hits = tabStripLine([]string{"Talk", "Measure", "Checklist"}[:len(entries)], keys, selected, area, a.look, true)
		if len(hits) != len(entries) {
			text, hits = tabStripLine([]string{"Talk", "Meas", "List"}[:len(entries)], keys, selected, area, a.look, true)
		}
	}
	tui.PaintLeft(buffer, area, text)
	for _, hit := range hits {
		a.addRightTabHit(hit[1].(tui.Rect), entries[hit[0].(int)].tab, &target)
	}
	return uint16(min(text.Width(), int(area.Width)))
}

// providerLabel is Provider::from_driver(..).label(), else the raw ID.
func providerLabel(driver string) string {
	plain := driver != "" && len(driver) <= 24
	for _, b := range []byte(driver) {
		plain = plain && (b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-' || b == '_')
	}
	if !plain {
		return driver
	}
	return strings.ToUpper(driver[:1]) + driver[1:]
}

func (a *boardApp) renderMemberHeader(buffer *tui.Buffer, area tui.Rect, name string, row *Object, target OpsTarget, squad *OpsSquad) uint16 {
	if target.Kind != TargetMember {
		return area.Y
	}
	look := a.look
	y := area.Y
	tab := tui.NewRect(area.X, y, area.Width, min(area.Height, 1))
	used := a.paintMemberTabs(buffer, tab, target)
	if a.rightTab == RightTalk && !a.conversation.screenMode && tab.Width >= used+2 {
		if glyph := a.conversationSpinner(target); glyph != nil {
			tui.PaintLeft(buffer, tui.NewRect(tab.X+used+1, tab.Y, 1, 1), neutralLine(*glyph, look))
		}
	}
	y += tab.Height
	if y >= area.Bottom() {
		return y
	}
	area = tui.NewRect(area.X, y, area.Width, 1)
	muted := look.role(clistyle.RoleMuted)
	status := tui.Line{Spans: []tui.Span{tui.RawSpan(stateGlyph(nil, a.glyphs()) + " unknown")}, Style: muted}
	if row := a.snapshot().Roster.memberTargetRow(target); row != nil && row.Activity != nil {
		label := row.Activity.label(a.activityStale(), a.nowMS)
		mark := stateMark(&label.state, look, a.glyphs())
		if label.state == "working" {
			mark = tui.StyledSpan(stateGlyph(&label.state, a.glyphs()), look.role(clistyle.RoleWorking))
		}
		status = tui.LineFromSpans(mark, tui.StyledSpan(" "+label.state, muted))
	}
	// No unread answer has no mark (#7256).
	unread := tui.Line{Spans: []tui.Span{tui.RawSpan("0 unread")}, Style: muted}
	if line := unreadLine(a.unreadTarget(target), look, a.glyphs()); line != nil {
		unread = *line
	}
	if a.kept.owns(target.Identity) && len(a.kept.items) > 0 {
		status.Spans = append(status.Spans, tui.StyledSpan(" · ", look.role(clistyle.RoleDim)),
			tui.StyledSpan(clistyle.MarkKeepReply.Glyph(a.glyphs())+" "+itoa(len(a.kept.items))+" kept", look.role(clistyle.RoleWaiting)))
	}
	name = singleLine(name)
	scopeName := "COMMON POOL"
	if squad != nil {
		scopeName = strings.ToUpper(singleLine(squad.Name))
	}
	scopeText := scopeName
	labels := a.snapshot().Preferences.Labels
	if assigned, ok := labels.Members[target.Identity]; ok {
		for _, label := range labels.Definitions {
			if label.ID == assigned {
				scopeText += " · " + singleLine(label.Name)
				break
			}
		}
	}
	scope := tui.StyledSpan("  "+scopeText, muted)
	// The held inventory observation wins over the row's copy.
	observed, isObserved := a.references.agents[target.Identity]
	runtime, hasRuntime := Str(row.Get("runningDriver"))
	modelName, hasModel := Str(Path(row, "fields", "model"))
	if isObserved {
		if tool := agentRuntime(observed); tool != nil {
			runtime, hasRuntime = *tool, true
		}
		if observed.model != nil {
			modelName, hasModel = *observed.model, true
		}
	}
	effort, hasEffort := Str(Path(row, "resume", "launch", "effort"))
	host, hasHost := Str(Path(row, "pane", "location", "host"))
	provider, providerRole := "—", clistyle.RoleMuted
	if hasRuntime {
		provider, providerRole = providerLabel(runtime), clistyle.RoleWaiting
	}
	if isObserved {
		providerRole = memberChipRole(observed.hue, providerRole)
	}
	chipStyle := tui.ScreenFill(look.Theme, providerRole, look.Depth, tui.FillSolid).WithModifier(tui.ModifierBold)
	if !chipStyle.HasBg {
		chipStyle = chipStyle.WithModifier(tui.ModifierReversed)
	}
	chip := tui.StyledSpan(" "+singleLine(provider)+" ", chipStyle)
	modelText := "—"
	if hasModel {
		modelText = modelName
		if hasEffort {
			modelText += " · " + effort
		}
	}
	model := tui.StyledSpan(" "+singleLine(modelText), look.role(clistyle.RoleAccent))
	driver := tui.RawSpan("")
	if hasHost {
		label := host
		if pane, ok := Str(Path(row, "pane", "target")); ok && pane != "" {
			label = host + " " + pane
		}
		driver = tui.StyledSpan(" · "+singleLine(label), look.role(clistyle.RoleWaiting))
	}
	const namePad, chipGap, sideGap, unreadGap = 1, 2, 2, 2
	width := int(area.Width)
	left := namePad + clistyle.DisplayWidth(name) + scope.Width() + chipGap + chip.Width() + model.Width() + driver.Width()
	right := status.Width() + unreadGap + unread.Width()
	if left+sideGap+right > width {
		last := &unread.Spans[len(unread.Spans)-1]
		last.Content = strings.TrimSuffix(last.Content, " unread")
		right = status.Width() + unreadGap + unread.Width()
	}
	for _, optional := range []*tui.Span{&driver, &model, &scope} {
		if left+sideGap+right > width {
			left -= optional.Width()
			*optional = tui.RawSpan("")
		}
	}
	minIdentity := namePad + 1 + chipGap + chip.Width()
	if minIdentity+sideGap+right > width {
		unread = tui.Line{}
		right = status.Width()
	}
	if minIdentity+sideGap+right > width {
		status.Spans = status.Spans[:1]
		right = status.Width()
	}
	right = min(right, width)
	leftWidth := max(width-(right+sideGap), 0)
	chipWidth := min(chip.Width(), max(leftWidth-(namePad+1+chipGap), 0))
	nameWidth := max(leftWidth-(namePad+scope.Width()+chipGap+chipWidth+model.Width()+driver.Width()), 0)
	name = strings.TrimRight(fit(name, nameWidth), " ")
	chip = tui.StyledSpan(fit(chip.Content, chipWidth), chipStyle)
	separator := ""
	if label, ok := strings.CutPrefix(driver.Content, " · "); ok {
		driver.Content, separator = label, " · "
	}
	tui.PaintLeft(buffer, tui.NewRect(area.X, y, uint16(leftWidth), 1), tui.LineFromSpans(
		tui.StyledSpan(" "+name, look.role(clistyle.RoleText).WithModifier(tui.ModifierBold)),
		scope, tui.RawSpan("  "), chip, model,
		tui.StyledSpan(separator, look.role(clistyle.RoleDim)), driver))
	if unread.Width() > 0 {
		status.Spans = append(status.Spans, tui.RawSpan("  "))
		status.Spans = append(status.Spans, unread.Spans...)
	}
	tui.PaintLeft(buffer, tui.NewRect(area.Right()-uint16(right), y, uint16(right), 1), status)
	if hasHost && a.selectionVisible() {
		if action := a.bindings()[hostActionKey]; action != nil && !action.Retired {
			x := namePad + clistyle.DisplayWidth(name) + scope.Width() + chipGap
			width := chip.Width() + model.Width()
			for _, rect := range []tui.Rect{
				tui.NewRect(area.X+uint16(x), y, uint16(width), 1),
				tui.NewRect(area.X+uint16(x+width+clistyle.DisplayWidth(separator)), y, uint16(driver.Width()), 1),
			} {
				if !rect.IsEmpty() {
					a.workspaceActions = append(a.workspaceActions, workspaceActionHit{area: rect, owner: target, kind: hitHostAction, action: action})
				}
			}
		}
	}
	if width := min(unread.Width(), right); width > 0 && a.unreadTarget(target).total > 0 {
		a.pushUnreadRowHit(tui.NewRect(area.Right()-uint16(width), y, uint16(width), 1), target)
	}
	return y + 1
}

func savingsRangeHint(width int) string {
	for _, s := range []string{"Savings 1d/7d/30d", "Savings 1d+", "1d+ only"} {
		if len(s) <= width {
			return s
		}
	}
	return "1d+"
}

// renderMemberTiles paints an agent's four Measure cells: TOK, STATE,
// DIGEST and TIMERS.
func (a *boardApp) renderMemberTiles(buffer *tui.Buffer, area tui.Rect, y *uint16, row *Object, target OpsTarget, squad *OpsSquad) {
	if target.Kind != TargetMember || satSub16(area.Bottom(), *y) < statTileRows {
		return
	}
	look, id := a.look, target.Identity
	tileArea := tui.NewRect(area.X, *y, area.Width, statTileRows)
	tracks := statTracks(tileArea, 4)
	trackWidth := func(index int) int {
		if index < len(tracks) {
			return int(satSub16(tracks[index].Width, 2))
		}
		return 0
	}
	reading, hasReading := a.overviewMemberUsage(id)
	trend := a.overviewMemberTrend(id, 8)
	var values []*uint64
	for _, value := range trend {
		if value == nil {
			values = append(values, nil)
		} else {
			values = append(values, ptr(uint64(*value)))
		}
	}
	scale := sparkScale([]sparkRow{{values: values}})
	spark := ""
	for _, value := range values {
		spark += sparkGlyph(value, scale)
	}
	tokenValue := tui.StyledLine("—", look.role(clistyle.RoleDim))
	if hasReading {
		token := tokenLabel(reading, true)
		gap := min(max(trackWidth(0)-(clistyle.DisplayWidth(token)+clistyle.DisplayWidth(spark)), 0), 2)
		if gap == 0 {
			spark = ""
		}
		tokenValue = tui.LineFromSpans(tui.StyledSpan(token, look.role(clistyle.RoleText)),
			tui.RawSpan(strings.Repeat(" ", gap)), tui.StyledSpan(spark, look.role(clistyle.RoleMuted)))
	}
	detail := "—"
	if squad != nil {
		total, partial, known := a.overviewSquadUsage(squad)
		share := shareLabel(reading, hasReading, total, partial, known)
		detail = share + " of " + squad.Name
		if clistyle.DisplayWidth(detail) > trackWidth(0) {
			detail = share + " " + squad.Name
		}
	}
	labels := memberDigestLabels(&a.labels, id)
	if len(labels) == 0 && len(a.labels.of(id)) == 0 {
		// Supplied modes win; otherwise Core's live Digest policy labels.
		for _, chip := range rowChips(&a.labels, row, a.nowMS) {
			labels = append(labels, columnLabel{text: chip.text})
		}
	}
	digest, digestRole := "—", clistyle.RoleDim
	if len(labels) > 0 {
		digest, digestRole = singleLine(labels[0].text), clistyle.RoleText
		if labels[0].actionable {
			digest += " ▾"
		}
	}
	var detailChips []rowChip
	for index, label := range labels {
		if index == 0 {
			continue
		}
		text := singleLine(label.text)
		if index > 1 {
			text = " · " + text
		}
		detailChips = append(detailChips, rowChip{text: text, role: clistyle.RoleMuted})
	}
	shownChips := chipsPrefix(detailChips, trackWidth(2))
	digestDetail := ""
	for _, chip := range detailChips[:shownChips] {
		digestDetail += chip.text
	}
	if !a.digestMatches() {
		digestDetail = savingsRangeHint(trackWidth(2))
	} else if estimate, ok := a.compactSavingsCaption(a.digestSavings([]string{id}), trackWidth(2)); ok {
		digestDetail = estimate
	}
	scope := cronCountScope{owner: id, byOwner: true}
	if target.HasRoom {
		scope.room = target.Room
	}
	timers, timersKnown := a.cron.counts.count(scope)
	timersValue, timersDetail := "—", tui.Line{}
	if timersKnown {
		timersValue = "none"
		if timers.total > 0 {
			timersValue = strconv.FormatUint(uint64(timers.total), 10)
			timersDetail = neutralLine(strconv.FormatUint(uint64(timers.active), 10)+" on", look)
		}
	}
	paintStatTiles(buffer, tileArea, []statTile{
		{label: a.tokRange().Caption(), value: tokenValue, detail: neutralLine(detail, look)},
		{label: "STATE", value: a.memberState(target, trackWidth(1))},
		{label: "DIGEST", value: tui.StyledLine(digest, look.role(digestRole)), detail: neutralLine(digestDetail, look)},
		{label: "TIMERS", value: tui.StyledLine(timersValue, look.role(clistyle.RoleText)), detail: timersDetail},
	}, look)
	*y += statTileRows
}
