package ops

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2/unstable"
)

// A read model of a toml_edit document: tables keep their keys in source
// order, values keep their TOML type. Ops reads its configuration through it;
// edits that keep comments and formatting are a separate writer.

// TOMLTable is a table, inline table or array-of-tables element.
type TOMLTable struct {
	keys   []string
	values map[string]any
	// Inline marks `{ ... }`; Implicit a table only a header path created.
	Inline   bool
	Implicit bool
	// Dotted marks a table created by a dotted key.
	Dotted bool
}

// TOMLArrayOfTables is `[[name]]`.
type TOMLArrayOfTables []*TOMLTable

// TOMLDatetime keeps a date, time or datetime as written.
type TOMLDatetime string

func newTOMLTable() *TOMLTable { return &TOMLTable{values: map[string]any{}} }

// Get returns an item: string, int64, float64, bool, TOMLDatetime, []any,
// *TOMLTable or TOMLArrayOfTables; nil when absent.
func (t *TOMLTable) Get(key string) any {
	if t == nil {
		return nil
	}
	return t.values[key]
}

// Keys lists the table's keys in order.
func (t *TOMLTable) Keys() []string {
	if t == nil {
		return nil
	}
	return t.keys
}

// Len is the number of keys.
func (t *TOMLTable) Len() int { return len(t.Keys()) }

// Insert sets a key, keeping the position of an existing one (toml_edit insert).
func (t *TOMLTable) Insert(key string, value any) {
	if _, ok := t.values[key]; !ok {
		t.keys = append(t.keys, key)
	}
	t.values[key] = value
}

// Remove deletes a key, keeping the order of the rest (toml_edit shift_remove).
func (t *TOMLTable) Remove(key string) any {
	value, ok := t.values[key]
	if !ok {
		return nil
	}
	delete(t.values, key)
	for i, k := range t.keys {
		if k == key {
			t.keys = append(t.keys[:i:i], t.keys[i+1:]...)
			break
		}
	}
	return value
}

// Clone is a deep copy.
func (t *TOMLTable) Clone() *TOMLTable {
	c := &TOMLTable{keys: append([]string{}, t.keys...), values: map[string]any{}, Inline: t.Inline, Implicit: t.Implicit, Dotted: t.Dotted}
	for k, v := range t.values {
		c.values[k] = cloneTOML(v)
	}
	return c
}

func cloneTOML(v any) any {
	switch typed := v.(type) {
	case *TOMLTable:
		return typed.Clone()
	case TOMLArrayOfTables:
		out := make(TOMLArrayOfTables, len(typed))
		for i, t := range typed {
			out[i] = t.Clone()
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = cloneTOML(item)
		}
		return out
	}
	return v
}

// TableLike is as_table_like: a table or an inline table.
func TableLike(v any) (*TOMLTable, bool) {
	t, ok := v.(*TOMLTable)
	return t, ok
}

// ParseTOML reads a document.
func ParseTOML(text string) (*TOMLTable, error) {
	root := newTOMLTable()
	current := root
	var parser unstable.Parser
	parser.Reset([]byte(text))
	for parser.NextExpression() {
		expression := parser.Expression()
		switch expression.Kind {
		case unstable.Table, unstable.ArrayTable:
			keys := keyParts(expression.Key())
			parent := root
			for _, part := range keys[:len(keys)-1] {
				next, err := descend(parent, part)
				if err != nil {
					return nil, err
				}
				parent = next
			}
			last := keys[len(keys)-1]
			if expression.Kind == unstable.ArrayTable {
				existing := parent.Get(last)
				array, ok := existing.(TOMLArrayOfTables)
				if existing != nil && !ok {
					return nil, fmt.Errorf("duplicate key `%s`", last)
				}
				element := newTOMLTable()
				parent.Insert(last, append(array, element))
				current = element
				continue
			}
			switch existing := parent.Get(last).(type) {
			case nil:
				table := newTOMLTable()
				parent.Insert(last, table)
				current = table
			case *TOMLTable:
				if !existing.Implicit || existing.Inline {
					return nil, fmt.Errorf("duplicate key `%s`", last)
				}
				existing.Implicit = false
				current = existing
			default:
				return nil, fmt.Errorf("duplicate key `%s`", last)
			}
		case unstable.KeyValue:
			if err := setKeyValue(current, expression); err != nil {
				return nil, err
			}
		}
	}
	if err := parser.Error(); err != nil {
		return nil, err
	}
	return root, nil
}

func keyParts(keys unstable.Iterator) []string {
	var parts []string
	for keys.Next() {
		parts = append(parts, string(keys.Node().Data))
	}
	return parts
}

// descend follows a header path segment, creating an implicit table.
func descend(t *TOMLTable, key string) (*TOMLTable, error) {
	switch existing := t.Get(key).(type) {
	case nil:
		table := newTOMLTable()
		table.Implicit = true
		t.Insert(key, table)
		return table, nil
	case *TOMLTable:
		if existing.Inline {
			return nil, fmt.Errorf("duplicate key `%s`", key)
		}
		return existing, nil
	case TOMLArrayOfTables:
		return existing[len(existing)-1], nil
	}
	return nil, fmt.Errorf("duplicate key `%s`", key)
}

func setKeyValue(target *TOMLTable, expression *unstable.Node) error {
	keys := keyParts(expression.Key())
	for _, part := range keys[:len(keys)-1] {
		switch existing := target.Get(part).(type) {
		case nil:
			table := newTOMLTable()
			table.Dotted = true
			target.Insert(part, table)
			target = table
		case *TOMLTable:
			if existing.Inline || !existing.Dotted && !existing.Implicit {
				return fmt.Errorf("duplicate key `%s`", part)
			}
			target = existing
		default:
			return fmt.Errorf("duplicate key `%s`", part)
		}
	}
	last := keys[len(keys)-1]
	if target.Get(last) != nil {
		return fmt.Errorf("duplicate key `%s`", last)
	}
	value, err := tomlValue(expression.Value())
	if err != nil {
		return err
	}
	target.Insert(last, value)
	return nil
}

func tomlValue(node *unstable.Node) (any, error) {
	switch node.Kind {
	case unstable.String:
		return string(node.Data), nil
	case unstable.Bool:
		return string(node.Data) == "true", nil
	case unstable.Integer:
		text := strings.ReplaceAll(string(node.Data), "_", "")
		base := 10
		switch {
		case strings.HasPrefix(text, "0x"):
			text, base = text[2:], 16
		case strings.HasPrefix(text, "0o"):
			text, base = text[2:], 8
		case strings.HasPrefix(text, "0b"):
			text, base = text[2:], 2
		}
		n, err := strconv.ParseInt(text, base, 64)
		if err != nil {
			return nil, errors.New("integer out of range")
		}
		return n, nil
	case unstable.Float:
		text := strings.ReplaceAll(string(node.Data), "_", "")
		switch strings.TrimLeft(text, "+-") {
		case "inf", "nan":
			text = strings.Replace(text, "inf", "Inf", 1)
			text = strings.Replace(text, "nan", "NaN", 1)
		}
		f, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, err
		}
		return f, nil
	case unstable.LocalDate, unstable.LocalTime, unstable.LocalDateTime, unstable.DateTime:
		return TOMLDatetime(node.Data), nil
	case unstable.Array:
		list := []any{}
		for children := node.Children(); children.Next(); {
			item, err := tomlValue(children.Node())
			if err != nil {
				return nil, err
			}
			list = append(list, item)
		}
		return list, nil
	case unstable.InlineTable:
		table := newTOMLTable()
		table.Inline = true
		for children := node.Children(); children.Next(); {
			entry := children.Node()
			if entry.Kind != unstable.KeyValue {
				continue
			}
			if err := setKeyValue(table, entry); err != nil {
				return nil, err
			}
		}
		return table, nil
	}
	return nil, fmt.Errorf("unsupported TOML value")
}
