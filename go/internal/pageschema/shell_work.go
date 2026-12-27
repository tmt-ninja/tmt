package colabschema

import (
	"maps"
	"slices"
)

func validShellMetadata(value any) bool {
	shell, ok := closedObject(value, []string{"version", "items", "order"}, []string{"summary"})
	if !ok {
		return false
	}
	version, validVersion := browserInteger(shell["version"])
	items, validItems := shell["items"].(map[string]any)
	order, validOrder := shell["order"].([]any)
	if !validVersion || version != 1 || !validItems || !validOrder || len(items) > 256 || len(items) != len(order) {
		return false
	}
	for id, item := range items {
		if _, ok := generatedProjectionID(id); !ok || !validShellItem(item) {
			return false
		}
	}
	return distinctProjectionOrder(order, func(id any) (string, bool) {
		key, validID := generatedProjectionID(id)
		_, present := items[key]
		return key, validID && present
	}) && validSummaryAndSize(shell)
}

func validShellItem(value any) bool {
	item, ok := value.(map[string]any)
	if !ok {
		return false
	}
	kind, _ := item["kind"].(string)
	required := []string{"kind", "pageId"}
	switch kind {
	case "page":
	case "anchor":
		required = append(required, "anchor")
	case "reading":
		required = append(required, "readingId")
	default:
		return false
	}
	if _, ok := closedObject(item, required, []string{"note", "audience"}); !ok {
		return false
	}
	if _, ok := generatedProjectionID(item["pageId"]); !ok {
		return false
	}
	if kind == "anchor" && !ValidShellAnchor(item["anchor"]) {
		return false
	}
	if kind == "reading" {
		if _, ok := generatedProjectionID(item["readingId"]); !ok {
			return false
		}
	}
	for _, field := range []struct {
		key string
		max int
	}{{"note", 512}, {"audience", 128}} {
		if value, present := item[field.key]; present {
			if _, ok := plainProjectionText(value, field.max); !ok {
				return false
			}
		}
	}
	return true
}

func ValidShellAnchor(value any) bool {
	text, ok := value.(string)
	if !ok || len(text) == 0 || len(text) > 128 {
		return false
	}
	for i := range len(text) {
		b := text[i]
		alphanumeric := b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
		if !alphanumeric && (i == 0 || b != '_' && b != '.' && b != ':' && b != '-') {
			return false
		}
	}
	return true
}

func validWorkMetadata(value any) bool {
	work, ok := value.(map[string]any)
	if !ok {
		return false
	}
	order, orderOK := work["order"].([]any)
	version, versionOK := browserInteger(work["version"])
	if !orderOK || !versionOK || len(order) > 256 {
		return false
	}
	switch version {
	case 1:
		return validLegacyWork(work, order) && validSummaryAndSize(work)
	case 2:
		_, ok := closedObject(work, []string{"version", "order"}, []string{"summary"})
		return ok && distinctProjectionOrder(order, generatedProjectionID) && validSummaryAndSize(work)
	default:
		return false
	}
}

func validLegacyWork(work map[string]any, order []any) bool {
	if _, ok := closedObject(work, []string{"version", "next", "tasks", "order"}, []string{"summary"}); !ok {
		return false
	}
	tasks, hasTasks := work["tasks"].(map[string]any)
	if _, ok := browserInteger(work["next"]); !ok || !hasTasks || len(tasks) != len(order) {
		return false
	}
	return distinctProjectionOrder(order, func(value any) (string, bool) {
		key, isString := value.(string)
		task, isObject := tasks[key].(map[string]any)
		if !isString || !isObject {
			return "", false
		}
		if child, found := task["child"]; found {
			_, ok := generatedProjectionID(child)
			return key, ok
		}
		return key, true
	})
}

func distinctProjectionOrder(order []any, keyOf func(any) (string, bool)) bool {
	seen := make(map[string]struct{}, len(order))
	for _, value := range order {
		key, valid := keyOf(value)
		if _, duplicate := seen[key]; !valid || duplicate {
			return false
		}
		seen[key] = struct{}{}
	}
	return true
}

func validSummaryAndSize(document map[string]any) bool {
	summary, found := document["summary"]
	return (!found || validProjectionSummary(summary)) && projectionWithinBytes(document, 128*1024)
}

// applyShell applies one dashboard action to a detached copy, or refuses
// the whole action. Attribution comes from the write owner, never the body.
func applyShell(base any, action string, body, attr fieldsMap) (fieldsMap, error) {
	if !validShellMetadata(base) {
		return nil, ErrInvalid
	}
	shell := obj(base)
	next := maps.Clone(shell)
	items := maps.Clone(obj(shell["items"]))
	order := slices.Clone(shell["order"].([]any))
	place := func(id string) (int, bool) {
		before, ok := body["beforeId"]
		if !ok {
			return len(order), true
		}
		b, valid := generatedProjectionID(before)
		at := slices.Index(order, any(b))
		return at, valid && b != id && at >= 0
	}
	switch action {
	case "summary.set":
		if !shape(body, "line1 line2", "") {
			return nil, ErrInvalid
		}
		value := maps.Clone(body)
		value["attribution"] = attr
		next["summary"] = value
	case "summary.clear":
		if len(body) != 0 {
			return nil, ErrInvalid
		}
		delete(next, "summary")
	case "item.add", "reading.suggest", "item.remove", "item.move", "item.set":
		fields := map[string][2]string{
			"item.add":        {"itemId item", "beforeId"},
			"reading.suggest": {"itemId pageId readingId", "beforeId note audience"},
			"item.remove":     {"itemId", ""},
			"item.move":       {"itemId", "beforeId"},
			"item.set":        {"itemId item", ""},
		}[action]
		required, optional := fields[0], fields[1]
		id, ok := generatedProjectionID(body["itemId"])
		if !shape(body, required, optional) || !ok {
			return nil, ErrInvalid
		}
		_, exists := items[id]
		switch action {
		case "item.add", "reading.suggest":
			if exists {
				return nil, ErrInvalid
			}
			item := body["item"]
			if action == "reading.suggest" {
				reading := fieldsMap{"kind": "reading", "pageId": body["pageId"], "readingId": body["readingId"]}
				for _, field := range []string{"note", "audience"} {
					put(reading, field, body[field])
				}
				item = reading
			}
			at, valid := place(id)
			if !valid {
				return nil, ErrInvalid
			}
			items[id] = item
			order = slices.Insert(order, at, any(id))
		default:
			if !exists {
				return nil, ErrInvalid
			}
			if action == "item.move" && body["beforeId"] == body["itemId"] {
				return next, nil
			}
			if action == "item.set" {
				items[id] = body["item"]
				break
			}
			order = slices.DeleteFunc(order, func(v any) bool { return v == id })
			if action == "item.remove" {
				delete(items, id)
				break
			}
			at, valid := place(id)
			if !valid {
				return nil, ErrInvalid
			}
			order = slices.Insert(order, at, any(id))
		}
		next["items"], next["order"] = items, order
	default:
		return nil, ErrInvalid
	}
	if !validShellMetadata(next) {
		return nil, ErrInvalid
	}
	return next, nil
}
