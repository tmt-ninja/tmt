package ops

import (
	"strconv"
	"strings"
)

// Template is text with {field} placeholders (template.rs).
type Template struct{ parts []templatePart }

type templatePart struct {
	field bool
	text  string
}

const defaultCopy = "{name}: {task} ({state})"

func templateFieldName(name string) bool {
	if path, ok := strings.CutPrefix(name, "row:"); ok || strings.HasPrefix(name, "ops:") {
		if !ok {
			path = name[len("ops:"):]
		}
		if !strings.HasPrefix(path, "/") || strings.IndexFunc(path, isControl) >= 0 {
			return false
		}
		for _, part := range strings.Split(path, "~")[1:] {
			if !strings.HasPrefix(part, "0") && !strings.HasPrefix(part, "1") {
				return false
			}
		}
		return true
	}
	if name == "" || !(name[0] >= 'a' && name[0] <= 'z') {
		return false
	}
	for _, b := range []byte(name[1:]) {
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_' || b == '-') {
			return false
		}
	}
	return true
}

// ParseTemplate reads a template; the error is template.rs's text.
func ParseTemplate(text string) (Template, string) {
	var parts []templatePart
	var literal strings.Builder
	chars := []rune(text)
	for i := 0; i < len(chars); i++ {
		c := chars[i]
		switch {
		case c == '{' && i+1 < len(chars) && chars[i+1] == '{':
			literal.WriteRune('{')
			i++
		case c == '}' && i+1 < len(chars) && chars[i+1] == '}':
			literal.WriteRune('}')
			i++
		case c == '{':
			if literal.Len() > 0 {
				parts = append(parts, templatePart{text: literal.String()})
				literal.Reset()
			}
			var name strings.Builder
			closed := false
			for i++; i < len(chars); i++ {
				if chars[i] == '}' {
					closed = true
					break
				}
				name.WriteRune(chars[i])
			}
			if !closed {
				return Template{}, "unclosed '{'"
			}
			if !templateFieldName(name.String()) {
				return Template{}, "'{" + name.String() + "}' is not a field name"
			}
			parts = append(parts, templatePart{field: true, text: name.String()})
		case c == '}':
			return Template{}, "unmatched '}'"
		default:
			literal.WriteRune(c)
		}
	}
	if literal.Len() > 0 {
		parts = append(parts, templatePart{text: literal.String()})
	}
	return Template{parts}, ""
}

// Literal is the template's text when it has no field.
func (t Template) Literal() (string, bool) {
	if len(t.parts) == 1 && !t.parts[0].field {
		return t.parts[0].text, true
	}
	return "", false
}

// Source writes the template back with braces escaped.
func (t Template) Source() string {
	var b strings.Builder
	for _, part := range t.parts {
		if part.field {
			b.WriteString("{" + part.text + "}")
		} else {
			b.WriteString(strings.NewReplacer("{", "{{", "}", "}}").Replace(part.text))
		}
	}
	return b.String()
}

// UsesField reports a {name} placeholder.
func (t Template) UsesField(name string) bool {
	for _, part := range t.parts {
		if part.field && part.text == name {
			return true
		}
	}
	return false
}

// TemplateParameters are what placeholders resolve against.
type TemplateParameters struct {
	Row       any
	Ops       any
	BoardPane *string
}

func (t Template) fillWith(resolve func(string) (string, string)) (string, string) {
	var b strings.Builder
	for _, part := range t.parts {
		if !part.field {
			b.WriteString(part.text)
			continue
		}
		value, problem := resolve(part.text)
		if problem != "" {
			return "", problem
		}
		b.WriteString(value)
	}
	return b.String(), ""
}

// Fill resolves every placeholder.
func (t Template) Fill(p TemplateParameters) (string, string) {
	return t.fillWith(p.Resolve)
}

// Argument fills an argv element, refusing a leading field that starts with -.
func (t Template) Argument(p TemplateParameters) (string, string) {
	filled, problem := t.Fill(p)
	if problem != "" {
		return "", problem
	}
	if len(t.parts) > 0 && t.parts[0].field && strings.HasPrefix(filled, "-") {
		return "", t.parts[0].text + " starts with '-' and would be read as an option; refused"
	}
	return filled, ""
}

func unescapePointer(part string) string {
	return strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
}

// pointer is serde_json Value::pointer (RFC 6901).
func pointer(document any, path string) (any, bool) {
	if path == "" {
		return document, true
	}
	if !strings.HasPrefix(path, "/") {
		return nil, false
	}
	for _, part := range strings.Split(path, "/")[1:] {
		part = unescapePointer(part)
		switch typed := document.(type) {
		case *Object:
			if !typed.Has(part) {
				return nil, false
			}
			document = typed.Get(part)
		case []any:
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 || index >= len(typed) || part != strconv.Itoa(index) {
				return nil, false
			}
			document = typed[index]
		default:
			return nil, false
		}
	}
	return document, true
}

func parameterPath(path string) bool {
	parts := strings.Split(path, "/")
	root := ""
	if len(parts) > 1 {
		root = unescapePointer(parts[1])
	}
	return root != "annotation" && root != "waitingOnYou" && root != "receipt"
}

func failedNames(row any) []string {
	var names []string
	failed, _ := Arr(Path(row, "failed"))
	for _, value := range failed {
		if name, ok := Str(value); ok {
			names = append(names, name)
		}
	}
	return names
}

func containsString(list []string, item string) bool {
	for _, value := range list {
		if value == item {
			return true
		}
	}
	return false
}

func failedPath(row any, path string) bool {
	parts := strings.Split(path, "/")
	if len(parts) < 3 || unescapePointer(parts[1]) != "fields" {
		return false
	}
	return containsString(failedNames(row), unescapePointer(parts[2]))
}

// fieldValue is template.rs field_value.
func fieldValue(row any, field string) (string, bool) {
	switch field {
	case "board_pane":
		return "", false
	case "name", "id", "lifetime", "presence", "state", "pending", "note":
		return Str(Path(row, field))
	case "member":
		return Str(Path(row, "name"))
	case "pane":
		return Str(Path(row, "pane", "id"))
	case "target":
		return Str(Path(row, "pane", "target"))
	case "cwd":
		return Str(Path(row, "pane", "cwd"))
	case "host", "session", "window":
		return Str(Path(row, "pane", "location", field))
	case "activity":
		return Str(Path(row, "activity", "activity"))
	}
	return Str(Path(row, "fields", field))
}

// Resolve is Parameters::resolve.
func (p TemplateParameters) Resolve(field string) (string, string) {
	missing := field + " is unavailable for this row"
	if field == "board_pane" {
		if p.BoardPane != nil && *p.BoardPane != "" {
			return *p.BoardPane, ""
		}
		return "", "board_pane is empty for this row"
	}
	var document any
	path, pointed := "", false
	if rest, ok := strings.CutPrefix(field, "row:"); ok {
		document, path, pointed = p.Row, rest, true
	} else if rest, ok := strings.CutPrefix(field, "ops:"); ok {
		if p.Ops == nil {
			return "", missing
		}
		document, path, pointed = p.Ops, rest, true
	}
	if pointed {
		if !parameterPath(path) || failedPath(document, path) {
			return "", missing
		}
		value, _ := pointer(document, path)
		switch typed := value.(type) {
		case string:
			if typed != "" {
				return typed, ""
			}
		case Number, bool:
			return Encode(typed), ""
		}
		return "", missing
	}
	switch field {
	case "name", "id", "member", "lifetime", "presence", "pane", "target", "cwd", "host", "session", "window", "activity":
	default:
		if containsString(failedNames(p.Row), field) {
			return "", missing
		}
	}
	if value, ok := fieldValue(p.Row, field); ok && value != "" {
		return value, ""
	}
	return "", field + " is empty for this row"
}
