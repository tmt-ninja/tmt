package colabschema

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

const (
	maxBlocks          = 2048
	blockPropsBytes    = 8 * 1024
	blockTextBytes     = 64 * 1024
	blockCellBytes     = 4 * 1024
	blockRowCells      = 64
	blockTableRows     = 512
	blockTableColumns  = 32
	blockDocumentBytes = 4 * 1024 * 1024
	questionRounds     = 10
	questionPropsBytes = 80 * 1024
	questionDescBytes  = 2000
	maxPosBytes        = 64
	blockRoot          = "root"
	blockRow           = "row"
)

type propCheck func(any) bool

type blockType struct {
	hasText bool
	rich    bool
	props   map[string]propCheck
}

func propBool(value any) bool { _, ok := value.(bool); return ok }

func propEnum(allowed ...string) propCheck {
	return func(value any) bool {
		text, ok := value.(string)
		return ok && slices.Contains(allowed, text)
	}
}

func propInt(low, high uint64) propCheck {
	return func(value any) bool {
		n, ok := jsonUint(value)
		return ok && n >= low && n <= high
	}
}

func propText(maxBytes int) propCheck {
	return func(value any) bool {
		_, ok := plainProjectionText(value, maxBytes)
		return ok
	}
}

func propDate(value any) bool {
	text, ok := value.(string)
	return ok && validDate(text)
}

func propID(value any) bool {
	_, ok := generatedProjectionID(value)
	return ok
}

var indentProp = propInt(0, 2)

// blockTypes is the native BLOCK_TYPES table: each insertable type, its text
// and its props. A table's rows are blocks of type `row`, checked apart.
var blockTypes = map[string]blockType{
	"paragraph": {true, true, map[string]propCheck{"tone": propEnum("default", "muted")}},
	"quote":     {true, true, map[string]propCheck{}},
	"divider":   {false, false, map[string]propCheck{}},
	"heading": {true, true, map[string]propCheck{
		"level": propInt(2, 3), "progress": propEnum("done", "off"), "topic": propBool,
		"code": validTopicCode,
	}},
	"list": {true, true, map[string]propCheck{"style": propEnum("bullet", "number"), "indent": indentProp}},
	"todo": {true, true, map[string]propCheck{
		"checked": propBool, "assignee": propText(128), "due": propDate, "thread": propID, "indent": indentProp,
	}},
	"table": {false, false, map[string]propCheck{
		"label": propText(256), "columns": validColumns, "header": propBool, "density": propEnum("roomy", "compact"),
	}},
	"card": {false, false, map[string]propCheck{
		"variant": propEnum("card", "section"), "title": propText(256), "meta": propText(128),
		"collapsible": propBool, "collapsed": propBool,
	}},
	"question": {true, false, map[string]propCheck{
		"kind": propEnum("single", "multiple", "short"), "description": validQuestionDescription,
		"agent": propText(128), "choices": validChoices, "other": propBool, "otherMax": propInt(1, 2000),
		"state": propEnum("waiting", "answered", "dismissed"), "answer": propText(2000),
		"round": propInt(2, questionRounds), "rounds": validRounds,
	}},
	"callout": {true, true, map[string]propCheck{
		"tone": propEnum("working", "waiting", "review", "blocked"), "label": propText(64), "heading": propText(256),
	}},
	"code": {true, false, map[string]propCheck{"language": propText(32), "filename": propText(256)}},
	"image": {false, false, map[string]propCheck{
		"images": validImages, "files": validFiles, "layout": propEnum("carousel", "grid", "single"),
		"size": propEnum("s", "m", "l"), "variant": propEnum("image", "file"),
	}},
	"mockup": {false, false, map[string]propCheck{
		"system": propText(64), "lock": propText(64), "preset": propEnum("auto", "390", "1440", "custom"),
		"width": propInt(1, 4000), "theme": propEnum("light", "dark", "both"), "height": propInt(0, 100_000),
		"toolbarLabels": propText(512), "markup": validMarkup, "screens": validScreens,
		"layout": propEnum("carousel", "grid", "single"),
	}},
	"work-bundle": {false, false, map[string]propCheck{
		"page": propID, "number": propInt(1, 1<<32-1), "work": propText(2000), "editable": propBool,
		"tickets": validTickets,
	}},
	"page-view": {false, false, map[string]propCheck{
		"label": propText(128), "rows": validViewRows, "filters": validFilters, "columns": validColumnNames,
		"sort": propEnum("updated", "title"), "limit": propInt(1, 200),
		"groupBy": propEnum("state", "project", "owner", "none"),
		"state":   propEnum("auto", "loading", "empty", "error"),
		"density": propEnum("compact", "comfortable"), "selected": propText(128), "selectable": propBool,
	}},
	"chart": {false, false, map[string]propCheck{
		"kind": propEnum("bar", "stacked-bar", "meter"), "title": validChartTitle, "categories": validCategories,
		"series": validChartSeries, "max": propInt(1, 9_007_199_254_740_991), "decimals": propInt(0, 3),
	}},
	"diagram": {true, false, map[string]propCheck{"title": propText(128)}},
}

func propsBytes(kind string) int {
	switch kind {
	case "mockup":
		return 72 * 1024
	case "question":
		return questionPropsBytes
	case "image", "page-view":
		return 32 * 1024
	default:
		return blockPropsBytes
	}
}

// ValidateBlocks admits a page of blocks' `blocks` root: at most maxBlocks
// entries with tombstones, each valid in its place, no table over its rows,
// topic codes unique and derived from their block, within the document size.
func ValidateBlocks(value any) error {
	all, ok := value.(map[string]any)
	if !ok || len(all) > maxBlocks {
		return ErrInvalid
	}
	rows := make(map[string]int)
	codes := make(map[string]bool)
	for key, block := range all {
		if !colabmodel.ValidGeneratedID(key) || !validBlock(key, block, all) {
			return ErrInvalid
		}
		fields := block.(map[string]any)
		props, _ := fields["props"].(map[string]any)
		if code, ok := props["code"].(string); ok {
			if !strings.HasPrefix(topicDigits(key), code[2:]) || codes[code] {
				return ErrInvalid
			}
			codes[code] = true
		}
		if fields["type"] == blockRow {
			parent, _ := fields["parent"].(string)
			rows[parent]++
			if rows[parent] > blockTableRows {
				return ErrInvalid
			}
		}
	}
	if !projectionWithinBytes(all, blockDocumentBytes) {
		return ErrInvalid
	}
	return nil
}

func validBlock(key string, value any, all map[string]any) bool {
	block, ok := closedObject(value, []string{"type", "parent", "pos", "props"}, []string{"text", "cells", "deleted"})
	if !ok {
		return false
	}
	kind, typed := block["type"].(string)
	parent, parented := block["parent"].(string)
	pos, positioned := block["pos"].(string)
	if !typed || !parented || !positioned || parent == key || !validPos(pos) {
		return false
	}
	if deleted, found := block["deleted"]; found {
		if _, ok := jsonUint(deleted); !ok || !validProjectionMillis(deleted) {
			return false
		}
	}
	var parentType string
	if p, ok := all[parent].(map[string]any); ok {
		parentType, _ = p["type"].(string)
	}
	if kind == blockRow {
		props, ok := block["props"].(map[string]any)
		if !ok || len(props) != 0 || has(block, "text") || parentType != "table" {
			return false
		}
		cells, ok := block["cells"].(map[string]any)
		if !ok || len(cells) > blockRowCells {
			return false
		}
		for column, cell := range cells {
			if !validColumnID(column) || !validTextValue(cell, true, blockCellBytes) {
				return false
			}
		}
		return true
	}
	spec, known := blockTypes[kind]
	if !known || has(block, "cells") {
		return false
	}
	if parent != blockRoot && (parentType != "card" || kind == "card") {
		return false
	}
	if !validProps(kind, block["props"]) {
		return false
	}
	text, hasText := block["text"]
	switch {
	case spec.hasText && hasText:
		return validTextValue(text, spec.rich, blockTextBytes)
	case !spec.hasText && !hasText:
		return true
	default:
		return false
	}
}

// validProps checks only keys of the type's schema, each valid, within the
// type's size, and the cross-prop rules of mockups, topics, work cards,
// charts and question rounds.
func validProps(kind string, value any) bool {
	props, ok := value.(map[string]any)
	if !ok || !projectionWithinBytes(props, propsBytes(kind)) {
		return false
	}
	schema := blockTypes[kind].props
	for key, value := range props {
		check, known := schema[key]
		if !known || !check(value) {
			return false
		}
	}
	switch kind {
	case "mockup":
		return has(props, "markup") != has(props, "screens")
	case "heading":
		if props["topic"] == true {
			level, found := props["level"]
			n, ok := jsonUint(level)
			return !found || ok && n == 2
		}
	case "work-bundle":
		return has(props, "page")
	case "chart":
		return validChart(props)
	case "question":
		round := uint64(1)
		if value, found := props["round"]; found {
			round, _ = jsonUint(value)
		}
		var rounds uint64
		if list, ok := props["rounds"].([]any); ok {
			rounds = uint64(len(list))
		}
		return round == rounds+1
	}
	return true
}

// jsonUint is serde_json's as_u64: an integer literal, never a fraction or exponent.
func jsonUint(value any) (uint64, bool) {
	switch number := value.(type) {
	case interface{ String() string }:
		return parseUintLiteral(number.String())
	case uint64:
		return number, true
	case int64:
		return uint64(number), number >= 0
	}
	return 0, false
}

func parseUintLiteral(text string) (uint64, bool) {
	if text == "" || len(text) > 20 {
		return 0, false
	}
	var n uint64
	for i := range len(text) {
		digit := uint64(text[i] - '0')
		if text[i] < '0' || text[i] > '9' || n > (1<<64-1-digit)/10 {
			return 0, false
		}
		n = n*10 + digit
	}
	return n, true
}

func validDate(value string) bool {
	if len(value) != 10 || value[4] != '-' || value[7] != '-' {
		return false
	}
	for i := range len(value) {
		if i != 4 && i != 7 && (value[i] < '0' || value[i] > '9') {
			return false
		}
	}
	month := value[5:7]
	day := int(value[8]-'0')*10 + int(value[9]-'0')
	return month >= "01" && month <= "12" && day >= 1 && day <= 31
}

func validPos(value string) bool {
	if value == "" || len(value) > maxPosBytes || value[len(value)-1] == '0' {
		return false
	}
	for i := range len(value) {
		b := value[i]
		if !(b >= '0' && b <= '9' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z') {
			return false
		}
	}
	return true
}

func list(value any, maximum int) ([]any, bool) {
	items, ok := value.([]any)
	return items, ok && len(items) <= maximum
}

func nonemptyText(value any, maxBytes int) (string, bool) {
	text, ok := plainProjectionText(value, maxBytes)
	return text, ok && text != ""
}

func multilineText(value any, maxBytes int) bool {
	text, ok := value.(string)
	return ok && len(text) <= maxBytes &&
		strings.IndexFunc(text, func(r rune) bool { return unicode.IsControl(r) && r != '\n' }) == -1
}

func validColumnID(value string) bool {
	if len(value) < 1 || len(value) > 32 {
		return false
	}
	for i := range len(value) {
		b := value[i]
		if !(b >= '0' && b <= '9' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b == '_' || b == '-') {
			return false
		}
	}
	return true
}

func validColumns(value any) bool {
	columns, ok := list(value, blockTableColumns)
	if !ok {
		return false
	}
	seen := make(map[string]bool, len(columns))
	for _, value := range columns {
		column, ok := closedObject(value, []string{"id", "name"}, []string{"width", "hideNarrow"})
		if !ok {
			return false
		}
		id, ok := column["id"].(string)
		if !ok || !validColumnID(id) || seen[id] {
			return false
		}
		seen[id] = true
		if _, ok := nonemptyText(column["name"], 128); !ok {
			return false
		}
		if width, found := column["width"]; found && width != "auto" && width != "narrow" {
			return false
		}
		if hide, found := column["hideNarrow"]; found && !propBool(hide) {
			return false
		}
	}
	return true
}

func validQuestionDescription(value any) bool { return multilineText(value, questionDescBytes) }

// validRounds is a question's earlier rounds (#7452): at most nine, numbered
// 1, 2, … in order, each as it was asked.
func validRounds(value any) bool {
	rounds, ok := list(value, questionRounds-1)
	if !ok || len(rounds) == 0 {
		return false
	}
	for index, value := range rounds {
		round, ok := closedObject(value, []string{"round", "title", "kind"}, []string{"choices", "other", "description"})
		if !ok {
			return false
		}
		if n, ok := jsonUint(round["round"]); !ok || n != uint64(index)+1 {
			return false
		}
		title, ok := nonemptyText(round["title"], blockTextBytes)
		if !ok || strings.TrimSpace(title) == "" || utf8.RuneCountInString(title) > questionTitlePoints {
			return false
		}
		if !propEnum("single", "multiple", "short")(round["kind"]) {
			return false
		}
		if choices, found := round["choices"]; found && !validChoices(choices) {
			return false
		}
		if other, found := round["other"]; found && !propBool(other) {
			return false
		}
		if description, found := round["description"]; found && !validQuestionDescription(description) {
			return false
		}
	}
	return true
}

func validChoices(value any) bool {
	choices, ok := list(value, 20)
	if !ok {
		return false
	}
	for _, choice := range choices {
		if _, ok := nonemptyText(choice, 256); !ok {
			return false
		}
	}
	return true
}

func validImages(value any) bool {
	images, ok := list(value, 100)
	if !ok {
		return false
	}
	for _, value := range images {
		image, ok := closedObject(value, []string{"src"}, []string{"alt", "caption", "tag", "filename", "status"})
		if !ok {
			return false
		}
		src, ok := nonemptyText(image["src"], 2048)
		if !ok || !imageSource(src) {
			return false
		}
		for _, key := range []string{"alt", "caption", "tag", "filename"} {
			if value, found := image[key]; found {
				if _, ok := plainProjectionText(value, 1024); !ok {
					return false
				}
			}
		}
		if status, found := image["status"]; found && status != "loading" && status != "error" {
			return false
		}
	}
	return true
}

func validFiles(value any) bool {
	files, ok := list(value, 100)
	if !ok {
		return false
	}
	for _, value := range files {
		file, ok := closedObject(value, []string{"name"}, []string{"size", "type", "href"})
		if !ok {
			return false
		}
		if _, ok := nonemptyText(file["name"], 256); !ok {
			return false
		}
		for key, maximum := range map[string]int{"size": 32, "type": 128} {
			if value, found := file[key]; found {
				if _, ok := plainProjectionText(value, maximum); !ok {
					return false
				}
			}
		}
		if value, found := file["href"]; found {
			href, ok := plainProjectionText(value, 2048)
			if !ok || !fileHref(href) {
				return false
			}
		}
	}
	return true
}

func validTickets(value any) bool {
	tickets, ok := list(value, 20)
	if !ok {
		return false
	}
	for _, value := range tickets {
		ticket, ok := closedObject(value, []string{"label", "href"}, nil)
		if !ok {
			return false
		}
		if _, ok := nonemptyText(ticket["label"], 128); !ok {
			return false
		}
		href, ok := plainProjectionText(ticket["href"], 2048)
		if !ok || !strings.HasPrefix(href, "https://github.com/") {
			return false
		}
	}
	return true
}

func validViewRows(value any) bool {
	rows, ok := list(value, 200)
	return ok && projectionWithinBytes(rows, 24*1024) && rowShape(rows, 0)
}

// rowShape admits strings, integers, booleans, arrays and objects of bounded
// depth: no fraction and no null.
func rowShape(value any, depth int) bool {
	if depth > 4 {
		return false
	}
	switch value := value.(type) {
	case string:
		return len(value) <= 1024 && strings.IndexFunc(value, unicode.IsControl) == -1
	case bool:
		return true
	case []any:
		for _, item := range value {
			if !rowShape(item, depth+1) {
				return false
			}
		}
		return true
	case map[string]any:
		for key, item := range value {
			if len(key) > 64 || !rowShape(item, depth+1) {
				return false
			}
		}
		return true
	case nil:
		return false
	default:
		_, ok := jsonUint(value)
		return ok
	}
}

func validFilters(value any) bool {
	filters, ok := list(value, 20)
	if !ok {
		return false
	}
	for _, value := range filters {
		filter, ok := closedObject(value, []string{"field", "value"}, nil)
		if !ok || !propEnum("project", "state", "owner")(filter["field"]) {
			return false
		}
		if _, ok := plainProjectionText(filter["value"], 128); !ok {
			return false
		}
	}
	return true
}

func validColumnNames(value any) bool {
	names, ok := list(value, 32)
	if !ok {
		return false
	}
	for _, name := range names {
		if _, ok := nonemptyText(name, 64); !ok {
			return false
		}
	}
	return true
}

func validChartTitle(value any) bool { _, ok := nonemptyText(value, 128); return ok }

func validCategories(value any) bool {
	items, ok := list(value, 60)
	if !ok || len(items) == 0 {
		return false
	}
	for _, item := range items {
		if _, ok := nonemptyText(item, 64); !ok {
			return false
		}
	}
	return true
}

// validChartSeries is one to eight series, each a name and whole numbers or
// nulls, one per category.
func validChartSeries(value any) bool {
	items, ok := list(value, 8)
	if !ok || len(items) == 0 {
		return false
	}
	for _, value := range items {
		series, ok := closedObject(value, []string{"name", "values"}, nil)
		if !ok {
			return false
		}
		if _, ok := nonemptyText(series["name"], 64); !ok {
			return false
		}
		values, ok := list(series["values"], 60)
		if !ok {
			return false
		}
		for _, value := range values {
			if value == nil {
				continue
			}
			if _, ok := browserInteger(value); !ok {
				return false
			}
		}
	}
	return true
}

func validChart(props map[string]any) bool {
	if !hasAll(props, "kind", "title", "categories", "series") {
		return false
	}
	categories, _ := props["categories"].([]any)
	series, ok := props["series"].([]any)
	if !ok {
		return false
	}
	for _, value := range series {
		values, ok := value.(map[string]any)["values"].([]any)
		if !ok || len(values) != len(categories) {
			return false
		}
	}
	if kind := props["kind"]; kind == "bar" || kind == "meter" {
		return len(series) == 1
	}
	return true
}

func hasAll(object map[string]any, keys ...string) bool {
	for _, key := range keys {
		if !has(object, key) {
			return false
		}
	}
	return true
}

func validMarkup(value any) bool { return multilineText(value, 64*1024) }

// validScreens is a mockup's one to eight screens (#7449).
func validScreens(value any) bool {
	screens, ok := list(value, 8)
	if !ok || len(screens) == 0 {
		return false
	}
	checks := map[string]propCheck{
		"label": propText(64), "preset": propEnum("auto", "390", "1440", "custom"),
		"width": propInt(1, 4000), "theme": propEnum("light", "dark", "both"),
	}
	for _, value := range screens {
		screen, ok := closedObject(value, []string{"markup"}, []string{"label", "preset", "width", "theme"})
		if !ok || !validMarkup(screen["markup"]) {
			return false
		}
		for key, check := range checks {
			if value, found := screen[key]; found && !check(value) {
				return false
			}
		}
	}
	return true
}

// validTopicCode is `T-` and 4 to 32 uppercase hex digits.
func validTopicCode(value any) bool {
	text, ok := value.(string)
	digits, prefixed := strings.CutPrefix(text, "T-")
	if !ok || !prefixed || len(digits) < 4 || len(digits) > 32 {
		return false
	}
	for i := range len(digits) {
		if !(digits[i] >= '0' && digits[i] <= '9' || digits[i] >= 'A' && digits[i] <= 'F') {
			return false
		}
	}
	return true
}

func topicDigits(id string) string {
	return strings.ToUpper(strings.ReplaceAll(id, "-", ""))
}

// RichBlock reports a block type whose text may carry marks.
func RichBlock(kind string) bool { return blockTypes[kind].rich }

// InsertableBlock reports whether kind is admitted as a standalone block.
// Rows are created only by table operations.
func InsertableBlock(kind string) bool {
	_, ok := blockTypes[kind]
	return ok
}
