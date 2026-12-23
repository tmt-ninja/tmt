package ops

import (
	"cmp"
	"io"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// `ls`: one list of members in the board's order (status.rs). Text is
// rendered from the JSON document, so the two cannot disagree.

// nowMS is the wall clock; oracle scenes freeze it (status.rs with_now_ms).
func nowMS() uint64 {
	if frozenNowMS != 0 {
		return frozenNowMS
	}
	return uint64(time.Now().UnixMilli())
}

// frozenNowMS, when set by a test, is what nowMS reads.
var frozenNowMS uint64

func compareRank(a, b Rank) int {
	switch {
	case a.Less(b):
		return -1
	case b.Less(a):
		return 1
	}
	return 0
}

// sortMembers: crew and team put rows owing a decision first; then the
// layout's state order; then state text; then name.
func sortMembers(members []*Member, layout Layout, states *States) {
	key := func(m *Member) (bool, Rank, string) {
		_, pending := m.Fields["pending"]
		state, hasState := m.Fields["state"]
		var statePointer *string
		if hasState {
			statePointer = &state
		}
		return layout.PendingFirst() && !pending, states.Rank(statePointer), state
	}
	sort.SliceStable(members, func(i, j int) bool {
		ap, ar, as := key(members[i])
		bp, br, bs := key(members[j])
		if ap != bp {
			return !ap
		}
		if c := compareRank(ar, br); c != 0 {
			return c < 0
		}
		if as != bs {
			return as < bs
		}
		return members[i].Name < members[j].Name
	})
}

// compareValues: missing values sort last both ways; bound numbers sort as numbers.
func compareValues(key SortKey, a, b Row, numbers [2]*float64, ranks [2]Rank) int {
	left, leftOK := a.Value(key.Field)
	right, rightOK := b.Value(key.Field)
	var ordering int
	switch {
	case !leftOK && !rightOK:
		return 0
	case !leftOK:
		return 1
	case !rightOK:
		return -1
	case key.Field == "state":
		if ordering = compareRank(ranks[0], ranks[1]); ordering == 0 {
			ordering = strings.Compare(left, right)
		}
	case numbers[0] != nil && numbers[1] != nil:
		ordering = totalCompare(*numbers[0], *numbers[1])
	default:
		ordering = strings.Compare(left, right)
	}
	if key.Descending {
		return -ordering
	}
	return ordering
}

// totalCompare is f64::total_cmp.
func totalCompare(a, b float64) int {
	key := func(f float64) int64 {
		bits := int64(math.Float64bits(f))
		return bits ^ int64(uint64(bits>>63)>>1)
	}
	return cmp.Compare(key(a), key(b))
}

func compareMembers(key SortKey, states *States, a, b *Member) int {
	number := func(m *Member) *float64 {
		if value, ok := m.Numbers[key.Field]; ok {
			return &value
		}
		return nil
	}
	rank := func(m *Member) Rank {
		state, ok := m.Value("state")
		if !ok {
			return states.Rank(nil)
		}
		return states.Rank(&state)
	}
	return compareValues(key, a, b, [2]*float64{number(a), number(b)}, [2]Rank{rank(a), rank(b)})
}

// applySources replaces each bound column's field with its value, or removes it.
func applySources(rows *Rows, members []*Member, now uint64) {
	for i := range rows.Columns {
		column := &rows.Columns[i]
		source := column.Source()
		if source == nil {
			continue
		}
		for _, member := range members {
			if value, ok := source.Value(member, column.Format, now); ok {
				member.Fields[column.Field] = value
			} else {
				delete(member.Fields, column.Field)
			}
			if number, ok := source.Number(member); ok {
				member.Numbers[column.Field] = number
			} else {
				delete(member.Numbers, column.Field)
			}
		}
	}
}

// applyColors: a reached threshold wins over a provider's token; state keeps its colors.
func applyColors(rows *Rows, states *States, members []*Member) {
	for _, member := range members {
		delete(member.Colors, "state")
		state, ok := member.Fields["state"]
		var statePointer *string
		if ok {
			statePointer = &state
		}
		if token, ok := states.Color(statePointer); ok {
			member.Colors["state"] = token
		}
		for i := range rows.Columns {
			column := &rows.Columns[i]
			if len(column.Color) == 0 || column.Field == "state" {
				continue
			}
			number, ok := member.Numbers[column.Field]
			if !ok {
				if text, has := member.Fields[column.Field]; has {
					number, ok = sourceNumber(strings.TrimSpace(text))
				}
			}
			if ok {
				if token, ok := column.Threshold(number); ok {
					member.Colors[column.Field] = token
				}
			}
		}
	}
}

// shapeSections is status.rs sections: user sections with their sorts, then
// rows no section matched; or one untitled section.
func shapeSections[T Row](all []T, sections []Section, compare func(SortKey, T, T) int, project func(T) any) []any {
	rows := func(items []T) []any {
		out := make([]any, 0, len(items))
		for _, item := range items {
			out = append(out, project(item))
		}
		return out
	}
	if len(sections) == 0 {
		return []any{Obj("title", nil, "rows", rows(all))}
	}
	var shaped []any
	for _, section := range sections {
		var matching []T
		for _, row := range all {
			if section.Includes(row) {
				matching = append(matching, row)
			}
		}
		slices.SortStableFunc(matching, func(a, b T) int {
			for _, key := range section.Sort {
				if order := compare(key, a, b); order != 0 {
					return order
				}
			}
			return 0
		})
		shaped = append(shaped, Obj("title", section.Title, "rows", rows(matching)))
	}
	var rest []T
	for _, row := range all {
		matched := false
		for _, section := range sections {
			matched = matched || section.Includes(row)
		}
		if !matched {
			rest = append(rest, row)
		}
	}
	if len(rest) > 0 {
		shaped = append(shaped, Obj("title", nil, "rows", rows(rest)))
	}
	return shaped
}

// StatusDocument is status.rs document: sources and colors applied, the
// lead apart, the rest sorted into sections.
func StatusDocument(squad *Squad, layout Layout, states *States, sections []Section, rows *Rows, members []*Member) *Object {
	applySources(rows, members, nowMS())
	applyColors(rows, states, members)
	return preparedDocument(squad, layout, states, sections, members)
}

// preparedDocument is status.rs prepared_document over prepared members.
func preparedDocument(squad *Squad, layout Layout, states *States, sections []Section, members []*Member) *Object {
	var leads, others []*Member
	for _, member := range members {
		if member.IsLead() {
			leads = append(leads, member)
		} else {
			others = append(others, member)
		}
	}
	// An older store can name two leads: the second stays in the list.
	if len(leads) > 1 {
		others = append(others, leads[1:]...)
	}
	sortMembers(others, layout, states)
	shaped := shapeSections(others, sections, func(key SortKey, a, b *Member) int { return compareMembers(key, states, a, b) },
		func(m *Member) any { return MemberRow(m) })
	var lead any
	var also []any
	if len(leads) > 0 {
		lead = MemberRow(leads[0])
		for _, member := range leads[1:] {
			also = append(also, member.Name)
		}
	}
	document := Obj("squad", Obj("name", squad.Name, "roomId", squad.RoomID, "layout", string(layout), "lead", lead,
		"notesStaleness", unavailableStaleness("disabled")), "sections", shaped)
	if len(also) > 0 {
		Path(document, "squad").(*Object).Set("otherLeads", also)
	}
	return document
}

// unknownYou is shown when nobody is "you".
const unknownYou = "◆ needs to know who you are: tmt ops squad me <name>"

func textCell(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return "-"
}

func columnCell(row any, field string) string {
	switch field {
	case "member":
		return textCell(Path(row, "name"))
	case "state":
		return textCell(Path(row, "state"))
	}
	text, _ := Str(Path(row, "fields", field))
	return text
}

func rowMark(row any) clistyle.Mark {
	if _, ok := Path(row, "pending").(string); ok {
		return clistyle.MarkDecision
	}
	switch presence, _ := Str(Path(row, "presence")); presence {
	case "active":
		return clistyle.MarkRunning
	case "offline":
		return clistyle.MarkOffline
	}
	return clistyle.MarkIdle
}

func rowDetail(row any, now uint64) string {
	var parts []string
	if pending, ok := Str(Path(row, "pending")); ok {
		parts = append(parts, "waiting on you: "+pending)
	}
	if text, ok := Str(Path(row, "annotation", "text")); ok {
		parts = append(parts, "✎ to "+textCell(Path(row, "annotation", "to"))+": "+text)
	}
	if label, ok := idleRowLabel(row, now); ok {
		parts = append(parts, label)
	}
	return strings.Join(parts, " · ")
}

// displayColumn is rows.rs Column::display: a published column read back.
func displayColumn(field string, value any) Column {
	var title *string
	if text, ok := Str(Path(value, "title")); ok {
		title = &text
	}
	column := newColumn(field, title)
	if valueOnly, _ := Path(value, "valueOnly").(bool); valueOnly {
		return column
	}
	if width, ok := U64(Path(value, "width")); ok {
		column.Width = &Basis{Cells: int(width)}
	} else if text, ok := Str(Path(value, "width")); ok {
		// Rust's u8 parse; published widths are always 1%-100%.
		if digits, ok := strings.CutSuffix(text, "%"); ok {
			if percent, ok := parseU64(digits); ok && percent <= 255 {
				column.Width = &Basis{Percent: uint8(percent)}
			}
		}
	}
	u16 := func(key string) *uint16 {
		if n, ok := U64(Path(value, key)); ok {
			v := uint16(n)
			return &v
		}
		return nil
	}
	column.Min, column.Max, column.Priority = u16("min"), u16("max"), u16("priority")
	if grow := u16("grow"); grow != nil {
		column.Grow = *grow
	}
	switch align, _ := Str(Path(value, "align")); align {
	case "right":
		column.Align = clistyle.AlignRight
	case "center":
		column.Align = clistyle.AlignCenter
	}
	if truncate, _ := Str(Path(value, "truncate")); truncate == "middle" {
		column.Truncate = clistyle.TruncateMiddle
	}
	switch overflow, _ := Str(Path(value, "overflow")); overflow {
	case "wrap":
		lines := uint64(2)
		if n, ok := U64(Path(value, "max_lines")); ok {
			lines = min(max(n, 1), 8)
		}
		column.Overflow = &Overflow{Wrap: true, MaxLines: uint8(lines)}
	case "ellipsis":
		column.Overflow = &Overflow{}
	}
	return column
}

const narrowest = 4

// track is rows.rs Column::track.
func (c *Column) track(natural int) clistyle.Track {
	track := clistyle.Track{Grow: c.Grow, Priority: c.Priority}
	switch {
	case c.Width != nil && c.Width.Percent > 0:
		track.Basis, track.Percent = int(c.Width.Percent), true
	case c.Width != nil:
		track.Basis = c.Width.Cells
	case c.Grow == 0:
		track.Basis = natural
	}
	switch {
	case c.Min != nil:
		track.Min = int(*c.Min)
	case c.Width != nil && c.Width.Percent == 0:
		track.Min = c.Width.Cells
	case c.Width != nil:
		limit := narrowest
		if c.Max != nil {
			limit = int(*c.Max)
		}
		track.Min = min(narrowest, limit)
	case c.Grow == 0:
		track.Min = min(narrowest, natural)
	default:
		track.Min = narrowest
	}
	if c.Max != nil {
		limit := int(*c.Max)
		track.Max = &limit
	}
	return track
}

// listPrefix is the table indent, the row mark and the gap before data.
const listPrefix = 2 + 1 + 2

func squadText(document any, term clistyle.Terminal, output io.Writer, now uint64) {
	squad := Path(document, "squad")
	var header string
	if tab, ok := Str(Path(document, "tab")); ok {
		header = "tab " + tab
	} else {
		lead := "no lead"
		if name, ok := Str(Path(squad, "lead", "name")); ok {
			lead = "lead " + name
			if doubt := leadDoubt(squad); doubt != "" {
				lead = "lead " + clistyle.MarkWarning.Glyph(clistyle.CurrentGlyphs()) + " " + name + " (" + doubt + ")"
			}
		}
		header = "squad " + textCell(Path(squad, "name")) + " · " + lead + " · layout " + textCell(Path(squad, "layout"))
		if label, ok := idleDocumentLabel(document); ok {
			header += " · " + label
		}
	}
	io.WriteString(output, term.Paint(clistyle.TokenDim, clistyle.Escape(header))+"\n\n")
	if message, ok := Str(Path(squad, "leadRights", "message")); ok {
		command, _ := Str(Path(squad, "leadRights", "command"))
		io.WriteString(output, clistyle.Escape(message)+"\n  "+clistyle.Escape(command)+"\n\n")
	}
	if stale, ok := stalenessLabel(Path(squad, "notesStaleness")); ok {
		io.WriteString(output, term.Paint(clistyle.TokenDim, "lead notes: "+stale)+"\n\n")
	}
	columnsDoc, _ := Arr(Path(document, "columns"))
	hidden, hasHidden := Arr(Path(document, "hidden_columns"))
	isHidden := func(index int) bool {
		if !hasHidden {
			return false
		}
		var field any
		if index < len(columnsDoc) {
			field = Path(columnsDoc[index], "field")
		}
		for _, name := range hidden {
			if Equal(name, field) {
				return true
			}
		}
		return false
	}
	columnFor := func(field string) any {
		for _, column := range columnsDoc {
			if name, _ := Str(Path(column, "field")); name == field {
				return column
			}
		}
		return nil
	}
	var fields []string
	lines, _ := Arr(Path(document, "lines"))
	for _, line := range lines {
		position := 0
		cells, _ := Arr(line)
		for _, cell := range cells {
			span := uint64(1)
			if n, ok := U64(Path(cell, "span")); ok {
				span = n
			}
			end := position + int(span)
			visible := false
			for index := position; index < end; index++ {
				visible = visible || !isHidden(index)
			}
			if field, ok := Str(Path(cell, "field")); ok && visible && !containsString(fields, field) {
				boardOnly := false
				if from, ok := Str(Path(columnFor(field), "from")); ok {
					if source, ok := parseColumnSource(from, func(string) bool { return true }, func(string) bool { return true }); ok {
						boardOnly = source.BoardOnly()
					}
				}
				if !boardOnly {
					fields = append(fields, field)
				}
			}
			position = end
		}
	}
	// The detail at the end of a row always shows it.
	fields = slices.DeleteFunc(fields, func(field string) bool { return field == "pending" })
	if len(fields) == 0 && !hasHidden {
		fields = []string{"member", "state"}
	}
	type group struct {
		title string
		count *int
		rows  []any
	}
	var groups []*group
	if lead, ok := Path(squad, "lead").(*Object); ok {
		groups = append(groups, &group{title: "lead", rows: []any{lead}})
	}
	sections, _ := Arr(Path(document, "sections"))
	for _, section := range sections {
		title, ok := Str(Path(section, "title"))
		if !ok {
			title = "members"
		}
		zero := 0
		g := &group{title: title, count: &zero}
		rows, _ := Arr(Path(section, "rows"))
		for _, row := range rows {
			g.rows = append(g.rows, row)
			count := len(g.rows)
			g.count = &count
		}
		groups = append(groups, g)
	}
	var allRows []any
	for _, g := range groups {
		allRows = append(allRows, g.rows...)
	}
	staleColumn := false
	for _, row := range allRows {
		if state, _ := Str(Path(row, "staleness", "state")); state == "stale" {
			staleColumn = true
		}
	}
	var columns []Column
	configured := false
	for _, field := range fields {
		column := displayColumn(field, columnFor(field))
		configured = configured || column.Width != nil && column.Width.Percent > 0 || column.Overflow != nil
		columns = append(columns, column)
	}
	columns = append(columns, displayColumn("detail", nil))
	if staleColumn {
		columns = append(columns, displayColumn("staleness", nil))
	}
	value := func(row any, index int) string {
		switch {
		case index < len(fields):
			return columnCell(row, fields[index])
		case index == len(fields):
			return rowDetail(row, now)
		}
		label, _ := stalenessLabel(Path(row, "staleness"))
		return label
	}
	type shownColumn struct {
		index int
		width *int
	}
	var shown []shownColumn
	var layout []clistyle.Column
	if !configured {
		layout = append(layout, clistyle.ColumnFixed)
		for index, column := range columns {
			shown = append(shown, shownColumn{index: index})
			switch {
			case column.Field == "member":
				layout = append(layout, clistyle.ColumnName)
			case column.Width != nil || column.Field == "staleness":
				layout = append(layout, clistyle.ColumnFixed)
			default:
				layout = append(layout, clistyle.ColumnDetail)
			}
		}
	} else {
		natural := make([]int, len(columns))
		for index := range columns {
			for _, row := range allRows {
				natural[index] = max(natural[index], clistyle.DisplayWidth(clistyle.Escape(value(row, index))))
			}
		}
		if term.Width == nil {
			// A pipe or a file has no edge, so nothing is cut.
			for index := range columns {
				if natural[index] > 0 {
					shown = append(shown, shownColumn{index, &natural[index]})
				}
			}
		} else {
			tracks := make([]clistyle.Track, len(columns))
			for index := range columns {
				tracks[index] = columns[index].track(natural[index])
			}
			available := max(int(*term.Width)-listPrefix, 0)
			for index, width := range clistyle.SolveGrid(tracks, &available, 2) {
				if width.Visible {
					cells := width.Cells
					shown = append(shown, shownColumn{index, &cells})
				}
			}
		}
		layout = make([]clistyle.Column, len(shown)+1)
	}
	var list []clistyle.ListSection
	for i, g := range groups {
		table := clistyle.NewTable(layout...)
		for _, row := range g.rows {
			mark := rowMark(row)
			fitted := make([][]string, len(shown))
			height := 1
			for j, column := range shown {
				spec := &columns[column.index]
				if column.width == nil {
					fitted[j] = []string{value(row, column.index)}
				} else {
					lines := 0
					if spec.Overflow != nil && spec.Overflow.Wrap {
						lines = int(spec.Overflow.MaxLines)
					}
					fitted[j] = clistyle.FitLines(value(row, column.index), *column.width, spec.Align, spec.Truncate, lines)
				}
				height = max(height, len(fitted[j]))
			}
			for line := range height {
				symbol := " "
				if line == 0 {
					symbol = mark.Symbol()
				}
				cells := []clistyle.Cell{{Text: symbol, Token: mark.Token()}}
				for j, column := range shown {
					text := ""
					if line < len(fitted[j]) {
						text = fitted[j][line]
					} else if column.width != nil {
						text = strings.Repeat(" ", *column.width)
					}
					cell := clistyle.Cell{Text: text}
					if field := columns[column.index].Field; field == "state" || field == "staleness" {
						cell.Token = clistyle.TokenDim
					}
					cells = append(cells, cell)
				}
				table.AddRow(cells...)
			}
		}
		section := clistyle.ListSection{Title: g.title, Count: g.count, Rows: table}
		switch {
		case len(g.rows) == 0:
			section.Note = "(no members)"
		case i == len(groups)-1:
			if older, _ := Path(document, "olderRequestsNotShown").(bool); older {
				section.Note = "older requests not shown"
			}
		}
		list = append(list, section)
	}
	clistyle.WriteList(output, term, list)
}

// StatusText renders one squad document, or {squads: [...]} in turn.
func StatusText(document any, term clistyle.Terminal) string {
	var output strings.Builder
	now := nowMS()
	squads, many := Arr(Path(document, "squads"))
	if !many {
		squads = []any{document}
	}
	if len(squads) == 0 {
		output.WriteString("No squad exists yet.\n")
		clistyle.WriteHint(&output, term, "tmt ops squad init <name>")
	}
	for index, squad := range squads {
		if index > 0 {
			output.WriteString("\n")
		}
		squadText(squad, term, &output, now)
	}
	failures, _ := Arr(Path(document, "failures"))
	for _, failure := range failures {
		source, ok := Str(Path(failure, "squad"))
		if !ok {
			if source, ok = Str(Path(failure, "source")); !ok {
				source = "read"
			}
		}
		clistyle.WriteWarning(&output, term, clistyle.Escape("Partial tab: "+source+": "+textCell(Path(failure, "error", "message"))), "")
	}
	if object, ok := document.(*Object); ok && len(squads) > 0 && object.Has("you") && object.Get("you") == nil {
		output.WriteString("\n" + term.Paint(clistyle.TokenDim, unknownYou) + "\n")
	}
	return output.String()
}
