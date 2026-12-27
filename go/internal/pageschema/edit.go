package colabschema

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
)

type fieldsMap = map[string]any

func obj(v any) fieldsMap { m, _ := v.(fieldsMap); return m }
func shape(m fieldsMap, required, optional string) bool {
	_, ok := closedObject(m, strings.Fields(required), strings.Fields(optional))
	return m != nil && ok
}
func put(m fieldsMap, k string, v any) {
	if v == nil {
		delete(m, k)
	} else {
		m[k] = v
	}
}

// EditContent computes the expected closed projection without touching the
// admitted base. Both the owner and the isolated decoder use this rule.
func EditContent(base fieldsMap, source string, publisher, attachments any, layout, structured fieldsMap, receipt *BlockReceipt) (fieldsMap, error) {
	if ValidateContent(base) != nil {
		return nil, ErrInvalid
	}
	next := maps.Clone(base)
	meta := maps.Clone(obj(base["meta"]))
	next["meta"] = meta
	if structured == nil {
		if has(meta, "pageType") {
			return nil, ErrInvalid
		}
		if attachments != nil {
			if err := editAttachments(nil, nil, meta, attachments, source); err != nil {
				return nil, err
			}
		}
		next["html"] = source
		put(meta, "publisherAgent", publisher)
		if layout != nil {
			if !shape(layout, "kind", "reason") {
				return nil, ErrInvalid
			}
			meta["layout"] = layout["kind"]
			put(meta, "layoutReason", layout["reason"])
		}
	} else {
		if source != "" || publisher != nil || attachments != nil || layout != nil {
			return nil, ErrInvalid
		}
		if !shape(structured, "kind action body", "attribution") {
			return nil, ErrInvalid
		}
		action, _ := structured["action"].(string)
		body := obj(structured["body"])
		attr := obj(structured["attribution"])
		if action == "" || body == nil {
			return nil, ErrInvalid
		}
		shell := meta["pageType"] == "shell"
		var err error
		switch structured["kind"] {
		case "conversion":
			switch action {
			case "page.convert":
				if !shape(body, "convertedAt", "") || has(meta, "template") || has(meta, "pageType") || !validProjectionMillis(body["convertedAt"]) {
					return nil, ErrInvalid
				}
				if has(meta, "layout") {
					legacy := fieldsMap{"layout": meta["layout"]}
					put(legacy, "layoutReason", meta["layoutReason"])
					meta["legacyLayout"] = legacy
					delete(meta, "layout")
					delete(meta, "layoutReason")
				}
				meta["pageType"] = "blocks"
				meta["convertedAt"] = body["convertedAt"]
				next["blocks"] = fieldsMap{}
			case "page.revert":
				if len(body) != 0 || meta["pageType"] != "blocks" || !has(meta, "convertedAt") {
					return nil, ErrInvalid
				}
				maps.Copy(meta, obj(meta["legacyLayout"]))
				delete(meta, "legacyLayout")
				delete(meta, "pageType")
				delete(meta, "convertedAt")
				delete(next, "blocks")
			default:
				return nil, ErrInvalid
			}
		case "blocks":
			if meta["pageType"] != "blocks" {
				return nil, ErrInvalid
			}
			next["blocks"], err = applyBlocks(obj(base["blocks"]), body, meta, attr, receipt)
			if err == nil {
				err = editAttachments(obj(base["blocks"]), obj(next["blocks"]), meta, body["attachments"], stringOf(base["html"]))
			}
		case "content":
			// Only the page's owner sends this; see "The page store" in colab-v1.md.
			if meta["pageType"] != "blocks" || action != "page.write-back" || !shape(body, "html meta blocks", "") || obj(body["meta"])["pageType"] != "blocks" {
				return nil, ErrInvalid
			}
			next = maps.Clone(body)
		case "purge":
			// Only the owner's own compaction sends this; see PurgeBlocks.
			if meta["pageType"] != "blocks" || action != "block.purge" || len(body) != 0 || !validProjectionMillis(attr["timeMs"]) {
				return nil, ErrInvalid
			}
			now, _ := jsonUint(attr["timeMs"])
			next["blocks"] = PurgeBlocks(obj(base["blocks"]), now, false)
		case "topic":
			// Only the owner's serve sends this, together with the write on the topic's own page.
			if meta["pageType"] != "blocks" || !validProjectionAttribution(attr) {
				return nil, ErrInvalid
			}
			next["blocks"], err = editTopicArchive(obj(base["blocks"]), meta, action, body, attr)
		case "title":
			title, _ := body["title"].(string)
			if action != "page.title" || len(body) != 1 || title == "" || len(title) > 512 || strings.TrimSpace(title) != title {
				return nil, ErrInvalid
			}
			meta["title"] = title
		case "icon":
			if action != "page.icon" || len(body) != 1 || !has(body, "icon") {
				return nil, ErrInvalid
			}
			put(meta, "icon", body["icon"])
		case "resources":
			if shell || action != "page.resource" {
				return nil, ErrInvalid
			}
			err = editResource(meta, body, attr)
		case "pagestate":
			if shell || action != "page.state" || !shape(body, "state", "") {
				return nil, ErrInvalid
			}
			if meta["pageState"] != nil || body["state"] != "todo" {
				meta["pageState"] = body["state"]
			}
		case "workfields":
			if shell || action != "page.set" || len(body) == 0 {
				return nil, ErrInvalid
			}
			for k, v := range body {
				if !slices.Contains([]string{"next", "owner", "blocked", "team", "priority", "agent"}, k) {
					return nil, ErrInvalid
				}
				if k == "owner" {
					setOwner(meta, v)
				} else {
					put(meta, k, v)
				}
			}
		case "questions":
			if shell {
				return nil, ErrInvalid
			}
			meta["questions"], err = applyQuestion(meta["questions"], action, body, attr)
		case "shell":
			if !shell {
				return nil, ErrInvalid
			}
			meta["shell"], err = applyShell(meta["shell"], action, body, attr)
		case "work":
			if shell {
				return nil, ErrInvalid
			}
			work := obj(meta["work"])
			empty := fieldsMap{"version": json.Number("2"), "order": []any{}}
			if work == nil {
				work = empty
			}
			var updated fieldsMap
			updated, err = applyWork(work, action, body, attr)
			if has(meta, "work") || !reflect.DeepEqual(updated, empty) {
				meta["work"] = updated
			}
		case "template":
			if has(meta, "pageType") {
				return nil, ErrInvalid
			}
			switch action {
			case "template.clear":
				if len(body) != 0 {
					return nil, ErrInvalid
				}
				delete(meta, "template")
			case "template.set":
				meta["template"] = body
			default:
				return nil, ErrInvalid
			}
		default:
			return nil, ErrInvalid
		}
		if err != nil {
			return nil, err
		}
	}
	return next, ValidateContent(next)
}

func applyQuestion(base any, action string, body, attr fieldsMap) ([]any, error) {
	list, _ := base.([]any)
	if base != nil && !validQuestions(base) || !validProjectionAttribution(attr) {
		return nil, ErrInvalid
	}
	next := slices.Clone(list)
	index := slices.IndexFunc(list, func(v any) bool { return obj(v)["id"] == body["id"] })
	var prior fieldsMap
	if index >= 0 {
		prior = obj(list[index])
	} else if action != "question.add" {
		return nil, ErrInvalid
	}
	entry := maps.Clone(prior)
	switch action {
	case "question.add":
		if !shape(body, "id", "group title agent") {
			return nil, ErrInvalid
		}
		if entry == nil {
			entry = fieldsMap{"state": "open"}
		}
		maps.Copy(entry, body)
	case "question.agent":
		if !shape(body, "id", "agent") {
			return nil, ErrInvalid
		}
		put(entry, "agent", body["agent"])
	case "question.handle", "question.reopen":
		if !shape(body, "id", "") {
			return nil, ErrInvalid
		}
		state := "handled"
		if action == "question.reopen" {
			state = "open"
		}
		if entry["state"] != state {
			entry["state"] = state
			delete(entry, "task")
		}
	default:
		return nil, ErrInvalid
	}
	if !reflect.DeepEqual(entry, prior) {
		entry["attribution"] = attr
	}
	if index >= 0 {
		next[index] = entry
	} else {
		next = append(next, entry)
	}
	if !validQuestions(next) {
		return nil, ErrInvalid
	}
	return next, nil
}

func WorkChildren(work fieldsMap) ([]any, error) {
	if !validWorkMetadata(work) {
		return nil, ErrInvalid
	}
	order := work["order"].([]any)
	tasks := obj(work["tasks"])
	if tasks == nil {
		return slices.Clone(order), nil
	}
	children := []any{}
	for _, key := range order {
		child := obj(tasks[key.(string)])["child"]
		if child != nil && !slices.Contains(children, child) {
			children = append(children, child)
		}
	}
	return children, nil
}
func applyWork(base fieldsMap, action string, body, attr fieldsMap) (fieldsMap, error) {
	order, err := WorkChildren(base)
	if err != nil || has(base, "tasks") && action != "work.migrate" {
		return nil, ErrInvalid
	}
	next := fieldsMap{"version": json.Number("2")}
	put(next, "summary", base["summary"])
	switch action {
	case "summary.set":
		if !shape(body, "line1 line2", "") {
			return nil, ErrInvalid
		}
		value := maps.Clone(body)
		value["attribution"] = attr
		next["summary"] = value
	case "summary.clear", "work.migrate":
		if !shape(body, "", "") {
			return nil, ErrInvalid
		}
		if action == "summary.clear" {
			delete(next, "summary")
		}
	case "subpage.attachAll":
		ids, ok := body["pageIds"].([]any)
		if !ok || !shape(body, "pageIds", "") || len(ids) == 0 {
			return nil, ErrInvalid
		}
		// validWorkMetadata refuses a page listed twice and a list that is too long.
		for _, value := range ids {
			id, ok := generatedProjectionID(value)
			if !ok {
				return nil, ErrInvalid
			}
			order = append(order, id)
		}
	case "subpage.attach", "subpage.detach", "subpage.move":
		if !shape(body, "pageId", "before") {
			return nil, ErrInvalid
		}
		id, ok := generatedProjectionID(body["pageId"])
		if !ok {
			return nil, ErrInvalid
		}
		index := slices.Index(order, any(id))
		if (index < 0) != (action == "subpage.attach") {
			return nil, ErrInvalid
		}
		if index >= 0 {
			order = slices.Delete(order, index, index+1)
		}
		at := len(order)
		if has(body, "before") {
			before, ok := generatedProjectionID(body["before"])
			if !ok || action == "subpage.detach" {
				return nil, ErrInvalid
			}
			at = slices.Index(order, any(before))
			if at < 0 {
				return nil, ErrInvalid
			}
		}
		if action != "subpage.detach" {
			order = slices.Insert(order, at, any(id))
		}
	default:
		return nil, ErrInvalid
	}
	next["order"] = order
	if !validWorkMetadata(next) {
		return nil, ErrInvalid
	}
	return next, nil
}
