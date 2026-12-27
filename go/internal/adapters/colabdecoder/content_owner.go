package colabdecoder

import (
	"encoding/json"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"reflect"
	"slices"
)

var baselineKeys = map[string]string{
	"publisher_agent": "publisherAgent", "original_author": "originalAuthor", "creator": "creator", "questions": "questions", "template": "template", "from_template": "fromTemplate", "creation_recipient": "creationRecipient", "attachments": "attachments", "work": "work", "page_state": "pageState", "icon": "icon", "resources": "resources", "converted_at": "convertedAt", "topic_of": "topicOf", "legacy_layout": "legacyLayout", "board": "board",
}

func baselineView(req object, text string) (object, error) {
	meta := object{"title": req["title"]}
	view := object{"html": text, "meta": meta}
	for k, v := range req {
		switch k {
		case "version", "source", "title", "source_digest", "action":
		case "work_fields":
			for name, value := range asObject(v) {
				if !slices.Contains([]string{"team", "owner", "priority", "next", "blocked", "agent"}, name) {
					return nil, ErrInvalidInput
				}
				meta[name] = value
			}
		case "layout":
			layout := asObject(v)
			meta["layout"] = layout["kind"]
			if layout["reason"] != nil {
				meta["layoutReason"] = layout["reason"]
			}
		default:
			name, ok := baselineKeys[k]
			if !ok {
				return nil, ErrInvalidInput
			}
			if v != nil {
				meta[name] = v
			}
		}
	}
	for k, v := range asObject(req["action"]) {
		switch k {
		case "mode", "chunk_bytes":
		case "blocks":
			meta["pageType"] = "blocks"
			view["blocks"] = v
		case "shell":
			meta["pageType"] = "shell"
			meta["shell"] = v
		default:
			return nil, ErrInvalidInput
		}
	}
	return view, colabschema.ValidateContent(view)
}

func (o *Owner) contentCall(cmd string, raw []byte, stop func() bool) (object, error) {
	result, err := o.run(raw, stop, cmd)
	if err != nil {
		return nil, err
	}
	reply, err := parseFrame(result)
	pid, _ := reply["pid"].(json.Number)
	n, pidErr := pid.Int64()
	memory := memoryUnavailable
	if memoryEnforcedHere() {
		memory = memoryEnforced
	}
	if err != nil || reply["input_hash"] != sum64(raw) || reply["memory_limit"] != memory || pidErr != nil || n < 1 {
		return nil, ErrInvalidOutput
	}
	return reply, nil
}

// Baseline encodes the materialized content for a fresh epoch.
func (o *Owner) Baseline(view object, stop func() bool) ([]byte, error) {
	raw, _, err := o.baseline(view, false, stop)
	return raw, err
}
func (o *Owner) InitialUpdates(view object, stop func() bool) ([][]byte, error) {
	_, chunks, err := o.baseline(view, true, stop)
	return chunks, err
}
func (o *Owner) baseline(view object, initial bool, stop func() bool) ([]byte, [][]byte, error) {
	if colabschema.ValidateContent(view) != nil {
		return nil, nil, ErrInvalidInput
	}
	source := []byte(view["html"].(string))
	meta := asObject(view["meta"])
	action := object{"mode": "produce"}
	if initial {
		action["chunk_bytes"] = updateBytes - 1024
	}
	req := object{"version": 1, "source": url64.EncodeToString(source), "source_digest": sum64(source), "title": meta["title"], "action": action}
	for wire, key := range baselineKeys {
		if v, ok := meta[key]; ok {
			req[wire] = v
		}
	}
	if meta["layout"] != nil {
		req["layout"] = object{"kind": meta["layout"], "reason": meta["layoutReason"]}
	}
	if meta["shell"] != nil {
		action["shell"] = meta["shell"]
	}
	if view["blocks"] != nil {
		action["blocks"] = view["blocks"]
	}
	fields := object{}
	for _, k := range []string{"team", "owner", "priority", "next", "blocked", "agent"} {
		if meta[k] != nil {
			fields[k] = meta[k]
		}
	}
	if len(fields) > 0 {
		req["work_fields"] = fields
	}
	projected, err := baselineView(req, string(source))
	if err != nil || !reflect.DeepEqual(projected, view) {
		return nil, nil, ErrInvalidInput
	}
	frame, err := json.Marshal(req)
	if err != nil {
		return nil, nil, err
	}
	reply, err := o.contentCall("baseline", frame, stop)
	if err != nil {
		return nil, nil, err
	}
	raw, err := decodedList([]any{reply["update"]}, 1, MaxStateBytes)
	if err != nil || reply["source_digest"] != req["source_digest"] {
		return nil, nil, ErrInvalidOutput
	}
	hash := Commitment(source, raw[0])
	if reply["commitment"] != url64.EncodeToString(hash[:]) {
		return nil, nil, ErrInvalidOutput
	}
	if initial {
		chunks, err := decodedList(reply["chunks"], 200, 4<<20)
		if err != nil || len(chunks) == 0 || len(reply) != 8 {
			return nil, nil, ErrInvalidOutput
		}
		for _, chunk := range chunks {
			if len(chunk) > updateBytes {
				return nil, nil, ErrInvalidOutput
			}
		}
		return raw[0], chunks, nil
	}
	if len(reply) != 7 {
		return nil, nil, ErrInvalidOutput
	}
	return raw[0], nil, nil
}

type ContentEdit struct {
	Attachments        *colabmodel.DocumentAttachmentChange
	Receipt            *colabschema.BlockReceipt
	Source             string
	PublisherAgent     *string
	Layout, Structured object
}

func (o *Owner) PrepareContent(batch Batch, base object, edit ContentEdit, stop func() bool) ([][]byte, object, error) {
	if batch.Namespace != "content" || len(batch.Updates) > MaxUpdates || batch.size() > MaxStateBytes ||
		len(edit.Source) > sourceLimit {
		return nil, nil, ErrInvalidInput
	}
	req := object{"version": 1, "source": edit.Source, "publisher_agent": nil}
	if edit.PublisherAgent != nil {
		req["publisher_agent"] = *edit.PublisherAgent
	}
	if edit.Attachments != nil {
		req["attachments"] = edit.Attachments
	}
	if edit.Layout != nil {
		req["layout"] = edit.Layout
	}
	if edit.Structured != nil {
		req["structured"] = edit.Structured
	}
	// The edit as JSON reads it, which is what a child would get.
	header, err := json.Marshal(req)
	if err != nil {
		return nil, nil, ErrInvalidInput
	}
	if req, err = parseFrame(header); err != nil {
		return nil, nil, err
	}
	batch.writeBack = isWriteBack(req)
	expected, err := editedView(base, req, edit.Receipt)
	if err != nil {
		return nil, nil, err
	}
	if batch.OwnPage != "" {
		if reflect.DeepEqual(expected, base) {
			return nil, base, nil
		}
		if updates := o.open.edit(batch, base, expected, o.budget(), stop); updates != nil {
			o.rememberEdit(batch, updates, expected)
			return updates, expected, nil
		}
	}
	if req["base_digest"], err = viewDigest(base); err != nil {
		return nil, nil, err
	}
	digest, err := viewDigest(expected)
	if err != nil {
		return nil, nil, err
	}
	frame, err := prepareFrame(batch, req)
	if err != nil {
		return nil, nil, err
	}
	reply, err := o.contentCall("prepare-content", frame, stop)
	if err != nil {
		return nil, nil, err
	}
	// Both sides made this edit on their own copy of the base, and the child
	// replayed it, so equal digests are equal pages.
	if len(reply) != 6 || reply["projection_digest"] != digest {
		return nil, nil, ErrInvalidOutput
	}
	result := asObject(reply["batch"])
	if reflect.DeepEqual(expected, base) {
		if len(result) != 1 || result["kind"] != "noop" {
			return nil, nil, ErrInvalidOutput
		}
		return nil, base, nil
	}
	updates, err := decodedList(result["updates"], 200, 4<<20)
	if err != nil || len(result) != 2 || result["kind"] != "updates" || len(updates) == 0 {
		return nil, nil, ErrInvalidOutput
	}
	for _, u := range updates {
		if len(u) == 0 || len(u) > updateBytes {
			return nil, nil, ErrInvalidOutput
		}
	}
	o.rememberEdit(batch, updates, expected)
	return updates, expected, nil
}

// rememberEdit keeps the view of a page after a prepared edit. The edit was
// replayed and showed this view, so the read after its commit needs no decode.
func (o *Owner) rememberEdit(batch Batch, updates [][]byte, view object) {
	after := batch.with(updates)
	if len(after.Updates) <= MaxUpdates && after.size() <= MaxStateBytes {
		o.memo.put(after.digest(), after.size(), Decoded{Projection: view, MemoryLimit: MemoryLimit()})
	}
}
