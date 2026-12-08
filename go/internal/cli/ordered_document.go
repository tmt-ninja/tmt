package cli

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
)

// orderedDocument is the one JSON object that keeps the order its members
// were given. Native builds its --json documents with serde_json's
// preserve_order, so a document's member order is the order of its source; a
// Go map prints its keys sorted, which is the same document to a parser and
// a different text. Every report whose document native writes in a fixed
// order builds it here.
//
// A member is given in one of two ways. set keeps the Go value, and the
// report's own encoder writes it with that report's options (the upgrade and
// setup documents, which read their rows back with get). put writes the
// value at once, as the CLI's report encoder writes a plain member, and
// changes the document in place.
//
// A document is not forked by value: a copy shares its backing array, so
// setting an existing name through one copy changes the other, and two
// copies of one base that each append can write the same spare slot. Build
// each document from its own literal or its own empty value.
type orderedDocument []orderedField

type orderedField struct {
	name  string
	value any
}

func (row orderedDocument) get(name string) any {
	for _, field := range row {
		if field.name == name {
			return field.value
		}
	}
	return nil
}

// set replaces a field in place, or appends a new field in native order.
func (row orderedDocument) set(name string, value any) orderedDocument {
	for i, field := range row {
		if field.name == name {
			row[i].value = value
			return row
		}
	}
	return append(row, orderedField{name, value})
}

// put is set on the document itself, with the value written now: '<', '>'
// and '&' are not escaped (plainJSON, providers.go), as the report encoder
// writes a plain member; json.Marshal would escape them, and no encoder
// undoes that inside a raw value. A nested document must be complete, or be
// put again after it changes.
func (row *orderedDocument) put(name string, value any) *orderedDocument {
	switch typed := value.(type) {
	case *orderedDocument:
		value = jsontext.Value(typed.bytes())
	case orderedDocument:
		value = jsontext.Value(typed.bytes())
	case jsontext.Value:
	default:
		raw := plainJSON(value)
		if raw == "" {
			// Only a type JSON cannot hold reaches this: a programming
			// error, never printed as a null in its place.
			panic(fmt.Sprintf("orderedDocument: member %q has a value of type %T that JSON cannot encode", name, value))
		}
		value = jsontext.Value(raw)
	}
	*row = row.set(name, value)
	return row
}

// swapRemove is serde_json's Map::remove under preserve_order (map.rs
// :150-162, IndexMap swap_remove): the last member takes the removed member's
// place. A document native removes a member from keeps this order.
func (row *orderedDocument) swapRemove(name string) {
	fields := *row
	for i, field := range fields {
		if field.name == name {
			fields[i] = fields[len(fields)-1]
			*row = fields[:len(fields)-1]
			return
		}
	}
}

// bytes is the document as the report encoder writes it.
func (row orderedDocument) bytes() []byte {
	out := []byte{'{'}
	for index, field := range row {
		if index != 0 {
			out = append(out, ',')
		}
		out = append(append(out, plainJSON(field.name)...), ':')
		switch typed := field.value.(type) {
		case jsontext.Value:
			out = append(out, typed...)
		case orderedDocument:
			out = append(out, typed.bytes()...)
		default:
			out = append(out, plainJSON(field.value)...)
		}
	}
	return append(out, '}')
}

// value is the document as a report's JSON.
func (row orderedDocument) value() jsontext.Value { return jsontext.Value(row.bytes()) }

func (row orderedDocument) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := encoder.WriteToken(jsontext.BeginObject); err != nil {
		return err
	}
	for _, field := range row {
		if err := encoder.WriteToken(jsontext.String(field.name)); err != nil {
			return err
		}
		if err := jsonv2.MarshalEncode(encoder, field.value); err != nil {
			return err
		}
	}
	return encoder.WriteToken(jsontext.EndObject)
}
