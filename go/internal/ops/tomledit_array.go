package ops

import "strings"

// editArray is an array value's elements with their decor (toml_edit
// Array), so an edit moves, drops or adds whole elements and keeps the
// rest of the text as written.
type editArray struct {
	elements      []*editValue
	trailingComma bool
	trailing      string
}

// arraySpace is ws_comment_newline inside an array: blanks, comments and
// newlines, in any order.
func arraySpace(raw string, i int) int {
	for i < len(raw) {
		switch raw[i] {
		case ' ', '\t', '\r', '\n':
			i++
		case '#':
			for i < len(raw) && raw[i] != '\n' {
				i++
			}
		default:
			return i
		}
	}
	return i
}

// parseEditArray reads an array value's text.
func parseEditArray(raw string) (*editArray, error) {
	if !strings.HasPrefix(raw, "[") {
		return nil, errEditSyntax
	}
	array := &editArray{}
	i := 1
	for {
		start := i
		i = arraySpace(raw, i)
		if i >= len(raw) {
			return nil, errEditSyntax
		}
		if raw[i] == ']' {
			array.trailing = raw[start:i]
			array.trailingComma = len(array.elements) > 0
			return array, nil
		}
		end, err := scanValue(raw, i)
		if err != nil {
			return nil, err
		}
		after := arraySpace(raw, end)
		value := &editValue{raw: raw[i:end], decor: editDecor{ptr(raw[start:i]), ptr(raw[end:after])}}
		array.elements = append(array.elements, value)
		if after >= len(raw) {
			return nil, errEditSyntax
		}
		switch raw[after] {
		case ',':
			i = after + 1
		case ']':
			return array, nil
		default:
			return nil, errEditSyntax
		}
	}
}

// String is Array's encode.
func (a *editArray) String() string {
	var b strings.Builder
	b.WriteByte('[')
	for i, value := range a.elements {
		if i > 0 {
			b.WriteByte(',')
		}
		fallback := [2]string{" ", ""}
		if i == 0 {
			fallback[0] = ""
		}
		writeValue(&b, value, fallback)
	}
	if a.trailingComma && len(a.elements) > 0 {
		b.WriteByte(',')
	}
	b.WriteString(a.trailing)
	b.WriteByte(']')
	return b.String()
}

// insert is Array::insert: a moved value keeps its decor, and a new one
// takes its position's default.
func (a *editArray) insert(index int, value *editValue) {
	a.elements = append(a.elements, nil)
	copy(a.elements[index+1:], a.elements[index:])
	a.elements[index] = value
}

// remove is Array::remove.
func (a *editArray) remove(index int) *editValue {
	value := a.elements[index]
	a.elements = append(a.elements[:index], a.elements[index+1:]...)
	return value
}
