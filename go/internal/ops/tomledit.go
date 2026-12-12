package ops

import (
	"errors"
	"sort"
	"strconv"
	"strings"
)

// A format-keeping TOML document, as toml_edit 0.25 keeps one: keys and
// headers keep their text and surrounding whitespace and comments, values
// keep their text, and Display re-renders it the way toml_edit's Display
// does, so ops.toml edits match the native writer byte for byte. Values
// are opaque text: edits move or drop whole values, never reformat them.
// It parses only documents the read model (toml.go) has already admitted.

// editDecor is whitespace and comments around a key, value or header; nil
// means the default, as an inserted item has.
type editDecor struct{ prefix, suffix *string }

func (d editDecor) write(b *strings.Builder, prefix bool, fallback string) {
	text := d.suffix
	if prefix {
		text = d.prefix
	}
	if text != nil {
		b.WriteString(*text)
	} else {
		b.WriteString(fallback)
	}
}

type editKey struct {
	name string
	// repr is the key as written; empty for an inserted key.
	repr         string
	leaf, dotted editDecor
}

func (k *editKey) display() string {
	if k.repr != "" {
		return k.repr
	}
	return defaultKeyRepr(k.name)
}

// defaultKeyRepr is toml_writer's default key: bare, else basic without
// escapes, else literal, else escaped basic.
func defaultKeyRepr(name string) string {
	bare := name != ""
	escapeCodes, escape, singles, doubles := false, false, false, false
	for _, b := range []byte(name) {
		if !(b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_' || b == '-') {
			bare = false
		}
		switch {
		case b == '\\':
			escape = true
		case b == '\'':
			singles = true
		case b == '"':
			doubles = true
		case b == '\t':
		case b <= 0x1f || b == 0x7f:
			escapeCodes = true
		}
	}
	switch {
	case bare:
		return name
	case !escapeCodes && !escape && !doubles:
		return tomlEncode(name, `"`, true, false)
	case !escapeCodes && !singles:
		return "'" + name + "'"
	}
	return tomlEncode(name, `"`, true, false)
}

// editValue is a value's text and decor.
type editValue struct {
	raw   string
	decor editDecor
	// inline is the value as an inline table, once an edit reaches into it.
	inline *editTable
}

type editItem struct {
	value *editValue
	table *editTable
	array []*editTable
}

type editEntry struct {
	key  *editKey
	item *editItem
}

type editTable struct {
	entries          []*editEntry
	decor            editDecor
	implicit, dotted bool
	position         *int
	// preamble is an inline table's whitespace after its last entry.
	preamble *string
}

func (t *editTable) find(name string) int {
	for i, entry := range t.entries {
		if entry.key.name == name {
			return i
		}
	}
	return -1
}

func (t *editTable) get(name string) *editItem {
	if i := t.find(name); i >= 0 {
		return t.entries[i].item
	}
	return nil
}

// remove is IndexMap shift_remove.
func (t *editTable) remove(name string) (*editEntry, bool) {
	i := t.find(name)
	if i < 0 {
		return nil, false
	}
	entry := t.entries[i]
	t.entries = append(t.entries[:i], t.entries[i+1:]...)
	return entry, true
}

// insert replaces an existing key's item in place, or appends.
func (t *editTable) insert(key *editKey, item *editItem) {
	if i := t.find(key.name); i >= 0 {
		t.entries[i].item = item
		return
	}
	t.entries = append(t.entries, &editEntry{key, item})
}

type editDocument struct {
	root     *editTable
	trailing string
}

// ---- parsing (toml_edit parser/document.rs) ----

type editParser struct {
	src             string
	pos             int
	trailingStart   int
	trailingEnd     int
	root, current   *editTable
	header          *editHeader
	currentPosition int
}

type editHeader struct {
	path    []*editKey
	key     *editKey
	isArray bool
}

var errEditSyntax = errors.New("ops.toml is not a document Ops can edit")

func parseEditDocument(src string) (*editDocument, error) {
	p := &editParser{src: src, trailingStart: -1, root: &editTable{}, current: &editTable{}}
	for p.pos < len(src) {
		switch c := src[p.pos]; {
		case c == ' ' || c == '\t':
			start := p.pos
			for p.pos < len(src) && (src[p.pos] == ' ' || src[p.pos] == '\t') {
				p.pos++
			}
			p.capture(start)
		case c == '\n' || c == '\r' && strings.HasPrefix(src[p.pos:], "\r\n"):
			start := p.pos
			p.pos += p.newlineLen()
			p.capture(start)
		case c == '#':
			start := p.pos
			p.skipComment()
			p.capture(start)
		case c == '[':
			if err := p.table(); err != nil {
				return nil, err
			}
		default:
			if err := p.keyValue(); err != nil {
				return nil, err
			}
		}
	}
	p.finishTable()
	return &editDocument{root: p.root, trailing: p.takeTrailing()}, nil
}

func (p *editParser) newlineLen() int {
	if p.src[p.pos] == '\r' {
		return 2
	}
	return 1
}

func (p *editParser) skipComment() {
	for p.pos < len(p.src) && p.src[p.pos] != '\n' && !strings.HasPrefix(p.src[p.pos:], "\r\n") {
		p.pos++
	}
}

func (p *editParser) capture(start int) {
	if p.trailingStart < 0 {
		p.trailingStart = start
	}
	p.trailingEnd = p.pos
}

func (p *editParser) takeTrailing() string {
	if p.trailingStart < 0 {
		return ""
	}
	text := p.src[p.trailingStart:p.trailingEnd]
	p.trailingStart = -1
	return text
}

func (p *editParser) whitespace() string {
	start := p.pos
	for p.pos < len(p.src) && (p.src[p.pos] == ' ' || p.src[p.pos] == '\t') {
		p.pos++
	}
	return p.src[start:p.pos]
}

// wsCommentNewline consumes whitespace and a comment, then the newline,
// returning the text before the newline (ws_comment_newline).
func (p *editParser) wsCommentNewline() *string {
	start := p.pos
	p.whitespace()
	if p.pos < len(p.src) && p.src[p.pos] == '#' {
		p.skipComment()
	}
	text := p.src[start:p.pos]
	if p.pos < len(p.src) {
		p.pos += p.newlineLen()
	}
	return &text
}

func ptr[T any](value T) *T { return &value }

// simpleKey reads one bare or quoted key at pos.
func (p *editParser) simpleKey() (*editKey, error) {
	start := p.pos
	if p.pos >= len(p.src) {
		return nil, errEditSyntax
	}
	var name string
	switch p.src[p.pos] {
	case '"', '\'':
		end, err := scanString(p.src, p.pos)
		if err != nil {
			return nil, err
		}
		p.pos = end
		decoded, err := decodeKeyString(p.src[start:end])
		if err != nil {
			return nil, err
		}
		name = decoded
	default:
		for p.pos < len(p.src) {
			c := p.src[p.pos]
			if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
				break
			}
			p.pos++
		}
		if p.pos == start {
			return nil, errEditSyntax
		}
		name = p.src[start:p.pos]
	}
	return &editKey{name: name, repr: p.src[start:p.pos]}, nil
}

// key reads a dotted key (key.rs on_key): the path and the last key, each
// with its dotted decor; whitespace before a final non-dot is left unread.
func (p *editParser) key() ([]*editKey, *editKey, error) {
	var keys []*editKey
	prefix := ""
	for {
		key, err := p.simpleKey()
		if err != nil {
			return nil, nil, err
		}
		key.dotted.prefix = ptr(prefix)
		save := p.pos
		suffix := p.whitespace()
		if p.pos < len(p.src) && p.src[p.pos] == '.' {
			key.dotted.suffix = ptr(suffix)
			keys = append(keys, key)
			p.pos++
			prefix = p.whitespace()
			continue
		}
		p.pos = save
		key.dotted.suffix = ptr("")
		keys = append(keys, key)
		return keys[:len(keys)-1], keys[len(keys)-1], nil
	}
}

func (p *editParser) table() error {
	p.finishTable()
	prefix := p.takeTrailing()
	isArray := strings.HasPrefix(p.src[p.pos:], "[[")
	if isArray {
		p.pos += 2
	} else {
		p.pos++
	}
	before := p.whitespace()
	path, key, err := p.key()
	if err != nil {
		return err
	}
	after := p.whitespace()
	key.leaf = editDecor{ptr(before), ptr(after)}
	closing := "]"
	if isArray {
		closing = "]]"
	}
	if !strings.HasPrefix(p.src[p.pos:], closing) {
		return errEditSyntax
	}
	p.pos += len(closing)
	suffix := p.wsCommentNewline()
	p.startTable(&editHeader{path: path, key: key, isArray: isArray}, editDecor{ptr(prefix), suffix})
	return nil
}

func (p *editParser) keyValue() error {
	prefix := p.takeTrailing()
	path, key, err := p.key()
	if err != nil {
		return err
	}
	key.leaf = editDecor{ptr(prefix), ptr(p.whitespace())}
	if p.pos >= len(p.src) || p.src[p.pos] != '=' {
		return errEditSyntax
	}
	p.pos++
	valuePrefix := p.whitespace()
	end, err := scanValue(p.src, p.pos)
	if err != nil {
		return err
	}
	value := &editValue{raw: p.src[p.pos:end]}
	p.pos = end
	value.decor = editDecor{ptr(valuePrefix), p.wsCommentNewline()}
	parent := descendEdit(p.current, path, len(path) > 0)
	if parent == nil || len(path) > 0 && !parent.implicit || parent.find(key.name) >= 0 {
		return errEditSyntax
	}
	parent.entries = append(parent.entries, &editEntry{key, &editItem{value: value}})
	return nil
}

func descendEdit(table *editTable, path []*editKey, dotted bool) *editTable {
	for _, key := range path {
		item := table.get(key.name)
		switch {
		case item == nil:
			child := &editTable{implicit: true, dotted: dotted}
			copied := *key
			table.entries = append(table.entries, &editEntry{&copied, &editItem{table: child}})
			table = child
		case item.array != nil:
			table = item.array[len(item.array)-1]
		case item.table != nil:
			if dotted && item.table.implicit {
				item.table.dotted = true
			}
			if dotted && !item.table.implicit {
				return nil
			}
			table = item.table
		default:
			return nil
		}
	}
	return table
}

func (p *editParser) finishTable() {
	previous := p.current
	p.current = &editTable{}
	header := p.header
	p.header = nil
	if header == nil {
		p.root = previous
		return
	}
	parent := descendEdit(p.root, header.path, false)
	if parent == nil {
		return
	}
	if header.isArray {
		item := parent.get(header.key.name)
		if item == nil {
			item = &editItem{array: []*editTable{}}
			parent.entries = append(parent.entries, &editEntry{header.key, item})
		}
		item.array = append(item.array, previous)
		return
	}
	parent.insert(header.key, &editItem{table: previous})
}

func (p *editParser) startTable(header *editHeader, decor editDecor) {
	if !header.isArray {
		if parent := descendEdit(p.root, header.path, false); parent != nil {
			if old, ok := parent.remove(header.key.name); ok && old.item.table != nil {
				p.current = old.item.table
			}
		}
	}
	p.currentPosition++
	p.current.decor = decor
	p.current.implicit = false
	p.current.dotted = false
	p.current.position = ptr(p.currentPosition)
	p.header = header
}

// scanString returns the end of the string starting at i.
func scanString(src string, i int) (int, error) {
	quote := src[i]
	if strings.HasPrefix(src[i:], strings.Repeat(string(quote), 3)) {
		j := i + 3
		for j < len(src) {
			if quote == '"' && src[j] == '\\' {
				j += 2
				continue
			}
			if strings.HasPrefix(src[j:], strings.Repeat(string(quote), 3)) {
				end := j + 3
				for extra := 0; extra < 2 && end < len(src) && src[end] == quote; extra++ {
					end++
				}
				return end, nil
			}
			j++
		}
		return 0, errEditSyntax
	}
	for j := i + 1; j < len(src); j++ {
		switch src[j] {
		case '\\':
			if quote == '"' {
				j++
			}
		case quote:
			return j + 1, nil
		case '\n':
			return 0, errEditSyntax
		}
	}
	return 0, errEditSyntax
}

// scanValue returns the end of the value starting at i.
func scanValue(src string, i int) (int, error) {
	if i >= len(src) {
		return 0, errEditSyntax
	}
	switch src[i] {
	case '"', '\'':
		return scanString(src, i)
	case '[', '{':
		depth := 0
		for j := i; j < len(src); {
			switch c := src[j]; c {
			case '"', '\'':
				end, err := scanString(src, j)
				if err != nil {
					return 0, err
				}
				j = end
				continue
			case '#':
				for j < len(src) && src[j] != '\n' {
					j++
				}
				continue
			case '[', '{':
				depth++
			case ']', '}':
				depth--
				if depth == 0 {
					return j + 1, nil
				}
			}
			j++
		}
		return 0, errEditSyntax
	}
	j := i
	for j < len(src) && !strings.ContainsRune(" \t\r\n#,]}", rune(src[j])) {
		j++
	}
	// A date-time may separate its date and time with one space.
	if j-i == 10 && src[i+4] == '-' && j+1 < len(src) && src[j] == ' ' && src[j+1] >= '0' && src[j+1] <= '9' {
		j++
		for j < len(src) && !strings.ContainsRune(" \t\r\n#,]}", rune(src[j])) {
			j++
		}
	}
	if j == i {
		return 0, errEditSyntax
	}
	return j, nil
}

// decodeKeyString decodes a quoted key.
func decodeKeyString(raw string) (string, error) {
	if raw[0] == '\'' {
		return raw[1 : len(raw)-1], nil
	}
	value, err := strconv.Unquote(raw)
	if err == nil {
		return value, nil
	}
	// TOML escapes Go's Unquote rejects: \e and \UXXXXXXXX beyond Go's set.
	var b strings.Builder
	body := raw[1 : len(raw)-1]
	for i := 0; i < len(body); i++ {
		if body[i] != '\\' || i+1 >= len(body) {
			b.WriteByte(body[i])
			continue
		}
		i++
		switch body[i] {
		case 'b':
			b.WriteByte('\b')
		case 't':
			b.WriteByte('\t')
		case 'n':
			b.WriteByte('\n')
		case 'f':
			b.WriteByte('\f')
		case 'r':
			b.WriteByte('\r')
		case 'e':
			b.WriteByte(0x1b)
		case '"', '\\':
			b.WriteByte(body[i])
		case 'x', 'u', 'U':
			size := map[byte]int{'x': 2, 'u': 4, 'U': 8}[body[i]]
			if i+1+size > len(body) {
				return "", errEditSyntax
			}
			code, err := strconv.ParseUint(body[i+1:i+1+size], 16, 32)
			if err != nil {
				return "", errEditSyntax
			}
			b.WriteRune(rune(code))
			i += size
		default:
			return "", errEditSyntax
		}
	}
	return b.String(), nil
}

// ---- display (toml_edit encode.rs) ----

func writeKeyPath(b *strings.Builder, path []*editKey, fallback [2]string, leaf editDecor) {
	for i, key := range path {
		if i == 0 {
			leaf.write(b, true, fallback[0])
		} else {
			b.WriteByte('.')
			key.dotted.write(b, true, "")
		}
		b.WriteString(key.display())
		if i == len(path)-1 {
			leaf.write(b, false, fallback[1])
		} else {
			key.dotted.write(b, false, "")
		}
	}
}

func writeValue(b *strings.Builder, value *editValue, fallback [2]string) {
	value.decor.write(b, true, fallback[0])
	if value.inline != nil {
		value.inline.writeInline(b)
	} else {
		b.WriteString(value.raw)
	}
	value.decor.write(b, false, fallback[1])
}

// writeInline is InlineTable's encode.
func (t *editTable) writeInline(b *strings.Builder) {
	b.WriteByte('{')
	pairs := t.values(nil, nil)
	for i, pair := range pairs {
		if i > 0 {
			b.WriteByte(',')
		}
		writeKeyPath(b, pair.path, [2]string{" ", " "}, pair.path[len(pair.path)-1].leaf)
		b.WriteByte('=')
		fallback := [2]string{" ", ""}
		if i == len(pairs)-1 {
			fallback[1] = " "
		}
		writeValue(b, pair.value, fallback)
	}
	if t.preamble != nil {
		b.WriteString(*t.preamble)
	}
	b.WriteByte('}')
}

// parseInlineTable reads a value's inline table text.
func parseInlineTable(raw string) (*editTable, error) {
	p := &editParser{src: raw, pos: 1}
	table := &editTable{}
	for {
		prefix := p.whitespace()
		if p.pos >= len(raw) {
			return nil, errEditSyntax
		}
		if raw[p.pos] == '}' {
			if len(table.entries) > 0 {
				return nil, errEditSyntax
			}
			table.preamble = ptr(prefix)
			return table, nil
		}
		path, key, err := p.key()
		if err != nil {
			return nil, err
		}
		key.leaf = editDecor{ptr(prefix), ptr(p.whitespace())}
		if p.pos >= len(raw) || raw[p.pos] != '=' {
			return nil, errEditSyntax
		}
		p.pos++
		valuePrefix := p.whitespace()
		end, err := scanValue(raw, p.pos)
		if err != nil {
			return nil, err
		}
		value := &editValue{raw: raw[p.pos:end]}
		p.pos = end
		value.decor = editDecor{ptr(valuePrefix), ptr(p.whitespace())}
		parent := descendEdit(table, path, true)
		if parent == nil || parent.find(key.name) >= 0 {
			return nil, errEditSyntax
		}
		parent.entries = append(parent.entries, &editEntry{key, &editItem{value: value}})
		if p.pos >= len(raw) {
			return nil, errEditSyntax
		}
		switch raw[p.pos] {
		case ',':
			p.pos++
		case '}':
			table.preamble = ptr("")
			return table, nil
		default:
			return nil, errEditSyntax
		}
	}
}

// tableLike is the item as TableLike: a table, or an inline table value.
func (item *editItem) tableLike() *editTable {
	switch {
	case item == nil:
		return nil
	case item.table != nil:
		return item.table
	case item.value != nil && strings.HasPrefix(item.value.raw, "{"):
		if item.value.inline == nil {
			table, err := parseInlineTable(item.value.raw)
			if err != nil {
				return nil
			}
			item.value.inline = table
		}
		return item.value.inline
	}
	return nil
}

// emptyWithoutComments is config.rs empty_table_without_comments.
func (item *editItem) emptyWithoutComments() bool {
	if item == nil || item.table == nil || len(item.table.entries) > 0 {
		return false
	}
	for _, text := range []*string{item.table.decor.prefix, item.table.decor.suffix} {
		if text != nil && strings.TrimSpace(*text) != "" {
			return false
		}
	}
	return true
}

// insertSetting is Config::insert_setting: it creates missing tables
// (implicit above the leaf's table) and keeps a replaced value's decor.
func (d *editDocument) insertSetting(path []string, raw string) error {
	table := d.root
	for index, name := range path[:len(path)-1] {
		item := table.get(name)
		if item == nil {
			child := &editTable{implicit: index+1 < len(path)-1}
			item = &editItem{table: child}
			if table.preamble != nil {
				// An inline table holds only values: the new child is inline too.
				child.preamble = ptr("")
				item = &editItem{value: &editValue{raw: "{}", inline: child}}
			}
			table.insert(&editKey{name: name}, item)
		}
		table = item.tableLike()
		if table == nil {
			return errNotTable(path[:index+1])
		}
	}
	name := path[len(path)-1]
	value := &editValue{raw: raw}
	if old := table.get(name); old != nil && old.value != nil {
		value.decor = old.value.decor
	}
	table.insert(&editKey{name: name}, &editItem{value: value})
	return nil
}

// removeSetting removes path's value and, with cleanup, then its table
// when that table is left empty and is a plain table without comments.
func (d *editDocument) removeSetting(path []string, cleanup bool) error {
	tables := []*editTable{d.root}
	for index, name := range path[:len(path)-1] {
		item := tables[len(tables)-1].get(name)
		if item == nil {
			return nil
		}
		table := item.tableLike()
		if table == nil {
			return errNotTable(path[:index+1])
		}
		tables = append(tables, table)
	}
	table := tables[len(tables)-1]
	if _, had := table.remove(path[len(path)-1]); had && cleanup && len(path) > 1 && len(table.entries) == 0 {
		parent := tables[len(tables)-2]
		if key := path[len(path)-2]; parent.get(key).emptyWithoutComments() {
			parent.remove(key)
		}
	}
	return nil
}

type editPathError struct{ path []string }

func (e editPathError) Error() string { return strings.Join(e.path, ".") }

func errNotTable(path []string) error { return editPathError{append([]string(nil), path...)} }

type editPair struct {
	path  []*editKey
	value *editValue
}

// values is Table::get_values: values, with dotted tables flattened.
func (t *editTable) values(path []*editKey, out []editPair) []editPair {
	for _, entry := range t.entries {
		keys := append(append([]*editKey(nil), path...), entry.key)
		switch {
		case entry.item.table != nil && entry.item.table.dotted:
			out = entry.item.table.values(keys, out)
		case entry.item.value != nil:
			out = append(out, editPair{keys, entry.item.value})
		}
	}
	return out
}

var (
	defaultKeyDecor   = [2]string{"", " "}
	defaultValueDecor = [2]string{" ", ""}
)

func writeBody(b *strings.Builder, pairs []editPair) {
	for _, pair := range pairs {
		writeKeyPath(b, pair.path, defaultKeyDecor, pair.path[len(pair.path)-1].leaf)
		b.WriteByte('=')
		writeValue(b, pair.value, defaultValueDecor)
		b.WriteByte('\n')
	}
}

type editVisit struct {
	position int
	table    *editTable
	path     []*editKey
	isArray  bool
}

func visitTables(table *editTable, path []*editKey, isArray bool, visit func(*editTable, []*editKey, bool)) {
	if !table.dotted {
		visit(table, path, isArray)
	}
	for _, entry := range table.entries {
		keys := append(append([]*editKey(nil), path...), entry.key)
		switch {
		case entry.item.table != nil:
			visitTables(entry.item.table, keys, false, visit)
		case entry.item.array != nil:
			for _, child := range entry.item.array {
				visitTables(child, keys, true, visit)
			}
		}
	}
}

// String is DocumentMut's Display.
func (d *editDocument) String() string {
	var b strings.Builder
	last := 0
	var tables []editVisit
	visitTables(d.root, nil, false, func(table *editTable, path []*editKey, isArray bool) {
		if table.position != nil {
			last = *table.position
		}
		tables = append(tables, editVisit{last, table, path, isArray})
	})
	sort.SliceStable(tables, func(i, j int) bool {
		left, right := len(tables[i].path) > 0, len(tables[j].path) > 0
		if left != right {
			return !left
		}
		return tables[i].position < tables[j].position
	})
	first := true
	for _, visit := range tables {
		pairs := visit.table.values(nil, nil)
		visible := visit.isArray || !(visit.table.implicit && len(pairs) == 0)
		if len(visit.path) == 0 {
			if len(pairs) > 0 {
				first = false
			}
		} else if visible {
			fallback := [2]string{"\n", ""}
			if first {
				first = false
				fallback[0] = ""
			}
			leaf := visit.path[len(visit.path)-1].leaf
			if leaf.prefix != nil && strings.Contains(*leaf.prefix, "\n") {
				b.WriteString(*leaf.prefix)
				leaf = editDecor{}
			}
			visit.table.decor.write(&b, true, fallback[0])
			open, closing := "[", "]"
			if visit.isArray {
				open, closing = "[[", "]]"
			}
			b.WriteString(open)
			writeKeyPath(&b, visit.path, [2]string{"", ""}, leaf)
			b.WriteString(closing)
			visit.table.decor.write(&b, false, fallback[1])
			b.WriteByte('\n')
		}
		writeBody(&b, pairs)
	}
	b.WriteString(d.trailing)
	return b.String()
}

// itemText is Item's Display, or false for an array of tables, which
// toml_edit prints as an inline array (never an Ops squad table).
func itemText(item *editItem) (string, bool) {
	var b strings.Builder
	switch {
	case item.value != nil:
		writeValue(&b, item.value, [2]string{"", ""})
	case item.table != nil:
		writeBody(&b, item.table.values(nil, nil))
	default:
		return "", false
	}
	return b.String(), true
}
