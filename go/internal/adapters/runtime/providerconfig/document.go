package providerconfig

import (
	"errors"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

// The document model follows how native toml_edit 0.25 assembles a parsed
// document, so validation visits items in the same order and reports the
// same spans: a key's span is where it was first inserted into its table, a
// [table] is re-inserted at the end of its parent when its section ends, an
// array of tables spans from its first header, a dotted-key table from its key
// segment, and a header's implicit table has no span (location 1:1).

type table struct {
	keys  []string
	items map[string]*item
	// implicit marks a table created by a header path, which a later
	// [table] header may take over; dotted-key tables never are.
	implicit bool
}

type item struct {
	keyAt  int    // byte offset of the key that inserted the item
	at     int    // byte offset of the item's span start; 0 when it has none
	table  *table // a [table], a dotted or implicit table, or an inline table
	tables []*table
	value  *value // any other value; nil for tables and arrays of tables
}

type valueKind int

const (
	otherValue valueKind = iota
	stringValue
	arrayValue
)

type value struct {
	kind     valueKind
	text     string
	elements []element // an array's elements up to its first non-string
}

type element struct {
	kind valueKind
	text string
	at   int
}

func newTable(implicit bool) *table {
	return &table{items: map[string]*item{}, implicit: implicit}
}

func (t *table) insert(name string, entry *item) {
	t.keys = append(t.keys, name)
	t.items[name] = entry
}

func (t *table) remove(name string) *item {
	entry := t.items[name]
	if entry != nil {
		delete(t.items, name)
		t.keys = removeKey(t.keys, name)
	}
	return entry
}

func removeKey(keys []string, name string) []string {
	for i, key := range keys {
		if key == name {
			return append(keys[:i:i], keys[i+1:]...)
		}
	}
	return keys
}

type keyPart struct {
	name string
	at   int
	end  int
}

var errStructure = errors.New("unexpected TOML structure")

// assemble validates text as TOML and builds the document. On invalid TOML
// it returns the byte offset of the decoder's reported position.
func assemble(text string) (*table, int, error) {
	data := []byte(text)
	var decoded map[string]any
	if err := toml.Unmarshal(data, &decoded); err != nil {
		var invalid *toml.DecodeError
		if !errors.As(err, &invalid) {
			return nil, 0, err
		}
		row, column := invalid.Position()
		offset := 0
		for line := 1; line < row; line++ {
			next := strings.IndexByte(text[offset:], '\n')
			if next < 0 {
				break
			}
			offset += next + 1
		}
		return nil, min(offset+column-1, len(text)), err
	}
	builder := assembler{text: text, root: newTable(false)}
	builder.current = builder.root
	var parser unstable.Parser
	parser.Reset(data)
	for parser.NextExpression() {
		expression := parser.Expression()
		switch expression.Kind {
		case unstable.KeyValue:
			if err := builder.keyValue(builder.current, expression); err != nil {
				return nil, 0, err
			}
		case unstable.Table, unstable.ArrayTable:
			builder.finish()
			keys := keyParts(expression.Key())
			builder.start(keys, expression.Kind == unstable.ArrayTable)
		}
	}
	if err := parser.Error(); err != nil {
		return nil, 0, err
	}
	builder.finish()
	return builder.root, 0, nil
}

type header struct {
	keys    []keyPart
	at      int
	isArray bool
}

type assembler struct {
	text    string
	root    *table
	current *table
	header  *header
}

func keyParts(keys unstable.Iterator) []keyPart {
	var parts []keyPart
	for keys.Next() {
		node := keys.Node()
		at := int(node.Raw.Offset)
		parts = append(parts, keyPart{name: string(node.Data), at: at, end: at + int(node.Raw.Length)})
	}
	return parts
}

// start follows toml_edit start_table: a [table] header takes over an
// implicit non-dotted table it names; an array table starts fresh.
func (b *assembler) start(keys []keyPart, isArray bool) {
	at := strings.LastIndexByte(b.text[:keys[0].at], '[')
	if isArray && at > 0 && b.text[at-1] == '[' {
		at--
	}
	b.header = &header{keys: keys, at: at, isArray: isArray}
	b.current = newTable(false)
	if isArray {
		return
	}
	parent := descend(b.root, keys[:len(keys)-1], false)
	last := keys[len(keys)-1].name
	if existing := parent.items[last]; existing != nil && existing.table != nil && existing.table.implicit {
		parent.remove(last)
		b.current = existing.table
		b.current.implicit = false
	}
}

// finish follows toml_edit finish_table: the section's table is inserted at
// the end of its parent, keyed by its header's key.
func (b *assembler) finish() {
	if b.header == nil {
		return
	}
	keys, last := b.header.keys[:len(b.header.keys)-1], b.header.keys[len(b.header.keys)-1]
	parent := descend(b.root, keys, false)
	if b.header.isArray {
		entry := parent.items[last.name]
		if entry == nil {
			entry = &item{keyAt: last.at, at: b.header.at}
			parent.insert(last.name, entry)
		}
		entry.tables = append(entry.tables, b.current)
	} else {
		parent.insert(last.name, &item{keyAt: last.at, at: b.header.at, table: b.current})
	}
	b.header = nil
}

// descend creates missing implicit tables along keys and enters the last
// table of an array of tables.
func descend(t *table, keys []keyPart, dotted bool) *table {
	for _, key := range keys {
		entry := t.items[key.name]
		if entry == nil {
			entry = &item{keyAt: key.at, table: newTable(!dotted)}
			if dotted {
				// toml_edit spans a dotted-key table from its key segment.
				entry.at = key.at
			}
			t.insert(key.name, entry)
		}
		switch {
		case entry.table != nil:
			t = entry.table
		case len(entry.tables) > 0:
			t = entry.tables[len(entry.tables)-1]
		}
	}
	return t
}

func (b *assembler) keyValue(target *table, expression *unstable.Node) error {
	keys := keyParts(expression.Key())
	if len(keys) == 0 {
		return errStructure
	}
	last := keys[len(keys)-1]
	equals := strings.IndexByte(b.text[last.end:], '=')
	if equals < 0 {
		return errStructure
	}
	at := skipInline(b.text, last.end+equals+1)
	entry, err := b.item(expression.Value(), at)
	if err != nil {
		return err
	}
	entry.keyAt = last.at
	descend(target, keys[:len(keys)-1], true).insert(last.name, entry)
	return nil
}

func (b *assembler) item(node *unstable.Node, at int) (*item, error) {
	switch node.Kind {
	case unstable.String:
		return &item{at: at, value: &value{kind: stringValue, text: string(node.Data)}}, nil
	case unstable.Array:
		array := &value{kind: arrayValue}
		next := at + 1
		children := node.Children()
		for children.Next() {
			child := children.Node()
			start := skipArray(b.text, next)
			if child.Kind != unstable.String {
				array.elements = append(array.elements, element{kind: otherValue, at: start})
				break
			}
			start = int(child.Raw.Offset)
			array.elements = append(array.elements, element{kind: stringValue, text: string(child.Data), at: start})
			next = start + int(child.Raw.Length)
		}
		return &item{at: at, value: array}, nil
	case unstable.InlineTable:
		inline := newTable(false)
		children := node.Children()
		for children.Next() {
			if err := b.keyValue(inline, children.Node()); err != nil {
				return nil, err
			}
		}
		return &item{at: at, table: inline}, nil
	default:
		return &item{at: at, value: &value{kind: otherValue}}, nil
	}
}

// skipInline skips the spaces and tabs between '=' and a value.
func skipInline(text string, at int) int {
	for at < len(text) && (text[at] == ' ' || text[at] == '\t') {
		at++
	}
	return at
}

// skipArray skips whitespace, newlines, comments and a separating comma
// between array elements.
func skipArray(text string, at int) int {
	for at < len(text) {
		switch text[at] {
		case ' ', '\t', '\r', '\n', ',':
			at++
		case '#':
			end := strings.IndexByte(text[at:], '\n')
			if end < 0 {
				return len(text)
			}
			at += end + 1
		default:
			return at
		}
	}
	return at
}
