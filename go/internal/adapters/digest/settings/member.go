package settings

import (
	"bytes"
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2/unstable"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type MemberEdit struct {
	Identity  string
	Mode      string
	Setter    string
	AtMs      int64
	MaxWaitMs *uint64
	MaxCount  *uint64
}

// SaveMember applies one override and returns the inherited or overridden mode
// even when the global switch masks that mode for delivery.
func SaveMember(ctx context.Context, path string, edit MemberEdit) (Config, string, *Failure) {
	fields, failure := edit.fields()
	if failure != nil {
		return Config{}, "", failure
	}
	retry := settingsRetry("tmt digest "+edit.Identity+" "+edit.Mode, edit.MaxWaitMs, edit.MaxCount)
	config, failure := updateSettings(ctx, path, retry, func(source []byte, _ Config) ([]byte, *Failure) {
		next, err := rewriteMember(source, edit.Identity, fields)
		if err != nil {
			return nil, invalid(err.Error())
		}
		return next, nil
	})
	effective := config.Default
	if edit.Mode != "default" {
		effective = ModeText(edit.Mode)
	}
	return config, effective, failure
}

func (edit MemberEdit) fields() ([]field, *Failure) {
	if (edit.MaxWaitMs != nil || edit.MaxCount != nil) && edit.Mode != "auto" {
		return nil, invalid("--max-wait and --max-count apply to auto only")
	}
	if !core.ValidUUID(edit.Identity) || edit.Setter != "" && !core.ValidUUID(edit.Setter) ||
		edit.AtMs < 0 || uint64(edit.AtMs) > MaxMillis {
		return nil, invalid("Invalid identity or write timestamp")
	}
	if edit.Mode == "default" {
		return nil, nil
	}
	if failure := validMode(edit.Mode); failure != nil {
		return nil, failure
	}
	fields := []field{
		{"mode", strconv.Quote(ModeText(edit.Mode))},
		{"setAtMs", strconv.FormatInt(edit.AtMs, 10)},
	}
	if edit.Mode != "auto" {
		fields = append(fields, field{key: "maxWait"}, field{key: "maxCount"})
	}
	if edit.MaxWaitMs != nil {
		fields = append(fields, field{"maxWait", strconv.Quote(capsText(*edit.MaxWaitMs))})
	}
	if edit.MaxCount != nil {
		fields = append(fields, field{"maxCount", strconv.FormatUint(*edit.MaxCount, 10)})
	}
	setter := field{key: "setByIdentityId"}
	if edit.Setter != "" {
		setter.literal = strconv.Quote(edit.Setter)
	}
	return append(fields, setter), nil
}

type memberNode struct {
	path          []string
	section       []string
	start, end    int // entire expression without the trailing newline
	value         unstable.Range
	header        bool
	inline        bool
	parent        *memberNode
	inlineEntries []*memberNode
}

func rewriteMember(source []byte, id string, fields []field) ([]byte, error) {
	row := []string{"members", id}
	if fields == nil {
		return removeMember(source, row)
	}
	for _, field := range fields {
		nodes, err := locateMemberNodes(source, row)
		if err != nil {
			return nil, err
		}
		source = writeMemberField(source, nodes, row, field)
	}
	return source, nil
}

// scan keeps source positions rather than rebuilding TOML from decoded values.
// Only the target's ancestor tables and the target's own subtree are indexed.
func locateMemberNodes(source []byte, row []string) ([]*memberNode, error) {
	var parser unstable.Parser
	parser.Reset(source)
	var nodes []*memberNode
	var section []string
	for parser.NextExpression() {
		expr := parser.Expression()
		switch expr.Kind {
		case unstable.Table, unstable.ArrayTable:
			keys, first := nodeKeys(expr)
			section = keys
			if slices.Equal(keys, row) || hasPath(keys, row) {
				start := bytes.LastIndexByte(source[:first], '\n') + 1
				nodes = append(nodes, &memberNode{path: keys, start: start, end: endOfLine(source, first), header: true})
			}
		case unstable.KeyValue:
			indexAssignment(expr, section, section, nil, row, &nodes)
		}
	}
	return nodes, parser.Error()
}

func nodeKeys(node *unstable.Node) ([]string, int) {
	var names []string
	keys := node.Key()
	start := 0
	for keys.Next() {
		key := keys.Node()
		if len(names) == 0 {
			start = int(key.Raw.Offset)
		}
		names = append(names, string(key.Data))
	}
	return names, start
}

func indexAssignment(expr *unstable.Node, prefix, section []string, parent *memberNode, row []string, nodes *[]*memberNode) {
	keys, _ := nodeKeys(expr)
	key := append(slices.Clone(prefix), keys...)
	value := expr.Value()
	node := &memberNode{
		path: key, section: section,
		start: int(expr.Raw.Offset), end: int(expr.Raw.Offset + expr.Raw.Length),
		inline: value.Kind == unstable.InlineTable, value: value.Raw, parent: parent,
	}
	// Track all physical siblings for separators in an inline table.
	if parent != nil {
		parent.inlineEntries = append(parent.inlineEntries, node)
	}
	if !hasPath(row, key) && !hasPath(key, row) {
		return
	}
	*nodes = append(*nodes, node)
	if node.inline {
		entries := value.Children()
		for entries.Next() {
			if child := entries.Node(); child.Kind == unstable.KeyValue {
				indexAssignment(child, key, section, node, row, nodes)
			}
		}
	}
}

func hasPath(path, prefix []string) bool {
	return len(path) >= len(prefix) && slices.Equal(path[:len(prefix)], prefix)
}

func writeMemberField(source []byte, nodes []*memberNode, row []string, edit field) []byte {
	key := append(slices.Clone(row), edit.key)
	var rowSite, dottedSite, membersInline *memberNode
	for _, node := range nodes {
		switch {
		case !node.header && slices.Equal(node.path, key):
			if edit.literal == "" {
				return deleteNode(source, node)
			}
			return splice(source, int(node.value.Offset), int(node.value.Offset+node.value.Length), edit.literal)
		case slices.Equal(node.path, row):
			rowSite = node
		case len(node.path) == len(row)+1 && !node.header && hasPath(node.path, row):
			dottedSite = node
		case node.inline && slices.Equal(node.path, row[:1]):
			membersInline = node
		}
	}
	if edit.literal == "" {
		return source
	}
	if rowSite != nil {
		if rowSite.inline {
			return addInline(source, rowSite, edit.key+" = "+edit.literal)
		}
		insert := rowSite.end
		for _, node := range nodes {
			if slices.Equal(node.section, row) && node.parent == nil && !node.header {
				insert = endOfLine(source, node.end)
			}
		}
		return addLine(source, insert, edit.key+" = "+edit.literal+"\n")
	}
	if dottedSite != nil {
		if dottedSite.parent != nil {
			prefix := strings.Join(key[len(dottedSite.parent.path):], ".")
			return addInline(source, dottedSite.parent, prefix+" = "+edit.literal)
		}
		prefix := strings.Join(key[len(dottedSite.section):], ".")
		return addLine(source, endOfLine(source, dottedSite.end), prefix+" = "+edit.literal+"\n")
	}
	if membersInline != nil {
		return addInline(source, membersInline, row[1]+" = { "+edit.key+" = "+edit.literal+" }")
	}
	separator := ""
	if len(source) > 0 && !bytes.HasSuffix(source, []byte("\n\n")) {
		separator = "\n"
	}
	return addLine(source, len(source), separator+"[members."+row[1]+"]\n"+edit.key+" = "+edit.literal+"\n")
}

func removeMember(source []byte, row []string) ([]byte, error) {
	nodes, err := locateMemberNodes(source, row)
	if err != nil {
		return nil, err
	}
	var changes []change
	inline := map[*memberNode][]*memberNode{}
	for _, node := range nodes {
		if !hasPath(node.path, row) {
			continue
		}
		if node.parent != nil {
			if !hasPath(node.parent.path, row) {
				inline[node.parent] = append(inline[node.parent], node)
			}
			continue
		}
		if node.header {
			changes = append(changes, change{start: node.start, end: node.end})
		} else {
			changes = append(changes, wholeAssignment(source, node))
		}
	}
	for parent, targets := range inline {
		changes = append(changes, inlineDeletions(source, parent, targets)...)
	}
	return applyChanges(source, changes), nil
}

func wholeAssignment(source []byte, node *memberNode) change {
	start := bytes.LastIndexByte(source[:node.start], '\n') + 1
	return change{start: start, end: endOfLine(source, node.end)}
}

// Remove commas between (or immediately beside) the deleted run without
// consuming neighboring assignments or comments.
func inlineDeletions(source []byte, parent *memberNode, targets []*memberNode) []change {
	selected := map[*memberNode]bool{}
	changes := make([]change, 0, 2*len(targets))
	for _, node := range targets {
		selected[node] = true
		changes = append(changes, change{start: node.start, end: node.end})
	}
	entries := parent.inlineEntries
	lastKept := -1
	for i, entry := range entries {
		if !selected[entry] {
			lastKept = i
		}
	}
	for i, entry := range entries {
		next := parent.end - 1
		if i+1 < len(entries) {
			next = entries[i+1].start
		}
		if (selected[entry] || i == lastKept) &&
			(i < lastKept || i+1 < len(entries) || lastKept < len(entries)-1) {
			if comma := inlineComma(source, entry.end, next); comma >= 0 {
				changes = append(changes, change{start: comma, end: comma + 1})
			}
		}
	}
	return changes
}

func deleteNode(source []byte, node *memberNode) []byte {
	if node.parent == nil {
		edit := wholeAssignment(source, node)
		return splice(source, edit.start, edit.end, "")
	}
	return applyChanges(source, inlineDeletions(source, node.parent, []*memberNode{node}))
}

func addInline(source []byte, table *memberNode, text string) []byte {
	close := table.end - 1
	prefix := " "
	if entries := table.inlineEntries; len(entries) > 0 && inlineComma(source, entries[len(entries)-1].end, close) < 0 {
		prefix = ", "
	}
	return splice(source, close, close, prefix+text+" ")
}

func inlineComma(source []byte, start, end int) int {
	for i := start; i < end; i++ {
		switch source[i] {
		case ',':
			return i
		case '#':
			i = endOfLine(source[:end], i) - 1
		}
	}
	return -1
}

func addLine(source []byte, insert int, text string) []byte {
	if insert > 0 && source[insert-1] != '\n' {
		text = "\n" + text
	}
	return splice(source, insert, insert, text)
}

func splice(source []byte, begin, end int, text string) []byte {
	return append(append(bytes.Clone(source[:begin]), text...), source[end:]...)
}
