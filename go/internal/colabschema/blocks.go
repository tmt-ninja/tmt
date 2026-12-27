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

// BlockBatchBytes and BlockBatchOps are the most that one batch may hold: as
// much text as a page, and each of its blocks with some marks.
const (
	BlockBatchBytes = blockDocumentBytes
	BlockBatchOps   = 8192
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

// BlockProperty describes an insert prop alongside its admission check.
// Required applies to new inserts. Older questions can lack descriptions.
type BlockProperty struct {
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	Values   []string `json:"values,omitempty"`
	Min      *uint64  `json:"min,omitempty"`
	Max      uint64   `json:"max,omitempty"`
	MaxBytes int      `json:"maxBytes,omitempty"`
	Format   string   `json:"format,omitempty"`
	Shape    string   `json:"shape,omitempty"`
	Required bool     `json:"required,omitempty"`
	Default  string   `json:"default,omitempty"`
	check    propCheck
}

func (p BlockProperty) withDefault(value string) BlockProperty {
	p.Default = value
	return p
}
func (p BlockProperty) required() BlockProperty {
	p.Required = true
	return p
}
func enumField(name string, values ...string) BlockProperty {
	return BlockProperty{Name: name, Type: "enum", Values: values, check: propEnum(values...)}
}
func intField(name string, low, high uint64) BlockProperty {
	return BlockProperty{Name: name, Type: "integer", Min: &low, Max: high, check: propInt(low, high)}
}
func textField(name string, limit int) BlockProperty {
	return BlockProperty{Name: name, Type: "string", MaxBytes: limit, check: propText(limit)}
}
func boolField(name string) BlockProperty {
	return BlockProperty{Name: name, Type: "boolean", check: propBool}
}
func idField(name string) BlockProperty {
	return BlockProperty{Name: name, Type: "uuid", check: propID}
}
func customField(name, shape string, check propCheck) BlockProperty {
	return BlockProperty{Name: name, Type: "custom", Shape: shape, check: check}
}

// BlockSpec is one insertable type in command display order.
type BlockSpec struct {
	Name                      string
	Purpose                   string
	HasText, RichText         bool
	Props                     []BlockProperty
	ExampleProps, ExampleText string
}

// Retypeable reports membership in the text conversion group. Questions
// have separate, more limited conversion rules.
func Retypeable(kind string) bool {
	switch kind {
	case "paragraph", "heading", "list", "todo", "quote", "callout", "code":
		return true
	}
	return false
}

func canRetype(from, to string) bool {
	if from == "question" || to == "question" {
		return from != "code" && to != "code" && (Retypeable(from) || Retypeable(to))
	}
	return from != to && Retypeable(from) && Retypeable(to)
}

// blockTopic holds its own blocks and stands on the page itself. Its text is
// its title. An archived one is the line that is left: its blocks are on a page
// with the topic's ID. A page may have one, but no operation makes or sets one
// yet, so it is not in the catalog: a program that cannot read it refuses the
// page (#9479).
const blockTopic = "topic"

func topicSpec() BlockSpec {
	return BlockSpec{Name: blockTopic, HasText: true, RichText: true, Props: []BlockProperty{
		customField("code", "T- plus 4 to 32 uppercase hexadecimal digits", validTopicCode),
		enumField("progress", "done", "off").withDefault("auto"),
		customField("owner", "{id, name}", validProjectionAgent),
		customField("archived", "{at, by}", validTopicArchived),
	}}
}

// HasTopicBlock reports a page that a program from before topic blocks refuses.
func HasTopicBlock(blocks map[string]any) bool {
	for _, b := range blocks {
		if obj(b)["type"] == blockTopic {
			return true
		}
	}
	return false
}

func validTopicArchived(value any) bool {
	archived, ok := closedObject(value, []string{"at", "by"}, nil)
	if !ok {
		return false
	}
	_, whole := jsonUint(archived["at"])
	return whole && validProjectionMillis(archived["at"]) && validPublisherLabel(archived["by"])
}

// inArchivedTopic reports a block that nobody could see: an archived topic is
// drawn as a line. Deleted ones may stay in it.
func inArchivedTopic(block, all fieldsMap) bool {
	topic := obj(all[stringOf(block["parent"])])
	return topic["type"] == blockTopic && has(obj(topic["props"]), "archived") && !has(block, "deleted")
}

// validTopicOf admits where the topic of an archived topic's page stood: the page
// that has its line, and its code there.
func validTopicOf(value any) bool {
	of, ok := closedObject(value, []string{"page", "code"}, []string{"empty"})
	if !ok || has(of, "empty") && of["empty"] != true {
		return false
	}
	_, page := generatedProjectionID(of["page"])
	return page && validTopicCode(of["code"])
}

// BoardChat names the whiteboard of a page's Chat. Every other one has its thread's ID.
const BoardChat = "chat"

// validBoardOf admits which whiteboard a page keeps: that of a page's Chat or of
// one of its threads (#9466).
func validBoardOf(value any) bool {
	of, ok := closedObject(value, []string{"page", "conversation"}, nil)
	if !ok {
		return false
	}
	_, page := generatedProjectionID(of["page"])
	_, thread := generatedProjectionID(of["conversation"])
	return page && (thread || of["conversation"] == BoardChat)
}

// holds reports whether a block of type parent may hold one of type child: a
// card holds no container, and a topic holds everything but a topic.
func holds(parent, child string) bool {
	return child != blockTopic && (parent == blockTopic || parent == "card" && child != "card")
}

// BlockCatalog returns fresh definitions so a caller cannot mutate the
// admission index. Table rows are created only by table operations.
func BlockCatalog() []BlockSpec {
	return []BlockSpec{
		{Name: "paragraph", Purpose: "Body prose paragraph (supports rich text marks).",
			HasText: true, RichText: true, ExampleText: "Key update.",
			Props: []BlockProperty{
				enumField("tone", "default", "muted").withDefault("default"),
			}},
		{Name: "quote", Purpose: "A quoted passage with rich text marks.",
			HasText: true, RichText: true, ExampleText: "A quoted passage.",
			Props: []BlockProperty{}},
		{Name: "divider", Purpose: "A horizontal break between parts of the document.",
			Props: []BlockProperty{}},
		{Name: "heading", Purpose: "Section heading (levels 2-3); starts a progress section.",
			HasText: true, RichText: true, ExampleProps: `{"level":2}`, ExampleText: "Plan",
			Props: []BlockProperty{
				intField("level", 2, 3).withDefault("2"),
				enumField("progress", "done", "off").withDefault("auto"),
				boolField("topic").withDefault("false"),
				customField("code", "T- plus 4 to 32 uppercase hexadecimal digits", validTopicCode),
			}},
		{Name: "list", Purpose: "Bulleted or numbered list item (indent 0-2).",
			HasText: true, RichText: true, ExampleProps: `{"style":"bullet"}`, ExampleText: "First item",
			Props: []BlockProperty{
				enumField("style", "bullet", "number").withDefault("bullet"),
				intField("indent", 0, 2).withDefault("0"),
			}},
		{Name: "todo", Purpose: "Checkable task item with optional assignee, due date, and indent.",
			HasText: true, RichText: true, ExampleProps: `{"checked":false}`, ExampleText: "Ship release",
			Props: []BlockProperty{
				boolField("checked").withDefault("false"),
				textField("assignee", 128),
				{Name: "due", Type: "date", Format: "YYYY-MM-DD", check: propDate},
				idField("thread"),
				intField("indent", 0, 2).withDefault("0"),
			}},
		{Name: "table", Purpose: "Structured table; add rows with `block table PAGE TABLE add-row`.",
			ExampleProps: `{"columns":[{"id":"item","name":"Item"},{"id":"owner","name":"Owner"}]}`,
			Props: []BlockProperty{
				textField("label", 256),
				customField("columns", "array[{id, name, width?, hideNarrow?}]", validColumns),
				boolField("header").withDefault("true"),
				enumField("density", "roomy", "compact").withDefault("roomy"),
			}},
		{Name: "card", Purpose: "Grouped container or collapsible section holding child blocks (no nested cards).",
			ExampleProps: `{"title":"Details","collapsible":true}`,
			Props: []BlockProperty{
				enumField("variant", "card", "section").withDefault("card"),
				textField("title", 256),
				textField("meta", 128),
				boolField("collapsible").withDefault("false"),
				boolField("collapsed").withDefault("false"),
			}},
		{Name: "question", Purpose: "Interactive question awaiting a reader's single, multiple, or short answer.",
			HasText: true, ExampleProps: `{"kind":"single","choices":["Ship now","Wait"],"description":"The release notes are ready and CI is green. Waiting moves the release to Monday."}`, ExampleText: "Ready to ship?",
			Props: []BlockProperty{
				enumField("kind", "single", "multiple", "short").withDefault("single"),
				customField("description", "text, line feeds allowed (<=2000B)", validQuestionDescription).required(),
				textField("agent", 128),
				customField("choices", "array[string] (<=20)", validChoices),
				boolField("other").withDefault("false"),
				intField("otherMax", 1, 2000),
				enumField("state", "waiting", "answered", "dismissed").withDefault("waiting"),
				textField("answer", 2000),
				intField("round", 2, questionRounds),
				customField("rounds", "array[{round,title,kind,choices?,other?,description?}] (<=9)", validRounds),
			}},
		{Name: "callout", Purpose: "Highlighted status or notice box with optional label and heading.",
			HasText: true, RichText: true, ExampleProps: `{"tone":"waiting","heading":"Blocked"}`, ExampleText: "Waiting on review.",
			Props: []BlockProperty{
				enumField("tone", "working", "waiting", "review", "blocked"),
				textField("label", 64),
				textField("heading", 256),
			}},
		{Name: "code", Purpose: "Monospace code block with optional language and filename.",
			HasText: true, ExampleProps: `{"language":"sh"}`, ExampleText: "tmt colab ls --json",
			Props: []BlockProperty{
				textField("language", 32),
				textField("filename", 256),
			}},
		{Name: "image", Purpose: "Image gallery or file attachment list (https:// or colab-attachment:).",
			ExampleProps: `{"images":[{"src":"https://example.com/preview.png","alt":"Preview"}]}`,
			Props: []BlockProperty{
				customField("images", "array[{src, alt?, caption?, tag?, filename?, status?}]", validImages),
				customField("files", "array[{name, size?, type?, href?}]", validFiles),
				enumField("layout", "carousel", "grid", "single").withDefault("single"),
				enumField("size", "s", "m", "l").withDefault("m"),
				enumField("variant", "image", "file").withDefault("image"),
			}},
		{Name: "mockup", Purpose: "Sandboxed design-system UI mockup rendered from component markup.",
			ExampleProps: `{"system":"tmt-gui","markup":"<tmt-ui-card heading=\"Preview\"></tmt-ui-card>"}`,
			Props: []BlockProperty{
				textField("system", 64),
				textField("lock", 64),
				enumField("preset", "auto", "390", "1440", "custom").withDefault("auto"),
				intField("width", 1, 4000),
				enumField("theme", "light", "dark", "both"),
				intField("height", 0, 100000),
				textField("toolbarLabels", 512),
				customField("markup", "string (<=64KiB markup); this or screens", validMarkup),
				customField("screens", "1-8 {markup, label?, preset?, width?, theme?}; this or markup", validScreens),
				enumField("layout", "carousel", "grid", "single").withDefault("carousel"),
			}},
		{Name: "work-bundle", Purpose: "Work item summary card linked to a page and optional GitHub tickets.",
			ExampleProps: `{"page":"10000000-0000-4000-8000-000000000001","number":1}`,
			Props: []BlockProperty{
				idField("page").required(),
				intField("number", 1, 1<<32-1),
				textField("work", 2000),
				boolField("editable").withDefault("false"),
				customField("tickets", "array[{label, href}]", validTickets),
			}},
		{Name: "page-view", Purpose: "Embedded filtered/sorted view over pages or rows.",
			ExampleProps: `{"label":"Open work","sort":"updated"}`,
			Props: []BlockProperty{
				textField("label", 128),
				customField("rows", "array[object] (<=200, <=24KiB)", validViewRows),
				customField("filters", "array[{field: project|state|owner, value}]", validFilters),
				customField("columns", "array[string] (<=32)", validColumnNames),
				enumField("sort", "updated", "title").withDefault("updated"),
				intField("limit", 1, 200),
				enumField("groupBy", "state", "project", "owner", "none").withDefault("none"),
				enumField("state", "auto", "loading", "empty", "error").withDefault("auto"),
				enumField("density", "compact", "comfortable").withDefault("comfortable"),
				textField("selected", 128),
				boolField("selectable").withDefault("false"),
			}},
		{Name: "chart", Purpose: "Data chart (bar, stacked-bar, or meter) drawn in the design system.",
			ExampleProps: `{"kind":"bar","title":"Pass rate (%)","categories":["Mon","Tue"],"series":[{"name":"Pass","values":[625,980]}],"decimals":1}`,
			Props: []BlockProperty{
				enumField("kind", "bar", "stacked-bar", "meter").required(),
				customField("title", "non-empty string (<=128B)", validChartTitle).required(),
				customField("categories", "array[string] (1..=60)", validCategories).required(),
				customField("series", "array[{name, values: (int|null)[]}] (1..=8)", validChartSeries).required(),
				intField("max", 1, 9_007_199_254_740_991).withDefault("100"),
				intField("decimals", 0, 3).withDefault("0"),
			}},
		{Name: "diagram", Purpose: "Mermaid diagram (flowchart, sequence, state, gantt, or class) in block text.",
			HasText: true, ExampleProps: `{"title":"Release"}`, ExampleText: "flowchart LR\n  A[Build] --> B[Ship]",
			Props: []BlockProperty{
				textField("title", 128),
			}},
	}
}

// Admission uses indexed checks without rebuilding the display catalog.
var blockTypes = func() map[string]blockType {
	types := map[string]blockType{}
	for _, spec := range append(BlockCatalog(), topicSpec()) {
		checks := make(map[string]propCheck, len(spec.Props))
		for _, p := range spec.Props {
			checks[p.Name] = p.check
		}
		types[spec.Name] = blockType{spec.HasText, spec.RichText, checks}
	}
	return types
}()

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
			if !strings.HasPrefix(TopicDigits(key), code[2:]) || codes[code] {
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
	if parent != blockRoot && !holds(parentType, kind) || inArchivedTopic(block, all) {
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

// TopicDigits are what a code of the topic starts with.
func TopicDigits(id string) string {
	return strings.ToUpper(strings.ReplaceAll(id, "-", ""))
}

// RichBlock reports a block type whose text may carry marks.
func RichBlock(kind string) bool { return blockTypes[kind].rich }

// InsertableBlock reports whether kind is admitted as a standalone block.
// Rows are created only by table operations.
func InsertableBlock(kind string) bool {
	_, ok := blockTypes[kind]
	return ok && kind != blockTopic
}
