package ops

import (
	"strconv"
	"unicode"
)

// Section filters: a small boolean language over row fields, such as
// `pending or state = blocked` (filter.rs). It compares text only.

const (
	filterMaxLength = 1024
	filterMaxDepth  = 32
)

// Row gives a row's field values by name.
type Row interface {
	Value(field string) (string, bool)
}

// JSONRow looks fields up in the public row projection.
type JSONRow struct{ Document any }

// Value implements Row (filter.rs `impl Row for Value`).
func (r JSONRow) Value(field string) (string, bool) {
	switch field {
	case "name", "member":
		return Str(Path(r.Document, "name"))
	case "waiting_on_you":
		if items, ok := Arr(Path(r.Document, "waitingOnYou")); ok && len(items) > 0 {
			return "true", true
		}
		return "", false
	case "activity":
		return Str(Path(r.Document, "activity", "activity"))
	}
	if text, ok := Str(Path(r.Document, field)); ok {
		return text, true
	}
	return Str(Path(r.Document, "fields", field))
}

type filterKind uint8

const (
	filterHas filterKind = iota
	filterEquals
	filterDiffers
	filterNot
	filterAnd
	filterOr
)

// Filter is a parsed section filter.
type Filter struct {
	kind         filterKind
	field, value string
	left, right  *Filter
}

// Matches evaluates the filter on a row.
func (f *Filter) Matches(row Row) bool {
	switch f.kind {
	case filterHas:
		value, ok := row.Value(f.field)
		return ok && value != ""
	case filterEquals:
		value, ok := row.Value(f.field)
		return ok && value == f.value
	case filterDiffers:
		value, ok := row.Value(f.field)
		return !ok || value != f.value
	case filterNot:
		return !f.left.Matches(row)
	case filterAnd:
		return f.left.Matches(row) && f.right.Matches(row)
	}
	return f.left.Matches(row) || f.right.Matches(row)
}

type tokenKind uint8

const (
	tokenWord tokenKind = iota
	tokenQuoted
	tokenOpen
	tokenClose
	tokenEquals
	tokenDiffers
)

type filterToken struct {
	kind tokenKind
	text string
}

func (t filterToken) describe() string {
	switch t.kind {
	case tokenWord:
		return "'" + t.text + "'"
	case tokenQuoted:
		return "\"" + t.text + "\""
	case tokenOpen:
		return "'('"
	case tokenClose:
		return "')'"
	case tokenEquals:
		return "'='"
	}
	return "'!='"
}

func wordChar(c rune) bool {
	return c < 0x80 && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') ||
		c == '_' || c == '-' || c == '.' || c == ':' || c == '/' || c == '#'
}

// isControl is Rust's char::is_control (general category Cc).
func isControl(c rune) bool { return unicode.Is(unicode.Cc, c) }

func tokenizeFilter(text string) ([]filterToken, string) {
	var tokens []filterToken
	chars := []rune(text)
	for i := 0; i < len(chars); {
		c := chars[i]
		switch {
		case c == ' ' || c == '\t':
			i++
		case c == '(':
			tokens = append(tokens, filterToken{kind: tokenOpen})
			i++
		case c == ')':
			tokens = append(tokens, filterToken{kind: tokenClose})
			i++
		case c == '=':
			tokens = append(tokens, filterToken{kind: tokenEquals})
			i++
		case c == '!':
			if i+1 >= len(chars) || chars[i+1] != '=' {
				return nil, "'!' must be followed by '='"
			}
			tokens = append(tokens, filterToken{kind: tokenDiffers})
			i += 2
		case c == '"':
			i++
			var quoted []rune
			for {
				if i >= len(chars) {
					return nil, "unterminated quoted value"
				}
				ch := chars[i]
				i++
				if ch == '"' {
					break
				}
				if ch == '\\' {
					if i < len(chars) && (chars[i] == '"' || chars[i] == '\\') {
						quoted = append(quoted, chars[i])
						i++
						continue
					}
					return nil, `only \" and \\ escapes are allowed`
				}
				if isControl(ch) {
					return nil, "control characters are not allowed"
				}
				quoted = append(quoted, ch)
			}
			tokens = append(tokens, filterToken{kind: tokenQuoted, text: string(quoted)})
		case wordChar(c):
			start := i
			for i < len(chars) && wordChar(chars[i]) {
				i++
			}
			tokens = append(tokens, filterToken{kind: tokenWord, text: string(chars[start:i])})
		default:
			return nil, "unexpected character '" + string(c) + "'"
		}
	}
	return tokens, ""
}

type filterParser struct {
	tokens []filterToken
	next   int
}

// ParseFilter parses a section filter; the error is filter.rs's text.
func ParseFilter(text string) (*Filter, string) {
	if len(text) > filterMaxLength {
		return nil, "a filter is at most " + strconv.Itoa(filterMaxLength) + " bytes"
	}
	tokens, problem := tokenizeFilter(text)
	if problem != "" {
		return nil, problem
	}
	p := &filterParser{tokens: tokens}
	filter, problem := p.or(0)
	if problem != "" {
		return nil, problem
	}
	if p.next < len(p.tokens) {
		return nil, "unexpected " + p.tokens[p.next].describe()
	}
	return filter, ""
}

func (p *filterParser) keyword(word string) bool {
	if p.next < len(p.tokens) && p.tokens[p.next].kind == tokenWord && p.tokens[p.next].text == word {
		p.next++
		return true
	}
	return false
}

func (p *filterParser) or(depth int) (*Filter, string) {
	left, problem := p.and(depth)
	for problem == "" && p.keyword("or") {
		var right *Filter
		if right, problem = p.and(depth); problem == "" {
			left = &Filter{kind: filterOr, left: left, right: right}
		}
	}
	return left, problem
}

func (p *filterParser) and(depth int) (*Filter, string) {
	left, problem := p.not(depth)
	for problem == "" && p.keyword("and") {
		var right *Filter
		if right, problem = p.not(depth); problem == "" {
			left = &Filter{kind: filterAnd, left: left, right: right}
		}
	}
	return left, problem
}

func (p *filterParser) not(depth int) (*Filter, string) {
	if depth > filterMaxDepth {
		return nil, "filters nest at most " + strconv.Itoa(filterMaxDepth) + " levels"
	}
	if p.keyword("not") {
		inner, problem := p.not(depth + 1)
		if problem != "" {
			return nil, problem
		}
		return &Filter{kind: filterNot, left: inner}, ""
	}
	return p.atom(depth)
}

func (p *filterParser) atom(depth int) (*Filter, string) {
	if p.next >= len(p.tokens) {
		return nil, "the filter ends early"
	}
	token := p.tokens[p.next]
	p.next++
	switch {
	case token.kind == tokenOpen:
		inner, problem := p.or(depth + 1)
		if problem != "" {
			return nil, problem
		}
		if p.next >= len(p.tokens) || p.tokens[p.next].kind != tokenClose {
			return nil, "missing ')'"
		}
		p.next++
		return inner, ""
	case token.kind == tokenWord && token.text != "and" && token.text != "or" && token.text != "not":
		if p.next >= len(p.tokens) || p.tokens[p.next].kind != tokenEquals && p.tokens[p.next].kind != tokenDiffers {
			return &Filter{kind: filterHas, field: token.text}, ""
		}
		kind := filterEquals
		if p.tokens[p.next].kind == tokenDiffers {
			kind = filterDiffers
		}
		p.next++
		if p.next >= len(p.tokens) || p.tokens[p.next].kind != tokenWord && p.tokens[p.next].kind != tokenQuoted {
			return nil, "'" + token.text + "' needs a value to compare"
		}
		value := p.tokens[p.next].text
		p.next++
		return &Filter{kind: kind, field: token.text, value: value}, ""
	}
	return nil, "expected a field, found " + token.describe()
}
