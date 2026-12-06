package config

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"math"
	"slices"
	"strconv"
)

var errObjectRequired = errors.New("configuration value must be a non-null object")

type documentField struct {
	name  string
	value json.RawMessage
}

// Document is an editable JSON object in source order. An existing key keeps
// its position when replaced, and a new key is appended.
type Document struct {
	fields []documentField
}

func (d *Document) Get(name string) json.RawMessage {
	if d != nil {
		for _, field := range d.fields {
			if field.name == name {
				return field.value
			}
		}
	}
	return nil
}

func (d *Document) Set(name string, value json.RawMessage) {
	for i := range d.fields {
		if d.fields[i].name == name {
			d.fields[i].value = value
			return
		}
	}
	d.fields = append(d.fields, documentField{name, value})
}

func (d *Document) Delete(name string) {
	for i, field := range d.fields {
		if field.name == name {
			d.fields = slices.Delete(d.fields, i, i+1)
			return
		}
	}
}

func (d *Document) Len() int { return len(d.fields) }

func (d *Document) Keys() []string {
	keys := make([]string, 0, len(d.fields))
	for _, field := range d.fields {
		keys = append(keys, field.name)
	}
	return keys
}

func (d *Document) UnmarshalJSON(data []byte) error {
	decoder := jsontext.NewDecoder(bytes.NewReader(data), jsontext.AllowDuplicateNames(true))
	if decoder.PeekKind() != '{' {
		return errObjectRequired
	}
	if _, err := decoder.ReadToken(); err != nil {
		return err
	}
	var parsed Document
	for decoder.PeekKind() != '}' {
		key, err := decoder.ReadToken()
		if err != nil {
			return err
		}
		name := key.String()
		value, err := decoder.ReadValue()
		if err != nil {
			return err
		}
		parsed.Set(name, bytes.Clone(value))
	}
	if _, err := decoder.ReadToken(); err != nil {
		return err
	}
	*d = parsed
	return nil
}

func (d *Document) MarshalJSON() ([]byte, error) { return jsonv2.Marshal(d) }

func (d *Document) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := encoder.WriteToken(jsontext.BeginObject); err != nil {
		return err
	}
	for _, field := range d.fields {
		if err := encoder.WriteToken(jsontext.String(field.name)); err != nil {
			return err
		}
		decoder := jsontext.NewDecoder(bytes.NewReader(field.value), jsontext.AllowDuplicateNames(true))
		if err := writeEditableValue(encoder, decoder); err != nil {
			return err
		}
	}
	return encoder.WriteToken(jsontext.EndObject)
}

// Follow native editable JSON's binary64 normalization without applying it to
// other JSON surfaces or to the stored bytes of a read-only config command.
func writeEditableValue(encoder *jsontext.Encoder, decoder *jsontext.Decoder) error {
	switch decoder.PeekKind() {
	case '{':
		value, err := decoder.ReadValue()
		if err != nil {
			return err
		}
		var object Document
		if err := object.UnmarshalJSON(value); err != nil {
			return err
		}
		return object.MarshalJSONTo(encoder)
	case '[':
		if _, err := decoder.ReadToken(); err != nil {
			return err
		}
		if err := encoder.WriteToken(jsontext.BeginArray); err != nil {
			return err
		}
		for decoder.PeekKind() != ']' {
			if err := writeEditableValue(encoder, decoder); err != nil {
				return err
			}
		}
		if _, err := decoder.ReadToken(); err != nil {
			return err
		}
		return encoder.WriteToken(jsontext.EndArray)
	case '0':
		raw, err := decoder.ReadValue()
		if err != nil {
			return err
		}
		number, err := strconv.ParseFloat(string(raw), 64)
		if math.IsInf(number, 0) {
			return encoder.WriteToken(jsontext.Null)
		}
		if err != nil {
			return err
		}
		switch {
		case math.Trunc(number) == number && number >= 0 && number < float64(math.MaxUint64):
			return encoder.WriteToken(jsontext.Uint(uint64(number)))
		case math.Trunc(number) == number && number < 0 && number >= float64(math.MinInt64):
			return encoder.WriteToken(jsontext.Int(int64(number)))
		default:
			return encoder.WriteToken(jsontext.Float(number))
		}
	default:
		token, err := decoder.ReadToken()
		if err != nil {
			return err
		}
		return encoder.WriteToken(token)
	}
}
