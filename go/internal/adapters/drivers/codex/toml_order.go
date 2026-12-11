//go:build darwin || linux

package codex

import (
	"maps"
	"slices"
	"strconv"

	"github.com/pelletier/go-toml/v2/unstable"
)

// tomlKeyOrder records, for every table in a TOML document, the order its keys
// first appear in the source. Native decodes a Codex -c value with toml_edit and
// projects it through serde_json's preserve_order (drivers/codex/digest/settings.rs
// launch_settings), so a caller's own hook tables keep their source order.
// Paths join keys with NUL; an array element is "#<index>".
type tomlKeyOrder map[string][]string

func readTOMLKeyOrder(data []byte) (tomlKeyOrder, error) {
	order := tomlKeyOrder{}
	elements := map[string]int{}
	var parser unstable.Parser
	parser.Reset(data)
	prefix := ""
	for parser.NextExpression() {
		expression := parser.Expression()
		switch expression.Kind {
		case unstable.Table:
			prefix = order.path("", expression.Key())
		case unstable.ArrayTable:
			path := order.path("", expression.Key())
			prefix = path + "\x00#" + strconv.Itoa(elements[path])
			elements[path]++
		case unstable.KeyValue:
			order.value(order.path(prefix, expression.Key()), expression.Value())
		}
	}
	return order, parser.Error()
}

func (o tomlKeyOrder) add(table, key string) string {
	if !slices.Contains(o[table], key) {
		o[table] = append(o[table], key)
	}
	return table + "\x00" + key
}

func (o tomlKeyOrder) path(table string, keys unstable.Iterator) string {
	for keys.Next() {
		table = o.add(table, string(keys.Node().Data))
	}
	return table
}

func (o tomlKeyOrder) value(path string, node *unstable.Node) {
	switch node.Kind {
	case unstable.InlineTable:
		for children := node.Children(); children.Next(); {
			if entry := children.Node(); entry.Kind == unstable.KeyValue {
				o.value(o.path(path, entry.Key()), entry.Value())
			}
		}
	case unstable.Array:
		index := 0
		for children := node.Children(); children.Next(); {
			if element := children.Node(); element.Kind != unstable.Comment {
				o.value(path+"\x00#"+strconv.Itoa(index), element)
				index++
			}
		}
	}
}

// ordered rebuilds a decoded value with its tables in source key order. A key
// the source order does not name (none, for a value decoded from the same
// bytes) follows in sorted order.
func (o tomlKeyOrder) ordered(path string, value any) any {
	switch v := value.(type) {
	case map[string]any:
		keys := slices.Clone(o[path])
		for _, key := range slices.Sorted(maps.Keys(v)) {
			if !slices.Contains(keys, key) {
				keys = append(keys, key)
			}
		}
		table := make(orderedTable, 0, len(v))
		for _, key := range keys {
			if entry, present := v[key]; present {
				table = append(table, tableEntry{key, o.ordered(path+"\x00"+key, entry)})
			}
		}
		return table
	case []any:
		elements := make([]any, len(v))
		for i, element := range v {
			elements[i] = o.ordered(path+"\x00#"+strconv.Itoa(i), element)
		}
		return elements
	default:
		return value
	}
}
