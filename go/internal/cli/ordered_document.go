package cli

import (
	"encoding/json"
	"encoding/json/jsontext"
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
		body, err := json.Marshal(value)
		if err != nil {
			body = []byte("null")
		}
		raw = body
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
		label, _ := json.Marshal(name)
		out = append(append(append(out, label...), ':'), o.values[name]...)
	}
	return append(out, '}')
}

// value is the document as a report's JSON.
func (o *orderedDocument) value() jsontext.Value { return jsontext.Value(o.bytes()) }
