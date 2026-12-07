package cli

import (
	"encoding/json/jsontext"
	"fmt"
)

// orderedDocument is a JSON object written in the order its members were
// set. Native builds its --json documents with serde_json's preserve_order,
// so a document's member order is the order of its source; a Go map prints
// its keys sorted, which is the same document to a parser and a different
// text. Every report whose document native writes in a fixed order builds
// it here.
type orderedDocument struct {
	names  []string
	values map[string][]byte
}

// set appends name with value's JSON, or replaces it in place.
func (o *orderedDocument) set(name string, value any) *orderedDocument {
	var raw []byte
	switch typed := value.(type) {
	case *orderedDocument:
		raw = typed.bytes()
	case orderedDocument:
		raw = typed.bytes()
	case jsontext.Value:
		raw = typed
	default:
		// As the report encoder writes a plain member: '<', '>' and '&' are
		// not escaped (plainJSON, providers.go). json.Marshal would escape
		// them, and the encoder does not undo that inside a raw value.
		raw = []byte(plainJSON(value))
		if len(raw) == 0 {
			// Only a type JSON cannot hold reaches this: a programming
			// error, never printed as a null in its place.
			panic(fmt.Sprintf("orderedDocument: member %q has a value of type %T that JSON cannot encode", name, value))
		}
	}
	if o.values == nil {
		o.values = map[string][]byte{}
	}
	if _, seen := o.values[name]; !seen {
		o.names = append(o.names, name)
	}
	o.values[name] = raw
	return o
}

func (o *orderedDocument) bytes() []byte {
	out := []byte{'{'}
	for index, name := range o.names {
		if index != 0 {
			out = append(out, ',')
		}
		out = append(append(append(out, plainJSON(name)...), ':'), o.values[name]...)
	}
	return append(out, '}')
}

// value is the document as a report's JSON.
func (o *orderedDocument) value() jsontext.Value { return jsontext.Value(o.bytes()) }
