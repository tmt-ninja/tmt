package ops

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"io"
	"strconv"
	"strings"
)

// tmt-ops builds and reads its documents as serde_json Values with the
// workspace's preserve_order and arbitrary_precision features: objects keep
// member order and numbers keep their text. A JSON value here is one of nil,
// bool, Number, string, []any or *Object.

// Number is a JSON number's exact text.
type Number string

// Object is a JSON object in member order.
type Object struct {
	keys   []string
	values []any
}

// Obj builds an object from alternating names and values, like json!({...}).
func Obj(pairs ...any) *Object {
	o := &Object{}
	for i := 0; i+1 < len(pairs); i += 2 {
		o.Set(pairs[i].(string), pairs[i+1])
	}
	return o
}

// Set replaces a member in place or appends it (IndexMap insert).
func (o *Object) Set(key string, value any) *Object {
	for i, k := range o.keys {
		if k == key {
			o.values[i] = value
			return o
		}
	}
	o.keys = append(o.keys, key)
	o.values = append(o.values, value)
	return o
}

// Get returns a member, or nil.
func (o *Object) Get(key string) any {
	if o == nil {
		return nil
	}
	for i, k := range o.keys {
		if k == key {
			return o.values[i]
		}
	}
	return nil
}

// Clone copies the object's entries; values are shared.
func (o *Object) Clone() *Object {
	return &Object{keys: append([]string(nil), o.keys...), values: append([]any(nil), o.values...)}
}

// Has reports a member.
func (o *Object) Has(key string) bool {
	if o == nil {
		return false
	}
	for _, k := range o.keys {
		if k == key {
			return true
		}
	}
	return false
}

// Keys lists member names in order.
func (o *Object) Keys() []string {
	if o == nil {
		return nil
	}
	return o.keys
}

// Remove is serde_json's Map::remove under preserve_order: IndexMap's
// swap_remove, so the last member takes the removed member's place.
func (o *Object) Remove(key string) any {
	for i, k := range o.keys {
		if k == key {
			value := o.values[i]
			last := len(o.keys) - 1
			o.keys[i], o.values[i] = o.keys[last], o.values[last]
			o.keys, o.values = o.keys[:last], o.values[:last]
			return value
		}
	}
	return nil
}

// Len is the number of members.
func (o *Object) Len() int {
	if o == nil {
		return 0
	}
	return len(o.keys)
}

// Path reads value[key][key]...; a missing step is nil.
func Path(value any, keys ...string) any {
	for _, key := range keys {
		o, ok := value.(*Object)
		if !ok {
			return nil
		}
		value = o.Get(key)
	}
	return value
}

// Str is value.as_str().
func Str(value any) (string, bool) {
	s, ok := value.(string)
	return s, ok
}

// U64 is value.as_u64().
func U64(value any) (uint64, bool) {
	n, ok := value.(Number)
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseUint(string(n), 10, 64)
	return v, err == nil
}

// I64 is value.as_i64().
func I64(value any) (int64, bool) {
	n, ok := value.(Number)
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseInt(string(n), 10, 64)
	return v, err == nil
}

// Bool is value.as_bool().
func Bool(value any) (bool, bool) {
	b, ok := value.(bool)
	return b, ok
}

// Arr is value.as_array().
func Arr(value any) ([]any, bool) {
	a, ok := value.([]any)
	return a, ok
}

// Num makes a JSON number from an integer.
func Num[T ~int | ~int64 | ~uint64 | ~uint32 | ~int32 | ~uint8](n T) Number {
	if n < 0 {
		return Number(strconv.FormatInt(int64(n), 10))
	}
	return Number(strconv.FormatUint(uint64(n), 10))
}

// Equal is serde_json Value equality (numbers by their text).
func Equal(a, b any) bool {
	switch x := a.(type) {
	case *Object:
		y, ok := b.(*Object)
		if !ok || x.Len() != y.Len() {
			return false
		}
		// Like serde_json's map equality, key order does not matter.
		for _, key := range x.Keys() {
			if !y.Has(key) || !Equal(x.Get(key), y.Get(key)) {
				return false
			}
		}
		return true
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !Equal(x[i], y[i]) {
				return false
			}
		}
		return true
	}
	return Encode(a) == Encode(b)
}

// Encode writes a value as serde_json's compact Display.
func Encode(value any) string {
	var b strings.Builder
	encode(&b, value)
	return b.String()
}

func encode(b *strings.Builder, value any) {
	switch v := value.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if v {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case Number:
		b.WriteString(string(v))
	case string:
		encodeString(b, v)
	case []any:
		b.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				b.WriteByte(',')
			}
			encode(b, item)
		}
		b.WriteByte(']')
	case []string:
		b.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				b.WriteByte(',')
			}
			encodeString(b, item)
		}
		b.WriteByte(']')
	case *Object:
		b.WriteByte('{')
		if v != nil {
			for i, key := range v.keys {
				if i > 0 {
					b.WriteByte(',')
				}
				encodeString(b, key)
				b.WriteByte(':')
				encode(b, v.values[i])
			}
		}
		b.WriteByte('}')
	case int:
		b.WriteString(strconv.Itoa(v))
	case int64:
		b.WriteString(strconv.FormatInt(v, 10))
	case uint64:
		b.WriteString(strconv.FormatUint(v, 10))
	default:
		panic("ops JSON: unsupported value type")
	}
}

// encodeString is serde_json's escaping: the quote, the backslash and bytes
// below 0x20 only, with \b \f \n \r \t and otherwise \u00xx.
func encodeString(b *strings.Builder, s string) {
	const hex = "0123456789abcdef"
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if c < 0x20 {
				b.WriteString(`\u00`)
				b.WriteByte(hex[c>>4])
				b.WriteByte(hex[c&0xf])
			} else {
				b.WriteByte(c)
			}
		}
	}
	b.WriteByte('"')
}

// Decode parses one JSON document, keeping member order and number text.
func Decode(data []byte) (any, error) {
	dec := jsontext.NewDecoder(bytes.NewReader(data), jsontext.AllowDuplicateNames(true))
	value, err := decodeValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.ReadToken(); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing characters")
	}
	return value, nil
}

func decodeValue(dec *jsontext.Decoder) (any, error) {
	tok, err := dec.ReadToken()
	if err != nil {
		return nil, err
	}
	switch tok.Kind() {
	case 'n':
		return nil, nil
	case 't':
		return true, nil
	case 'f':
		return false, nil
	case '"':
		return tok.String(), nil
	case '0':
		return Number(tok.String()), nil
	case '[':
		list := []any{}
		for dec.PeekKind() != ']' {
			item, err := decodeValue(dec)
			if err != nil {
				return nil, err
			}
			list = append(list, item)
		}
		if _, err := dec.ReadToken(); err != nil {
			return nil, err
		}
		return list, nil
	case '{':
		o := &Object{}
		for dec.PeekKind() != '}' {
			keyTok, err := dec.ReadToken()
			if err != nil {
				return nil, err
			}
			// A token is void after the next read: keep the name first.
			key := keyTok.String()
			value, err := decodeValue(dec)
			if err != nil {
				return nil, err
			}
			o.Set(key, value)
		}
		if _, err := dec.ReadToken(); err != nil {
			return nil, err
		}
		return o, nil
	}
	return nil, errors.New("unexpected JSON token")
}
