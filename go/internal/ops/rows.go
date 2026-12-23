package ops

import (
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// Configured row grids (rows.rs).

const (
	maxColumns = 12
	maxLines   = 4
	maxWidth   = 200
)

var ownFields = []string{"member", "role", "state", "pending", "note"}

// Basis is a column width: cells, or a percentage when Percent > 0.
type Basis struct {
	Cells   int
	Percent uint8
}

// Overflow is how a long cell is cut: ellipsis, or wrap up to MaxLines.
type Overflow struct {
	Wrap     bool
	MaxLines uint8
}

// Threshold colors numbers at or above At with Token.
type Threshold struct {
	At    float64
	Token string
}

// Column is one configured column.
type Column struct {
	Field, Title string
	Width        *Basis
	Min, Max     *uint16
	Grow         uint16
	Align        clistyle.Align
	Truncate     clistyle.Truncate
	Overflow     *Overflow
	Priority     *uint16
	From         *ColumnSource
	Format       Format
	Color        []Threshold
}

// Cell is one cell of a row line.
type Cell struct {
	Field *string
	Span  int
	Token *clistyle.Role
}

// Rows are the columns and lines of a squad's rows.
type Rows struct {
	Columns       []Column
	HiddenColumns []string
	Lines         [][]Cell
}

func u16p(v uint16) *uint16 { return &v }

func newColumn(field string, title *string) Column {
	column := Column{Field: field, Title: strings.ToUpper(field), Format: FormatText}
	if title != nil {
		column.Title = *title
	}
	return column
}

func sizedColumn(field, title string, width *Basis) Column {
	column := newColumn(field, &title)
	column.Width = width
	if width == nil {
		column.Grow = 1
	}
	return column
}

// Source is the column's value source, implied by a non-text format.
func (c *Column) Source() *ColumnSource {
	if c.From != nil {
		return c.From
	}
	if c.Format == FormatText {
		return nil
	}
	source, _ := parseColumnSource("meta.squad."+c.Field, configFieldName, func(string) bool { return false })
	return source
}

// Threshold is the color token of a number.
func (c *Column) Threshold(number float64) (string, bool) {
	for i := len(c.Color) - 1; i >= 0; i-- {
		if number >= c.Color[i].At {
			return c.Color[i].Token, true
		}
	}
	return "", false
}

func withOneLine(columns []Column) Rows {
	line := make([]Cell, len(columns))
	for i, column := range columns {
		field := column.Field
		line[i] = Cell{Field: &field, Span: 1}
	}
	return Rows{Columns: columns, Lines: [][]Cell{line}}
}

func presetRows() Rows {
	link := sizedColumn("pr_link", "PR", &Basis{Cells: 12})
	link.Priority = u16p(1)
	return withOneLine([]Column{
		sizedColumn("member", "MEMBER", &Basis{Cells: 14}),
		sizedColumn("state", "STATE", &Basis{Cells: 10}),
		sizedColumn("task", "TASK", nil),
		link,
	})
}

// CoveredTracks is the widest line's span.
func (r *Rows) CoveredTracks() int {
	widest := 0
	for _, line := range r.Lines {
		sum := 0
		for _, cell := range line {
			sum += cell.Span
		}
		widest = max(widest, sum)
	}
	return widest
}

func (r *Rows) selectWindow(selected int) bool {
	type entry struct{ index, window int }
	var columns []entry
	var priorities []uint16
	found := false
	for i, column := range r.Columns {
		window, ok := column.From.Window()
		if !ok || column.Priority == nil {
			continue
		}
		columns = append(columns, entry{i, window})
		priorities = append(priorities, *column.Priority)
		found = found || window == selected
	}
	if !found {
		return false
	}
	sortStable(priorities, func(a, b uint16) bool { return a < b })
	sortStable(columns, func(a, b entry) bool {
		if (a.window != selected) != (b.window != selected) {
			return a.window == selected
		}
		return a.index < b.index
	})
	changed := false
	for i, column := range columns {
		current := r.Columns[column.index].Priority
		changed = changed || current == nil || *current != priorities[i]
		r.Columns[column.index].Priority = u16p(priorities[i])
	}
	return changed
}

func sortStable[T any](items []T, less func(a, b T) bool) {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && less(items[j], items[j-1]); j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}

// ReadsMetadata reports a column that reads meta.<key>.
func (r *Rows) ReadsMetadata() bool {
	for _, column := range r.Columns {
		if column.From.ReadsMetadata() {
			return true
		}
	}
	return false
}

func widthValue(width *Basis) any {
	switch {
	case width == nil:
		return nil
	case width.Percent > 0:
		return strconv.Itoa(int(width.Percent)) + "%"
	}
	return Num(int64(width.Cells))
}

func optionalU16(value *uint16) any {
	if value == nil {
		return nil
	}
	return Num(int64(*value))
}

// Value is the public projection of the rows.
func (r *Rows) Value() *Object {
	align := map[clistyle.Align]string{clistyle.AlignLeft: "left", clistyle.AlignRight: "right", clistyle.AlignCenter: "center"}
	truncate := map[clistyle.Truncate]string{clistyle.TruncateEnd: "end", clistyle.TruncateMiddle: "middle"}
	covered := r.CoveredTracks()
	columns := make([]any, 0, len(r.Columns))
	for index, column := range r.Columns {
		var from any
		if column.From != nil {
			from = column.From.Path
		}
		value := Obj("field", column.Field, "title", column.Title, "width", widthValue(column.Width),
			"min", optionalU16(column.Min), "max", optionalU16(column.Max), "grow", Num(int64(column.Grow)),
			"align", align[column.Align], "truncate", truncate[column.Truncate],
			"priority", optionalU16(column.Priority), "from", from, "format", string(column.Format))
		if index >= covered {
			value.Set("valueOnly", true)
		}
		if column.Overflow != nil {
			if column.Overflow.Wrap {
				value.Set("overflow", "wrap")
				value.Set("max_lines", Num(int64(column.Overflow.MaxLines)))
			} else {
				value.Set("overflow", "ellipsis")
			}
		}
		columns = append(columns, value)
	}
	lines := make([]any, 0, len(r.Lines))
	for _, line := range r.Lines {
		cells := make([]any, 0, len(line))
		for _, cell := range line {
			var field any
			if cell.Field != nil {
				field = *cell.Field
			}
			value := Obj("field", field, "span", Num(int64(cell.Span)))
			if cell.Token != nil {
				value.Set("token", cell.Token.String())
			}
			cells = append(cells, value)
		}
		lines = append(lines, cells)
	}
	value := Obj("columns", columns, "lines", lines)
	if len(r.HiddenColumns) > 0 {
		hidden := make([]any, len(r.HiddenColumns))
		for i, field := range r.HiddenColumns {
			hidden[i] = field
		}
		value.Set("hidden_columns", hidden)
	}
	return value
}

func rowsTitle(value any, place string) (string, *SquadError) {
	if title, ok := value.(string); ok && len(title) <= 40 && strings.IndexFunc(title, isControl) < 0 {
		return title, nil
	}
	return "", invalidConfig("`" + place + "` must be one short line.")
}

func inlineTable(value any) (*TOMLTable, bool) {
	table, ok := value.(*TOMLTable)
	return table, ok && table.Inline
}

func readThresholds(value any, place string) ([]Threshold, *SquadError) {
	shape := invalidConfig("`" + place + "` must be a list of { at = <number>, token = \"<theme token>\" }, at strictly increasing.")
	entries, ok := value.([]any)
	if !ok {
		return nil, shape
	}
	var thresholds []Threshold
	for index, entry := range entries {
		here := place + "[" + strconv.Itoa(index) + "]"
		table, ok := inlineTable(entry)
		if !ok {
			return nil, shape
		}
		for _, key := range table.Keys() {
			if key != "at" && key != "token" {
				return nil, invalidConfig("`" + here + "." + key + "` is not a threshold setting; use at and token.")
			}
		}
		var at float64
		switch typed := table.Get("at").(type) {
		case float64:
			at, ok = typed, true
		case int64:
			at, ok = float64(typed), true
		default:
			ok = false
		}
		if !ok || at != at || at > 1.7976931348623157e308 || at < -1.7976931348623157e308 {
			return nil, invalidConfig("`" + here + ".at` must be a number.")
		}
		token, ok := table.Get("token").(string)
		if _, known := lookRole(token); !ok || !known {
			return nil, invalidConfig("`" + here + ".token` must be a theme token: " + lookNames() + ".")
		}
		if len(thresholds) > 0 && at <= thresholds[len(thresholds)-1].At {
			return nil, invalidConfig("`" + here + ".at` must be greater than the threshold before it.")
		}
		thresholds = append(thresholds, Threshold{at, token})
	}
	return thresholds, nil
}

func rowsNumber(value any, place string, low, high int64) (uint16, *SquadError) {
	if number, ok := value.(int64); ok && number >= low && number <= high {
		return uint16(number), nil
	}
	return 0, invalidConfig("`" + place + "` must be " + strconv.FormatInt(low, 10) + "-" + strconv.FormatInt(high, 10) + ".")
}

func rowsWidth(value any, place string) (*Basis, *SquadError) {
	if _, ok := value.(int64); ok {
		width, err := rowsNumber(value, place, 1, maxWidth)
		if err != nil {
			return nil, err
		}
		return &Basis{Cells: int(width)}, nil
	}
	if text, ok := value.(string); ok {
		if digits, ok := strings.CutSuffix(text, "%"); ok && digits != "" && digits[0] != '0' && strings.Trim(digits, "0123456789") == "" {
			if percent, err := strconv.ParseUint(digits, 10, 8); err == nil && percent >= 1 && percent <= 100 {
				return &Basis{Percent: uint8(percent)}, nil
			}
		}
	}
	return nil, invalidConfig("`" + place + "` must be 1-" + strconv.Itoa(maxWidth) + " cells or a percentage 1%-100%.")
}

func rowsOverflow(settings *TOMLTable, place string) (*Overflow, *SquadError) {
	var mode *string
	if item := settings.Get("overflow"); item != nil {
		text, ok := item.(string)
		if !ok {
			return nil, invalidConfig("`" + place + ".overflow` must be ellipsis or wrap.")
		}
		mode = &text
	}
	var maxLinesSet *uint16
	if item := settings.Get("max_lines"); item != nil {
		n, err := rowsNumber(item, place+".max_lines", 1, 8)
		if err != nil {
			return nil, err
		}
		maxLinesSet = &n
	}
	switch {
	case mode == nil && maxLinesSet == nil:
		return nil, nil
	case mode != nil && *mode == "wrap":
		lines := uint8(2)
		if maxLinesSet != nil {
			lines = uint8(*maxLinesSet)
		}
		return &Overflow{Wrap: true, MaxLines: lines}, nil
	case (mode == nil || *mode == "ellipsis") && maxLinesSet != nil:
		return nil, invalidConfig("`" + place + ".max_lines` requires overflow = wrap.")
	case *mode == "ellipsis":
		return &Overflow{}, nil
	}
	return nil, invalidConfig("`" + place + ".overflow` must be ellipsis or wrap.")
}

// TokenWindow is a token-rate window in milliseconds.
type TokenWindow uint64

var defaultTokenWindows = [3]TokenWindow{60_000, 300_000, 3_600_000}

func parseTokenWindow(value string) (TokenWindow, bool) {
	scale := uint64(60_000)
	number, ok := strings.CutSuffix(value, "m")
	if !ok {
		if number, ok = strings.CutSuffix(value, "h"); !ok {
			return 0, false
		}
		scale = 3_600_000
	}
	if number == "" || strings.Trim(number, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.ParseUint(number, 10, 64)
	if err != nil || n > 86_400_000/scale {
		return 0, false
	}
	ms := n * scale
	return TokenWindow(ms), ms >= 60_000 && ms <= 86_400_000
}

// Label is 1m, 5m or 1h.
func (w TokenWindow) Label() string {
	if w >= 3_600_000 && w%3_600_000 == 0 {
		return strconv.FormatUint(uint64(w)/3_600_000, 10) + "h"
	}
	return strconv.FormatUint(uint64(w)/60_000, 10) + "m"
}

// TokenRate is the board's token-rate setting.
type TokenRate struct {
	Enabled       bool
	Every         time.Duration
	ReducedMotion bool
	Window        TokenWindow
	Windows       [3]TokenWindow
}

// TokenWindows reads board.tok then squad.<name>.board.tok.
func (c *Config) TokenWindows(squad string) ([3]TokenWindow, string, *SquadError) {
	windows, source := defaultTokenWindows, "default"
	own, err := c.squadTable(squad)
	if err != nil {
		return windows, "", err
	}
	global, _ := TableLike(c.document.Get("board"))
	squadBoard, _ := TableLike(own.Get("board"))
	for _, layer := range []struct {
		item  any
		place string
	}{{global.Get("tok"), "board.tok"}, {squadBoard.Get("tok"), "squad." + squad + ".board.tok"}} {
		if layer.item == nil {
			continue
		}
		text, ok := layer.item.(string)
		parts := strings.Split(text, "/")
		var parsed [3]TokenWindow
		ok = ok && len(parts) == 3
		for i := 0; ok && i < 3; i++ {
			parsed[i], ok = parseTokenWindow(parts[i])
		}
		if !ok || !(parsed[0] < parsed[1] && parsed[1] < parsed[2]) {
			return windows, "", invalidConfig("`" + layer.place + "` needs three distinct ascending whole m/h durations from 1m through 24h (for example 1m/5m/60m).")
		}
		windows, source = parsed, layer.place
	}
	return windows, source, nil
}

// refreshSetting is config.rs refresh: "off" (nil) or 1s-60m in s/m.
func refreshSetting(value any, place string) (*time.Duration, *SquadError) {
	wrong := invalidConfig("`" + place + "` must be \"off\" or 1s-60m, such as \"5s\" or \"1m\".")
	text, ok := value.(string)
	if !ok {
		return nil, wrong
	}
	if text == "off" {
		return nil, nil
	}
	d, ok := configDuration(text, "sm")
	if !ok || d < time.Second || d > time.Hour {
		return nil, wrong
	}
	return &d, nil
}

// TokenRate layers the team preset, board.token_rate and the squad's own.
func (c *Config) TokenRate(squad string) (TokenRate, *SquadError) {
	settings := TokenRate{Every: 5 * time.Second, Window: defaultTokenWindows[0], Windows: defaultTokenWindows}
	own, err := c.squadTable(squad)
	if err != nil {
		return settings, err
	}
	layout, err := c.Layout(squad)
	if err != nil {
		return settings, err
	}
	var preset any
	if layout == LayoutTeam {
		board, _ := TableLike(presetTable(teamPreset, "team").Get("board"))
		preset = board.Get("token_rate")
	}
	global, _ := TableLike(c.document.Get("board"))
	squadBoard, _ := TableLike(own.Get("board"))
	for _, layer := range []struct {
		item  any
		place string
	}{{preset, "team.board.token_rate"}, {global.Get("token_rate"), "board.token_rate"}, {squadBoard.Get("token_rate"), "squad." + squad + ".board.token_rate"}} {
		if layer.item == nil {
			continue
		}
		table, ok := TableLike(layer.item)
		if !ok {
			return settings, invalidConfig("`" + layer.place + "` must be a table.")
		}
		for _, key := range table.Keys() {
			item := table.Get(key)
			switch key {
			case "enabled", "reduced_motion":
				value, ok := item.(bool)
				if !ok {
					return settings, invalidConfig("`" + layer.place + "." + key + "` must be a boolean.")
				}
				if key == "enabled" {
					settings.Enabled = value
				} else {
					settings.ReducedMotion = value
				}
			case "window":
				text, _ := item.(string)
				window, ok := parseTokenWindow(text)
				if !ok {
					return settings, invalidConfig("`" + layer.place + ".window` must be a whole m/h duration from 1m through 24h.")
				}
				settings.Window = window
			case "every":
				every, err := refreshSetting(item, layer.place+".every")
				if err != nil {
					return settings, err
				}
				if every == nil || *every < 5*time.Second || *every > 10*time.Second {
					return settings, invalidConfig("`" + layer.place + ".every` must be 5s through 10s.")
				}
				settings.Every = *every
			default:
				return settings, invalidConfig("`" + layer.place + "." + key + "` is not a token-rate setting.")
			}
		}
	}
	windows, _, err := c.TokenWindows(squad)
	if err != nil {
		return settings, err
	}
	settings.Windows = windows
	available := false
	for _, w := range windows {
		available = available || w == settings.Window
	}
	if !available {
		settings.Window = windows[0]
	}
	return settings, nil
}

// readRowsWithWindows is rows.rs read_with_windows.
func readRowsWithWindows(squad *TOMLTable, name string, windows [3]TokenWindow) (Rows, *SquadError) {
	rowsItem, columnsItem := squad.Get("rows"), squad.Get("columns")
	var result Rows
	var err *SquadError
	switch {
	case rowsItem != nil && columnsItem != nil:
		return Rows{}, invalidConfig("`squad." + name + "` sets both `rows` and `columns`; keep `rows`.")
	case rowsItem != nil:
		fields, _ := TableLike(squad.Get("fields"))
		provided := func(field string) bool { return fields.Get(field) != nil }
		result, err = readRowsTable(rowsItem, "squad."+name+".rows", provided, windows)
	case columnsItem != nil:
		result, err = readLegacyColumns(columnsItem, "squad."+name+".columns")
	default:
		result = presetRows()
	}
	if err != nil {
		return Rows{}, err
	}
	covered := result.CoveredTracks()
	percent := 0
	for i := 0; i < covered && i < len(result.Columns); i++ {
		if width := result.Columns[i].Width; width != nil {
			percent += int(width.Percent)
		}
	}
	if percent > 100 {
		return Rows{}, invalidConfig("`squad." + name + "` configured column percentages must total at most 100%.")
	}
	board, _ := TableLike(squad.Get("board"))
	if item := board.Get("hidden_columns"); item != nil {
		place := "squad." + name + ".board.hidden_columns"
		list, ok := item.([]any)
		if !ok {
			return Rows{}, invalidConfig("`" + place + "` must list column names.")
		}
		for index, entry := range list {
			field, ok := entry.(string)
			found := false
			for i := 0; ok && i < covered && i < len(result.Columns); i++ {
				found = found || result.Columns[i].Field == field
			}
			if !found {
				return Rows{}, unknownColumn(place, entry, result.Columns[:min(covered, len(result.Columns))])
			}
			if containsString(result.HiddenColumns, field) {
				return Rows{}, invalidConfig("`" + place + "[" + strconv.Itoa(index) + "]` repeats `" + field + "`.")
			}
			result.HiddenColumns = append(result.HiddenColumns, field)
		}
		if len(result.HiddenColumns) == covered {
			return Rows{}, invalidConfig("`" + place + "` must leave at least one covered track visible.")
		}
	}
	return result, nil
}

func unknownColumn(place string, entry any, columns []Column) *SquadError {
	names := make([]string, len(columns))
	for i, column := range columns {
		names[i] = column.Field
	}
	return invalidConfig("`" + place + "`: there is no column " + Encode(entry) + ". The columns are " + strings.Join(names, ", ") + ".")
}

func readRowsTable(item any, place string, provided func(string) bool, windows [3]TokenWindow) (Rows, *SquadError) {
	table, ok := TableLike(item)
	if !ok {
		return Rows{}, invalidConfig("`" + place + "` must be a table.")
	}
	for _, key := range table.Keys() {
		if key != "columns" && key != "lines" {
			return Rows{}, invalidConfig("`" + place + "." + key + "` is not a rows setting.")
		}
	}
	var list []*TOMLTable
	listed := false
	switch typed := table.Get("columns").(type) {
	case []any:
		listed = true
		for _, entry := range typed {
			t, _ := inlineTable(entry)
			list = append(list, t)
		}
	case TOMLArrayOfTables:
		listed = true
		list = typed
	}
	if !listed || len(list) < 1 || len(list) > maxColumns {
		return Rows{}, invalidConfig("`" + place + ".columns` must list 1-" + strconv.Itoa(maxColumns) + " columns.")
	}
	var columns []Column
	for index, settings := range list {
		here := place + ".columns[" + strconv.Itoa(index) + "]"
		if settings == nil {
			return Rows{}, invalidConfig("`" + here + "` must be a table.")
		}
		column, err := readColumn(settings, here, provided)
		if err != nil {
			return Rows{}, err
		}
		if window, ok := column.From.Window(); ok && settings.Get("title") == nil {
			column.Title = windows[window].Label()
		}
		for _, known := range columns {
			if known.Field == column.Field {
				return Rows{}, invalidConfig("`" + here + ".name` repeats the column `" + column.Field + "`.")
			}
		}
		columns = append(columns, column)
	}
	var lines [][]Cell
	if item := table.Get("lines"); item == nil {
		lines = withOneLine(columns).Lines
	} else {
		var err *SquadError
		if lines, err = readLines(item, place+".lines", len(columns)); err != nil {
			return Rows{}, err
		}
	}
	return Rows{Columns: columns, Lines: lines}, nil
}

func readColumn(settings *TOMLTable, here string, provided func(string) bool) (Column, *SquadError) {
	name, ok := settings.Get("name").(string)
	if !ok || !configFieldName(name) {
		return Column{}, invalidConfig("`" + here + ".name` must be a field name.")
	}
	column := newColumn(name, nil)
	var err *SquadError
	for _, key := range settings.Keys() {
		value, place := settings.Get(key), here+"."+key
		switch key {
		case "name", "overflow", "max_lines":
		case "title":
			column.Title, err = rowsTitle(value, place)
		case "width":
			column.Width, err = rowsWidth(value, place)
		case "min", "max":
			low := int64(0)
			if key == "max" {
				low = 1
			}
			var n uint16
			if n, err = rowsNumber(value, place, low, maxWidth); err == nil {
				if key == "min" {
					column.Min = &n
				} else {
					column.Max = &n
				}
			}
		case "grow":
			column.Grow, err = rowsNumber(value, place, 0, 100)
		case "priority":
			var n uint16
			if n, err = rowsNumber(value, place, 1, 100); err == nil {
				column.Priority = &n
			}
		case "align":
			switch value {
			case "left":
				column.Align = clistyle.AlignLeft
			case "right":
				column.Align = clistyle.AlignRight
			case "center":
				column.Align = clistyle.AlignCenter
			default:
				err = invalidConfig("`" + place + "` must be left, right or center.")
			}
		case "truncate":
			switch value {
			case "end":
				column.Truncate = clistyle.TruncateEnd
			case "middle":
				column.Truncate = clistyle.TruncateMiddle
			default:
				err = invalidConfig("`" + place + "` must be end or middle.")
			}
		case "from":
			path, _ := value.(string)
			source, ok := parseColumnSource(path, configFieldName, provided)
			if _, isText := value.(string); !isText || !ok {
				err = invalidConfig("`" + place + "` must be one of: " + sourcePaths + ".")
			}
			column.From = source
		case "format":
			text, _ := value.(string)
			format, ok := parseFormat(text)
			if !ok {
				err = invalidConfig("`" + place + "` must be text, tokens, age or count.")
			}
			column.Format = format
		case "color":
			column.Color, err = readThresholds(value, place)
		default:
			err = invalidConfig("`" + here + "." + key + "` is not a column setting.")
		}
		if err != nil {
			return Column{}, err
		}
	}
	if column.Source() != nil && containsString(ownFields, column.Field) {
		return Column{}, invalidConfig("`" + here + ".name` `" + column.Field + "` is a field Squad reads itself; give a column with `from` or `format` another name.")
	}
	consistent := column.Min == nil || column.Max == nil || *column.Min <= *column.Max
	if width := column.Width; consistent && width != nil && width.Percent == 0 {
		consistent = (column.Min == nil || int(*column.Min) <= width.Cells) && (column.Max == nil || width.Cells <= int(*column.Max))
	}
	if !consistent {
		return Column{}, invalidConfig("`" + here + "` needs min <= width <= max.")
	}
	if column.Overflow, err = rowsOverflow(settings, here); err != nil {
		return Column{}, err
	}
	return column, nil
}

func readLines(item any, place string, columns int) ([][]Cell, *SquadError) {
	lines, ok := item.([]any)
	if !ok || len(lines) < 1 || len(lines) > maxLines {
		return nil, invalidConfig("`" + place + "` must list 1-" + strconv.Itoa(maxLines) + " lines.")
	}
	var out [][]Cell
	for index, line := range lines {
		here := place + "[" + strconv.Itoa(index) + "]"
		entries, ok := line.([]any)
		if !ok || len(entries) == 0 {
			return nil, invalidConfig("`" + here + "` must list at least one cell.")
		}
		var cells []Cell
		span := 0
		for position, entry := range entries {
			cell, err := readCell(entry, here+"["+strconv.Itoa(position)+"]", columns)
			if err != nil {
				return nil, err
			}
			cells = append(cells, cell)
			span += cell.Span
		}
		if span > columns {
			return nil, invalidConfig("`" + here + "` spans more than the " + strconv.Itoa(columns) + " columns.")
		}
		out = append(out, cells)
	}
	return out, nil
}

func allRoleNames() string {
	var names []string
	for role := clistyle.RoleText; role <= clistyle.RoleConversation; role++ {
		names = append(names, role.String())
	}
	return strings.Join(names, ", ")
}

func readCell(value any, here string, columns int) (Cell, *SquadError) {
	if field, ok := value.(string); ok {
		switch {
		case field == "":
			return Cell{Span: 1}, nil
		case configFieldName(field):
			return Cell{Field: &field, Span: 1}, nil
		}
		return Cell{}, invalidConfig("`" + here + "` must be a field name or \"\".")
	}
	table, ok := inlineTable(value)
	if !ok {
		return Cell{}, invalidConfig("`" + here + "` must be a field name or a table.")
	}
	cell := Cell{Span: 1}
	for _, key := range table.Keys() {
		value := table.Get(key)
		switch key {
		case "field":
			field, ok := value.(string)
			if !ok || !configFieldName(field) {
				return Cell{}, invalidConfig("`" + here + ".field` must be a field name.")
			}
			cell.Field = &field
		case "span":
			span, ok := value.(int64)
			if !ok || span < 1 || span > int64(columns) {
				return Cell{}, invalidConfig("`" + here + ".span` must be 1-" + strconv.Itoa(columns) + ".")
			}
			cell.Span = int(span)
		case "token":
			name, _ := value.(string)
			role, ok := clistyle.ParseRole(name)
			if _, isText := value.(string); !isText || !ok {
				return Cell{}, invalidConfig("`" + here + ".token` must be a semantic theme token: " + allRoleNames() + ".")
			}
			cell.Token = &role
		default:
			return Cell{}, invalidConfig("`" + here + "." + key + "` is not a cell setting.")
		}
	}
	return cell, nil
}

func readLegacyColumns(item any, place string) (Rows, *SquadError) {
	table, ok := TableLike(item)
	if !ok {
		return Rows{}, invalidConfig("`" + place + "` must be a table.")
	}
	defaults := presetRows().Columns
	var show []string
	if item := table.Get("show"); item == nil {
		for _, column := range defaults {
			show = append(show, column.Field)
		}
	} else {
		fields, ok := item.([]any)
		if !ok || len(fields) < 1 || len(fields) > maxColumns {
			return Rows{}, invalidConfig("`" + place + ".show` must list 1-12 fields.")
		}
		for _, entry := range fields {
			field, ok := entry.(string)
			if !ok || !configFieldName(field) {
				return Rows{}, invalidConfig("`" + place + ".show` entries are field names.")
			}
			show = append(show, field)
		}
	}
	for _, key := range table.Keys() {
		if key != "show" && !containsString(show, key) {
			return Rows{}, invalidConfig("`" + place + "." + key + "` configures a column that is not shown.")
		}
	}
	var columns []Column
	for _, field := range show {
		var preset *Column
		for i := range defaults {
			if defaults[i].Field == field {
				preset = &defaults[i]
			}
		}
		title, width := strings.ToUpper(field), (*Basis)(nil)
		if preset != nil {
			title, width = preset.Title, preset.Width
		}
		column := sizedColumn(field, title, width)
		if preset != nil {
			column.Priority = preset.Priority
		} else {
			column.Priority = nil
		}
		if item := table.Get(field); item != nil {
			settings, ok := TableLike(item)
			if !ok {
				return Rows{}, invalidConfig("`" + place + "." + field + "` must be a table.")
			}
			for _, key := range settings.Keys() {
				here := place + "." + field + "." + key
				var err *SquadError
				switch key {
				case "title":
					column.Title, err = rowsTitle(settings.Get(key), here)
				case "overflow", "max_lines":
				case "width":
					column.Width, err = rowsWidth(settings.Get(key), here)
					column.Grow = 0
				default:
					err = invalidConfig("`" + place + "." + field + "." + key + "` is not a column setting.")
				}
				if err != nil {
					return Rows{}, err
				}
			}
			var err *SquadError
			if column.Overflow, err = rowsOverflow(settings, place+"."+field); err != nil {
				return Rows{}, err
			}
		}
		columns = append(columns, column)
	}
	return withOneLine(columns), nil
}

// Rows reads a squad's rows: preset settings, then the token-rate window.
func (c *Config) Rows(squad string) (Rows, *SquadError) {
	rate, err := c.TokenRate(squad)
	if err != nil {
		return Rows{}, err
	}
	settings, err := c.presetSettings(squad)
	if err != nil {
		return Rows{}, err
	}
	rows, err := readRowsWithWindows(settings, squad, rate.Windows)
	if err != nil {
		return Rows{}, err
	}
	if rate.Enabled {
		selected := 0
		for i, window := range rate.Windows {
			if window == rate.Window {
				selected = i
				break
			}
		}
		rows.selectWindow(selected)
	} else {
		for _, column := range rows.Columns {
			if _, ok := column.From.Window(); ok && !containsString(rows.HiddenColumns, column.Field) {
				rows.HiddenColumns = append(rows.HiddenColumns, column.Field)
			}
		}
	}
	return rows, nil
}

func leadsRows() Rows {
	return withOneLine([]Column{
		sizedColumn("squad", "SQUAD", &Basis{Cells: 14}),
		sizedColumn("member", "LEAD", &Basis{Cells: 14}),
		sizedColumn("state", "STATE", &Basis{Cells: 10}),
		sizedColumn("task", "TASK", nil),
	})
}

func overviewRows() Rows {
	return withOneLine([]Column{
		sizedColumn("squad", "SQUAD", &Basis{Cells: 14}),
		sizedColumn("lead", "LEAD", &Basis{Cells: 14}),
		sizedColumn("members", "MEMBERS", &Basis{Cells: 8}),
		sizedColumn("waiting", "WAITING", &Basis{Cells: 8}),
		sizedColumn("blocked", "BLOCKED", nil),
	})
}
