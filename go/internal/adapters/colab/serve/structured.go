package serve

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

func attribute(edit object, writer string) {
	edit["attribution"] = object{"writerId": writer, "timeMs": json.Number(number(uint64(time.Now().UnixMilli())))}
}

// parseFrame has already rejected duplicate keys and unknown frame fields.
// Retain integer literals for the same schema checks as local block batches.
func structuredEdit(f frame) (colabdecoder.ContentEdit, error) {
	var invalid colabdecoder.ContentEdit
	raw := f.Body
	if f.Type == "blocks" {
		raw = f.Ops
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value any
	if err := d.Decode(&value); err != nil {
		return invalid, colabstore.ErrInvalid
	}
	body, _ := value.(object)
	if f.Type != "blocks" && body == nil {
		return invalid, colabstore.ErrInvalid
	}
	kind, action := "", f.Action
	switch f.Type {
	case "blocks":
		ops, ok := value.([]any)
		if !ok || len(ops) == 0 || len(ops) > 256 {
			return invalid, colabstore.ErrInvalid
		}
		kind, action, body = "blocks", "block.batch", object{"ops": ops}
	case "metadata":
		if len(f.Expected) == 0 || len(f.Expected) > 128 {
			return invalid, colabstore.ErrInvalid
		}
		for _, b := range f.Expected {
			if b < 0x21 || b > 0x7e {
				return invalid, colabstore.ErrInvalid
			}
		}
		switch action {
		case "page.title":
			kind = "title"
		case "page.icon":
			kind = "icon"
		case "page.state":
			kind = "pagestate"
		case "page.set":
			// Only Core can resolve owner selectors. The agent binding is CLI-only.
			if _, agent := body["agent"]; agent || body["owner"] != nil {
				return invalid, colabstore.ErrInvalid
			}
			kind = "workfields"
		case "page.convert", "page.revert":
			if len(body) != 0 {
				return invalid, colabstore.ErrInvalid
			}
			if action == "page.convert" {
				body["convertedAt"] = json.Number(number(uint64(time.Now().UnixMilli())))
			}
			kind = "conversion"
		case "question.handle", "question.reopen":
			kind = "questions"
		default:
			return invalid, colabstore.ErrInvalid
		}
	case "work":
		if action != "summary.set" && action != "summary.clear" {
			return invalid, colabstore.ErrInvalid
		}
		kind = "work"
	default:
		return invalid, colabstore.ErrInvalid
	}
	return colabdecoder.ContentEdit{Structured: object{"kind": kind, "action": action, "body": body}}, nil
}
