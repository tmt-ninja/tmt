package operations

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
)

const maxSafeInteger = 9_007_199_254_740_991

// object is a JSON object's members in order, so a projection keeps Core's
// member order the way native's order-preserving values do.
type object struct {
	names  []string
	values []jsontext.Value
}

func decodeObject(raw jsontext.Value) (*object, bool) {
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.ReadToken(); err != nil || token.Kind() != '{' {
		return nil, false
	}
	result := &object{}
	for decoder.PeekKind() != '}' {
		token, err := decoder.ReadToken()
		if err != nil {
			return nil, false
		}
		name := token.String()
		value, err := decoder.ReadValue()
		if err != nil {
			return nil, false
		}
		result.set(name, value.Clone())
	}
	return result, true
}

func (o *object) get(name string) (jsontext.Value, bool) {
	for index, candidate := range o.names {
		if candidate == name {
			return o.values[index], true
		}
	}
	return nil, false
}

// set replaces a member in place or appends it.
func (o *object) set(name string, value jsontext.Value) {
	for index, candidate := range o.names {
		if candidate == name {
			o.values[index] = value
			return
		}
	}
	o.names, o.values = append(o.names, name), append(o.values, value)
}

func (o *object) remove(name string) {
	for index, candidate := range o.names {
		if candidate == name {
			o.names = append(o.names[:index:index], o.names[index+1:]...)
			o.values = append(o.values[:index:index], o.values[index+1:]...)
			return
		}
	}
}

func (o *object) encode() jsontext.Value {
	var out bytes.Buffer
	encoder := jsontext.NewEncoder(&out)
	_ = encoder.WriteToken(jsontext.BeginObject)
	for index, name := range o.names {
		_ = encoder.WriteToken(jsontext.String(name))
		_ = encoder.WriteValue(o.values[index])
	}
	_ = encoder.WriteToken(jsontext.EndObject)
	return jsontext.Value(bytes.TrimSuffix(out.Bytes(), []byte("\n")))
}

func raw(value any) jsontext.Value {
	encoded, _ := json.Marshal(value)
	return encoded
}

// text reads a JSON string member.
func text(value jsontext.Value) (string, bool) {
	var result string
	if value.Kind() != '"' || json.Unmarshal(value, &result) != nil {
		return "", false
	}
	return result, true
}

// unsigned reads a JSON integer literal in [0, 2^64), as native as_u64
// does: a fraction or exponent is not one.
func unsigned(value jsontext.Value) (uint64, bool) {
	var result uint64
	if value.Kind() != '0' || json.Unmarshal(value, &result) != nil {
		return 0, false
	}
	return result, true
}

func member(raw jsontext.Value, path ...string) (jsontext.Value, bool) {
	current := raw
	for _, name := range path {
		parsed, ok := decodeObject(current)
		if !ok {
			return nil, false
		}
		if current, ok = parsed.get(name); !ok {
			return nil, false
		}
	}
	return current, true
}
