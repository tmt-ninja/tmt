package orchestration

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"regexp"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// The reasons a refused plan document reports beside its field or position.
const (
	reasonEmpty       = "empty"
	reasonInvalidJSON = "invalid-json"
	reasonUnreadable  = "unreadable"
	reasonMissing     = "missing"
	reasonUnknown     = "unknown"
	reasonDuplicate   = "duplicate"
	reasonWrongType   = "wrong-type"
	reasonInvalid     = "invalid-value"
)

var plainMember = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

// memberPath extends a field path such as targets[0] with an object member. A
// name that is not a plain word is quoted, so untrusted text stays delimited.
func memberPath(path, name string) string {
	if !plainMember.MatchString(name) {
		return path + "[" + strconv.Quote(name) + "]"
	}
	if path == "" {
		return name
	}
	return path + "." + name
}

func elementPath(path string, index int) string {
	return path + "[" + strconv.Itoa(index) + "]"
}

func inputFailure(where, reason, detail string, location core.InputLocation) *core.RequestFailure {
	return &core.RequestFailure{Code: "ORCH_INPUT_INVALID", Status: 1, Reason: reason, Input: &location,
		Message: "Invalid plan at " + where + ": " + detail + ". Nothing was saved."}
}

// fieldFailure refuses the document member at path. The document itself has no
// field, so an empty path names its first character.
func fieldFailure(path, reason, detail string) *core.RequestFailure {
	if path == "" {
		return positionFailure(nil, 0, reason, detail)
	}
	return inputFailure(path, reason, detail, core.InputLocation{Field: path})
}

// positionFailure refuses data at a byte offset, as a line and a column that
// both count from one; the column counts characters.
func positionFailure(data []byte, offset int64, reason, detail string) *core.RequestFailure {
	before := data[:min(max(offset, 0), int64(len(data)))]
	position := core.InputPosition{Line: 1 + bytes.Count(before, []byte("\n")),
		Column: 1 + len([]rune(string(before[bytes.LastIndexByte(before, '\n')+1:])))}
	return inputFailure("line "+strconv.Itoa(position.Line)+", column "+strconv.Itoa(position.Column),
		reason, detail, core.InputLocation{Position: &position})
}

// checkDocument admits one syntactically valid JSON value without duplicate
// member names at any depth.
func checkDocument(data []byte) error {
	if len(bytes.Trim(data, " \t\r\n")) == 0 {
		return positionFailure(nil, 0, reasonEmpty, "the document is empty")
	}
	var value jsontext.Value
	err := json.Unmarshal(data, &value)
	if err == nil {
		return nil
	}
	var syntax *jsontext.SyntacticError
	if !errors.As(err, &syntax) {
		return positionFailure(data, int64(len(data)), reasonInvalidJSON, "not valid JSON")
	}
	if errors.Is(err, jsontext.ErrDuplicateName) {
		path := pointerPath(data, syntax.JSONPointer)
		return fieldFailure(path, reasonDuplicate, "the field appears more than once")
	}
	return positionFailure(data, syntax.ByteOffset, reasonInvalidJSON, "not valid JSON")
}

// pointerPath renders a JSON pointer into data as a field path. Whether a
// numeric token is an array index or a member name depends on its container.
func pointerPath(data []byte, pointer jsontext.Pointer) string {
	arrays := map[jsontext.Pointer]bool{}
	decoder := jsontext.NewDecoder(bytes.NewReader(data))
	for {
		token, err := decoder.ReadToken()
		if err != nil {
			break
		}
		if token.Kind() == '[' {
			arrays[decoder.StackPointer()] = true
		}
	}
	path, container := "", jsontext.Pointer("")
	for token := range pointer.Tokens() {
		if index, err := strconv.Atoi(token); err == nil && arrays[container] {
			path = elementPath(path, index)
		} else {
			path = memberPath(path, token)
		}
		container = container.AppendToken(token)
	}
	return path
}

// readMembers reads one checked JSON object into out, whose fields are raw
// members, and refuses a member out does not declare.
func readMembers(raw jsontext.Value, path string, out any) error {
	switch {
	case len(raw) == 0:
		return fieldFailure(path, reasonMissing, "the field is missing")
	case raw.Kind() != '{':
		return fieldFailure(path, reasonWrongType, "expected an object")
	}
	err := json.Unmarshal(raw, out, json.RejectUnknownMembers(true))
	if err == nil {
		return nil
	}
	var semantic *json.SemanticError
	if errors.As(err, &semantic) && errors.Is(err, json.ErrUnknownName) {
		return fieldFailure(memberPath(path, semantic.JSONPointer.LastToken()), reasonUnknown, "the field is not known here")
	}
	return fieldFailure(path, reasonInvalid, "could not read this value")
}

// jsonType is a member's expected JSON kind and how a refusal describes it.
type jsonType struct {
	kind jsontext.Kind
	text string
}

var (
	textType    = jsonType{'"', "a string"}
	numberType  = jsonType{'0', "a whole number in range"}
	booleanType = jsonType{'t', "true or false"}
	arrayType   = jsonType{'[', "an array"}
	daysType    = jsonType{'[', "an array of whole numbers"}
)

// readMember reads one required member; null never stands for a value.
func readMember(raw jsontext.Value, path string, want jsonType, out any) error {
	if len(raw) == 0 {
		return fieldFailure(path, reasonMissing, "the field is missing")
	}
	if json.Unmarshal(raw, out) == nil && raw.Kind() != 'n' {
		return nil
	}
	reason := reasonWrongType
	if raw.Kind() == want.kind && want != daysType {
		reason = reasonInvalid
	}
	return fieldFailure(path, reason, "expected "+want.text)
}
