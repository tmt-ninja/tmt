package colabdecoder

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
	if kind == "anchor" && !validShellAnchor(item["anchor"]) {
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

func validShellAnchor(value any) bool {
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
