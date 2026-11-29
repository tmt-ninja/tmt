package workspace

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"math"
	"math/bits"
	"slices"
	"strconv"
	"strings"
)

const (
	maxLayoutBytes = 8196
	maxLayoutDepth = 64
)

var errLayout = errors.New("Malformed saved tmux layout.")

type layoutCell struct {
	width, height, left, top uint16
	kind                     byte
	pane                     uint32
	children                 []layoutCell
}

type savedLayout struct {
	tiled           layoutCell
	floating        []uint32
	creationOrdered bool // frontmost first
}

func parseSavedLayout(value string) (savedLayout, error) {
	if len(value) > maxLayoutBytes {
		return savedLayout{}, errLayout
	}
	if isJSONLayout(value) {
		return parseJSONLayout(value)
	}
	if len(value) < 6 || value[4] != ',' {
		return savedLayout{}, errLayout
	}
	for _, digit := range value[:4] {
		if !strings.ContainsRune("0123456789abcdefABCDEF", digit) {
			return savedLayout{}, errLayout
		}
	}
	checksum, _ := strconv.ParseUint(value[:4], 16, 16)
	body := value[5:]
	if uint16(checksum) != savedLayoutChecksum(body) {
		return savedLayout{}, errLayout
	}
	parser := legacyLayoutParser{remaining: body, panes: make(map[uint32]bool)}
	root := parser.cell(0)
	if parser.invalid || parser.remaining != "" || !validLayoutRoot(root) {
		return savedLayout{}, errLayout
	}
	return savedLayout{tiled: root, creationOrdered: true}, nil
}

func isJSONLayout(value string) bool {
	return strings.HasPrefix(strings.TrimLeft(value, " \t\r\n"), "{")
}

func savedLayoutChecksum(body string) uint16 {
	var checksum uint16
	for i := range len(body) {
		checksum = bits.RotateLeft16(checksum, -1) + uint16(body[i])
	}
	return checksum
}

func validLayoutRoot(root layoutCell) bool {
	return root.left == 0 && root.top == 0 && validLayoutGeometry(root)
}

func validLayoutGeometry(cell layoutCell) bool {
	if cell.width == 0 || cell.height == 0 {
		return false
	}
	if cell.kind == 'p' {
		return true
	}
	if len(cell.children) < 2 {
		return false
	}
	horizontal := cell.kind == 'h'
	position, extent := uint32(cell.top), uint32(cell.height)
	if horizontal {
		position, extent = uint32(cell.left), uint32(cell.width)
	}
	end := position + extent
	for _, child := range cell.children {
		if !validLayoutGeometry(child) {
			return false
		}
		if horizontal {
			if child.height != cell.height || child.top != cell.top || uint32(child.left) != position {
				return false
			}
			position += uint32(child.width) + 1
		} else {
			if child.width != cell.width || child.left != cell.left || uint32(child.top) != position {
				return false
			}
			position += uint32(child.height) + 1
		}
	}
	return position-1 == end
}

type legacyLayoutParser struct {
	remaining string
	panes     map[uint32]bool
	invalid   bool
}

func (p *legacyLayoutParser) take(ch byte) bool {
	if p.remaining == "" || p.remaining[0] != ch {
		return false
	}
	p.remaining = p.remaining[1:]
	return true
}

func (p *legacyLayoutParser) number(delimiter byte, bits int) uint64 {
	n := 0
	for n < len(p.remaining) && p.remaining[n] >= '0' && p.remaining[n] <= '9' {
		n++
	}
	value, err := strconv.ParseUint(p.remaining[:n], 10, bits)
	p.remaining = p.remaining[n:]
	if err != nil || (delimiter != 0 && !p.take(delimiter)) {
		p.invalid = true
	}
	return value
}

func (p *legacyLayoutParser) cell(depth int) layoutCell {
	if depth >= maxLayoutDepth {
		p.invalid = true
		return layoutCell{}
	}
	cell := layoutCell{
		width: uint16(p.number('x', 16)), height: uint16(p.number(',', 16)),
		left: uint16(p.number(',', 16)), top: uint16(p.number(0, 16)),
	}
	if p.invalid {
		return cell
	}
	if p.take(',') {
		cell.kind, cell.pane = 'p', uint32(p.number(0, 32))
		if p.panes[cell.pane] || len(p.panes) >= maxPanes {
			p.invalid = true
		}
		p.panes[cell.pane] = true
		return cell
	}
	var close byte
	switch {
	case p.take('{'):
		cell.kind, close = 'h', '}'
	case p.take('['):
		cell.kind, close = 'v', ']'
	default:
		p.invalid = true
		return cell
	}
	for {
		cell.children = append(cell.children, p.cell(depth+1))
		if p.invalid || !p.take(',') {
			break
		}
	}
	if !p.take(close) {
		p.invalid = true
	}
	return cell
}

type layoutFloat struct {
	pane  uint32
	order uint16
}

type jsonLayoutParser struct {
	panes, indexes, last map[uint32]bool
	active               bool
	previousIndex        uint32
	creationOrdered      bool
	floating             []layoutFloat
	invalid              bool
}

func parseJSONLayout(value string) (savedLayout, error) {
	parser := jsonLayoutParser{
		panes: make(map[uint32]bool), indexes: make(map[uint32]bool), last: make(map[uint32]bool),
		creationOrdered: true,
	}
	var document map[string]jsontext.Value
	// tmux emits literal ASCII keys, types and pane IDs without escapes.
	if strings.Contains(value, "\\") || json.Unmarshal([]byte(value), &document) != nil ||
		len(document) != 2 || string(document["V"]) != "2" {
		return savedLayout{}, errLayout
	}
	root := parser.cell(document["L"], 0)
	if parser.invalid {
		return savedLayout{}, errLayout
	}
	slices.SortFunc(parser.floating, func(a, b layoutFloat) int { return int(a.order) - int(b.order) })
	floating := make([]uint32, 0, len(parser.floating))
	for i, pane := range parser.floating {
		if i > 0 && parser.floating[i-1].order == pane.order {
			return savedLayout{}, errLayout
		}
		floating = append(floating, pane.pane)
	}
	if len(floating) != 0 {
		root.children = slices.DeleteFunc(root.children, func(cell layoutCell) bool {
			return cell.kind == 'p' && slices.Contains(floating, cell.pane)
		})
		if len(root.children) == 1 {
			only := root.children[0]
			if only.width != root.width || only.height != root.height || only.left != root.left || only.top != root.top {
				return savedLayout{}, errLayout
			}
			root = only
		}
	}
	if !validLayoutRoot(root) {
		return savedLayout{}, errLayout
	}
	return savedLayout{tiled: root, floating: floating, creationOrdered: parser.creationOrdered}, nil
}

func (p *jsonLayoutParser) number(value jsontext.Value, limit uint64) uint32 {
	n, err := strconv.ParseUint(string(value), 10, 32)
	if value.Kind() != '0' || err != nil || n > limit {
		p.invalid = true
	}
	return uint32(n)
}

func (p *jsonLayoutParser) cell(value jsontext.Value, depth int) layoutCell {
	var fields map[string]jsontext.Value
	if depth >= maxLayoutDepth || value.Kind() != '{' || json.Unmarshal(value, &fields) != nil {
		p.invalid = true
		return layoutCell{}
	}
	cell := layoutCell{
		width: uint16(p.number(fields["w"], math.MaxUint16)), height: uint16(p.number(fields["h"], math.MaxUint16)),
		left: uint16(p.number(fields["x"], math.MaxUint16)), top: uint16(p.number(fields["y"], math.MaxUint16)),
	}
	switch string(fields["t"]) {
	case `"p"`:
		cell.kind, cell.pane = 'p', p.leaf(fields, depth)
	case `"h"`, `"v"`:
		cell.kind = fields["t"][1]
		var children []jsontext.Value
		if len(fields) != 6 || fields["c"].Kind() != '[' ||
			json.Unmarshal(fields["c"], &children) != nil || len(children) > maxPanes {
			p.invalid = true
			return cell
		}
		for _, child := range children {
			if p.invalid {
				break
			}
			cell.children = append(cell.children, p.cell(child, depth+1))
		}
	default:
		p.invalid = true
	}
	return cell
}

func (p *jsonLayoutParser) leaf(fields map[string]jsontext.Value, depth int) uint32 {
	for key := range fields {
		switch key {
		case "t", "w", "h", "x", "y", "i", "I", "a", "l", "z":
		default:
			p.invalid = true
		}
	}
	var id string
	if json.Unmarshal(fields["I"], &id) != nil || !strings.HasPrefix(id, "%") {
		p.invalid = true
		return 0
	}
	n, err := strconv.ParseUint(id[1:], 10, 32)
	pane := uint32(n)
	if err != nil || "%"+strconv.FormatUint(n, 10) != id || p.panes[pane] || len(p.panes) >= maxPanes {
		p.invalid = true
	}
	p.panes[pane] = true
	index := p.number(fields["i"], math.MaxInt32)
	if p.indexes[index] {
		p.invalid = true
	}
	p.indexes[index] = true
	switch active := string(fields["a"]); active {
	case "":
	case "false", "true":
		if fields["l"] != nil || active == "true" && p.active {
			p.invalid = true
		}
		p.active = p.active || active == "true"
	default:
		p.invalid = true
	}
	if last := fields["l"]; last != nil {
		index := p.number(last, math.MaxInt32)
		if p.last[index] {
			p.invalid = true
		}
		p.last[index] = true
	}
	if z := fields["z"]; z != nil {
		if depth != 1 {
			p.invalid = true
		}
		p.floating = append(p.floating, layoutFloat{pane, uint16(p.number(z, math.MaxUint16))})
	} else {
		p.creationOrdered = p.creationOrdered && p.previousIndex <= index
		p.previousIndex = index
	}
	return pane
}
