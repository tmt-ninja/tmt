package extobjects

import (
	"bytes"
	"encoding/binary"
	"encoding/json/jsontext"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"
)

// DecodeLength is the body length a big-endian prefix announces, within the
// frame bounds. Nothing is allocated from it: a caller reads exactly this many
// bytes only after it passed.
func DecodeLength(prefix [4]byte) (int, error) { return decodeLength(prefix, FrameBytes) }

// DecodeLengthForVersion applies the negotiated carrier version's cap.
func DecodeLengthForVersion(prefix [4]byte, version uint8) (int, error) {
	switch version {
	case 1, 2, 5:
		return decodeLength(prefix, FrameBytes)
	case 3, 4:
		return decodeLength(prefix, V3FrameBytes)
	}
	return 0, ErrValue
}

func decodeLength(prefix [4]byte, limit int) (int, error) {
	announced := int(binary.BigEndian.Uint32(prefix[:]))
	if announced < MinFrameBytes || announced > limit {
		return 0, ErrLength
	}
	return announced, nil
}

// node is one admitted JSON value. Numbers keep their token text, names and
// strings their decoded text; lone marks a string whose escapes spell a lone
// UTF-16 surrogate, which the native parser refuses only when it decodes it.
type node struct {
	kind    byte // '{', '[', '"', 'n', 't', 'f', '0'
	members []member
	items   []*node
	text    string
	lone    bool
	span    int // bytes of the value as it was received
}

type member struct {
	name string
	lone bool
	val  *node
}

// strictValue admits one JSON body of at most limit bytes. It is refused when
// it is oversized, not UTF-8, not one complete JSON value, nested deeper than
// JSONDepth, repeats a member name after decoding escapes, names a member with
// serde's private marker prefix, or holds a number token that is not a
// canonical unsigned integer within the JSON-safe range. The checks run in the
// native crate's order, so the first refusal is the same class.
func strictValue(body []byte, limit int) (*node, error) {
	if len(body) > limit {
		return nil, ErrLength
	}
	if !utf8.Valid(body) {
		return nil, ErrUTF8
	}
	decoder := jsontext.NewDecoder(bytes.NewReader(body),
		jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))
	root, err := parseNode(decoder, body)
	if err != nil {
		return nil, ErrSyntax
	}
	rest := bytes.TrimLeft(body[decoder.InputOffset():], " \t\r\n")
	if len(rest) != 0 {
		return nil, ErrTrailing
	}
	if err := admit(root, 1); err != nil {
		return nil, err
	}
	// The native parser decodes string values only after admission.
	if hasLoneString(root) {
		return nil, ErrSyntax
	}
	return root, nil
}

func parseNode(decoder *jsontext.Decoder, body []byte) (*node, error) {
	switch decoder.PeekKind() {
	case '{':
		start := valueStart(body, decoder.InputOffset())
		if _, err := decoder.ReadToken(); err != nil {
			return nil, err
		}
		object := &node{kind: '{'}
		defer func() { object.span = int(decoder.InputOffset()) - start }()
		for decoder.PeekKind() != '}' {
			raw, err := decoder.ReadValue()
			if err != nil {
				return nil, err
			}
			name, lone, err := unquote(raw)
			if err != nil {
				return nil, err
			}
			value, err := parseNode(decoder, body)
			if err != nil {
				return nil, err
			}
			object.members = append(object.members, member{name, lone, value})
		}
		_, err := decoder.ReadToken()
		return object, err
	case '[':
		start := valueStart(body, decoder.InputOffset())
		if _, err := decoder.ReadToken(); err != nil {
			return nil, err
		}
		array := &node{kind: '['}
		defer func() { array.span = int(decoder.InputOffset()) - start }()
		for decoder.PeekKind() != ']' {
			value, err := parseNode(decoder, body)
			if err != nil {
				return nil, err
			}
			array.items = append(array.items, value)
		}
		_, err := decoder.ReadToken()
		return array, err
	}
	raw, err := decoder.ReadValue()
	if err != nil {
		return nil, err
	}
	switch kind := raw.Kind(); kind {
	case '"':
		text, lone, err := unquote(raw)
		return &node{kind: '"', text: text, lone: lone, span: len(raw)}, err
	case 'n', 't', 'f', '0':
		return &node{kind: byte(kind), text: string(raw), span: len(raw)}, nil
	}
	return nil, errors.New("unexpected JSON value")
}

// valueStart is the offset of the next value's first byte after offset,
// past whitespace and the separators before it.
func valueStart(body []byte, offset int64) int {
	i := int(offset)
	for i < len(body) && strings.IndexByte(" \t\r\n:,", body[i]) >= 0 {
		i++
	}
	return i
}

// unquote decodes a JSON string the decoder already checked. Its only
// failure is an escape spelling a lone UTF-16 surrogate, which it replaces;
// lone reports it, because the native parser refuses one when it decodes it.
func unquote(raw jsontext.Value) (string, bool, error) {
	text, err := jsontext.AppendUnquote(nil, raw)
	return string(text), err != nil, nil
}

func admit(value *node, depth int) error {
	switch value.kind {
	case '{':
		if depth > JSONDepth {
			return ErrShape
		}
		// The native walk decodes every member name of an object, in order,
		// before it checks any member value.
		names := make(map[string]bool, len(value.members))
		for _, m := range value.members {
			if m.lone {
				return ErrSyntax
			}
			if names[m.name] {
				return ErrDuplicate
			}
			names[m.name] = true
		}
		for _, m := range value.members {
			if strings.HasPrefix(m.name, "$serde_json::private::") {
				return ErrShape
			}
			if err := admit(m.val, depth+1); err != nil {
				return err
			}
		}
		return nil
	case '[':
		if depth > JSONDepth {
			return ErrShape
		}
		for _, item := range value.items {
			if err := admit(item, depth+1); err != nil {
				return err
			}
		}
		return nil
	case '0':
		for i := 0; i < len(value.text); i++ {
			if value.text[i] < '0' || value.text[i] > '9' {
				return ErrShape
			}
		}
		if n, err := strconv.ParseUint(value.text, 10, 64); err != nil || n > MaxSafeInteger {
			return ErrValue
		}
	}
	return nil
}

func hasLoneString(value *node) bool {
	if value.lone {
		return true
	}
	for _, m := range value.members {
		if hasLoneString(m.val) {
			return true
		}
	}
	for _, item := range value.items {
		if hasLoneString(item) {
			return true
		}
	}
	return false
}
