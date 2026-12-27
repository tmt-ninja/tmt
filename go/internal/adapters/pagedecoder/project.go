package colabdecoder

import (
	"github.com/reearth/ygo/crdt"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// declaredRoots are the roots the child declares before it applies a
// namespace's updates: their types come from the declaration, not the bytes.
func declare(doc *crdt.Doc, namespace string) {
	if namespace == "content" {
		doc.GetText("html")
		doc.GetMap("meta")
		return
	}
	for _, name := range colabschema.OwnRoots {
		doc.GetMap(name)
	}
}

// project is the native child's projection of a complete document: every
// root of the namespace read through both its map and sequence aspects, no
// pending structs or deletions, no foreign root, then the closed schema.
func project(doc *crdt.Doc, namespace string) (map[string]any, error) {
	if pending := doc.PendingStats(); pending.Items != 0 || pending.DeleteRanges != 0 {
		return nil, ErrRejected
	}
	shape, err := scanState(crdt.EncodeStateAsUpdateV1(doc, nil))
	if err != nil || !shape.textsHoldOnlyStrings() {
		return nil, ErrRejected
	}
	roots := make(map[string]any)
	if namespace == "own" {
		for name := range shape.roots {
			if !isOwnRoot(name) {
				return nil, ErrRejected
			}
		}
		for _, name := range colabschema.OwnRoots {
			values, err := mapValues(doc.GetMap(name), shape.roots[name], name)
			if err != nil {
				return nil, err
			}
			roots[name] = values
		}
		if colabschema.ValidateOwn(roots) != nil {
			return nil, ErrRejected
		}
		return roots, nil
	}
	meta := doc.GetMap("meta")
	pageType, typed := meta.Get("pageType")
	blocksPage := pageType == "blocks"
	blocks, hasBlocks := shape.roots["blocks"]
	// A page reverted from blocks keeps its emptied `blocks` root: a root can
	// only be emptied. It is admitted while empty on a page with no type.
	emptiedBlocks := !blocksPage && !typed && hasBlocks && blocks.MapEntries == 0 && blocks.SequenceLength == 0
	for name := range shape.roots {
		switch {
		case name == "html", name == "meta", name == "blocks" && (blocksPage || emptiedBlocks):
		default:
			return nil, ErrRejected
		}
	}
	html := shape.roots["html"]
	if html.MapEntries != 0 || html.NonString {
		return nil, ErrRejected
	}
	text := doc.GetText("html")
	for _, delta := range text.ToDelta() {
		if _, ok := delta.Insert.(string); !ok || len(delta.Attributes) != 0 {
			return nil, ErrRejected
		}
	}
	roots["html"] = text.ToString()
	if roots["meta"], err = mapValues(meta, shape.roots["meta"], "meta"); err != nil {
		return nil, err
	}
	if blocksPage {
		value := map[string]any{}
		if hasBlocks {
			if blocks.SequenceLength != 0 {
				return nil, ErrRejected
			}
			if value, err = projectBlocks(doc.GetMap("blocks")); err != nil {
				return nil, err
			}
		}
		roots["blocks"] = value
	}
	if colabschema.ValidateContent(roots) != nil {
		return nil, ErrRejected
	}
	return roots, nil
}

func isOwnRoot(name string) bool {
	for _, root := range colabschema.OwnRoots {
		if root == name {
			return true
		}
	}
	return false
}

// mapValues reads a map root holding only plain values. An own root leaves
// out its retired records.
func mapValues(m *crdt.YMap, shape typeShape, root string) (map[string]any, error) {
	if shape.SequenceLength != 0 {
		return nil, ErrRejected
	}
	values := make(map[string]any)
	for _, key := range m.Keys() {
		raw, _ := m.Get(key)
		value, ok := plainValue(raw)
		if !ok {
			return nil, ErrRejected
		}
		if root != "meta" && colabschema.RetiredRecord(root, value) {
			continue
		}
		values[key] = value
	}
	return values, nil
}

// plainValue admits an Any value and refuses a nested type or document.
func plainValue(raw any) (any, bool) {
	switch raw.(type) {
	case *crdt.YMap, *crdt.YText, *crdt.YArray, *crdt.YXmlFragment, *crdt.YXmlElement, *crdt.YXmlText, *crdt.Doc:
		return nil, false
	}
	return projectedAny(raw)
}

// projectBlocks reads a page of blocks' `blocks` root into the value
// colabschema.ValidateBlocks takes: each block a nested map whose type,
// parent and position are strings, props plain values, its text and a
// row's cells Y.Text runs.
func projectBlocks(blocks *crdt.YMap) (map[string]any, error) {
	out := make(map[string]any)
	for _, id := range blocks.Keys() {
		raw, _ := blocks.Get(id)
		block, ok := raw.(*crdt.YMap)
		if !ok {
			return nil, ErrRejected
		}
		typeValue, _ := block.Get("type")
		kind, ok := typeValue.(string)
		if !ok {
			return nil, ErrRejected
		}
		value := make(map[string]any)
		for _, key := range block.Keys() {
			field, _ := block.Get(key)
			var projected any
			switch key {
			case "type", "parent", "pos":
				text, ok := field.(string)
				if !ok {
					return nil, ErrRejected
				}
				projected = text
			case "deleted":
				plain, ok := plainValue(field)
				if !ok {
					return nil, ErrRejected
				}
				projected = plain
			case "props":
				props, ok := field.(*crdt.YMap)
				if !ok {
					return nil, ErrRejected
				}
				values := make(map[string]any)
				for _, name := range props.Keys() {
					prop, _ := props.Get(name)
					plain, ok := plainValue(prop)
					if !ok {
						return nil, ErrRejected
					}
					values[name] = plain
				}
				projected = values
			case "text":
				text, ok := field.(*crdt.YText)
				if !ok {
					return nil, ErrRejected
				}
				read, ok := readText(text, colabschema.RichBlock(kind))
				if !ok {
					return nil, ErrRejected
				}
				projected = read
			case "cells":
				cells, ok := field.(*crdt.YMap)
				if !ok || kind != "row" {
					return nil, ErrRejected
				}
				values := make(map[string]any)
				for _, column := range cells.Keys() {
					cell, _ := cells.Get(column)
					text, ok := cell.(*crdt.YText)
					if !ok {
						return nil, ErrRejected
					}
					read, ok := readText(text, true)
					if !ok {
						return nil, ErrRejected
					}
					values[column] = read
				}
				projected = values
			default:
				return nil, ErrRejected
			}
			value[key] = projected
		}
		out[id] = value
	}
	return out, nil
}

// readText reads a Y.Text as `{"s","marks"}`: only string runs, each mark in
// the closed set with a flag set to true or a valued mark to its string.
func readText(text *crdt.YText, rich bool) (map[string]any, bool) {
	var runs []colabschema.TextRun
	for _, delta := range text.ToDelta() {
		piece, ok := delta.Insert.(string)
		if !ok {
			return nil, false
		}
		marks := make(map[string]*string, len(delta.Attributes))
		for name, value := range delta.Attributes {
			switch value := value.(type) {
			case bool:
				if !value || !colabschema.IsFlagMark(name) {
					return nil, false
				}
				marks[name] = nil
			case string:
				if colabschema.IsFlagMark(name) {
					return nil, false
				}
				marks[name] = &value
			default:
				return nil, false
			}
		}
		runs = append(runs, colabschema.TextRun{Text: piece, Marks: marks})
	}
	value, ok := colabschema.RichTextValue(runs)
	if !ok || !rich && len(value["marks"].([]any)) != 0 {
		return nil, false
	}
	return value, true
}
