package colabschema

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"unicode"
)

const (
	resourceEntries    = 512
	resourceTitleBytes = 128
	resourceMapBytes   = 64 * 1024
)

// validResources admits `meta.resources`: per-resource overrides keyed by a
// resource digest, where agent-supplied fields name the agent that set them.
func validResources(value any) bool {
	document, ok := closedObject(value, []string{"version", "entries"}, nil)
	if !ok {
		return false
	}
	version, ok := browserInteger(document["version"])
	entries, isObject := document["entries"].(map[string]any)
	if !ok || version != 1 || !isObject || len(entries) == 0 || len(entries) > resourceEntries {
		return false
	}
	for key, value := range entries {
		entry, ok := closedObject(value, nil, []string{"title", "pinned", "removed", "agentTitle", "status"})
		if !ok || !validResourceKey(key) || len(entry) == 0 {
			return false
		}
		if field, found := entry["agentTitle"]; found && !validAgentField(field, validResourceTitle) {
			return false
		}
		if field, found := entry["status"]; found && !validAgentField(field, validResourceStatus) {
			return false
		}
		if title, found := entry["title"]; found && !validResourceTitle(title) {
			return false
		}
		for _, flag := range []string{"pinned", "removed"} {
			if value, found := entry[flag]; found && value != true {
				return false
			}
		}
	}
	return projectionWithinBytes(document, resourceMapBytes)
}

// validResourceKey is `url:`, `colab:` or `attachment:` and a lowercase SHA-256.
func validResourceKey(key string) bool {
	kind, digest, found := strings.Cut(key, ":")
	if !found || kind != "url" && kind != "colab" && kind != "attachment" || len(digest) != 64 {
		return false
	}
	for i := range len(digest) {
		if (digest[i] < '0' || digest[i] > '9') && (digest[i] < 'a' || digest[i] > 'f') {
			return false
		}
	}
	return true
}

func validResourceTitle(value any) bool {
	title, ok := plainProjectionText(value, resourceTitleBytes)
	return ok && title != "" && strings.TrimSpace(title) == title
}

func validResourceStatus(value any) bool {
	switch value {
	case "open", "in-progress", "ci-running", "merged", "closed":
		return true
	}
	return false
}

func validAgentField(value any, valid func(any) bool) bool {
	field, ok := closedObject(value, []string{"value", "agent"}, nil)
	return ok && valid(field["value"]) && validAgent(field["agent"])
}

// editResource preserves owner overrides across agent updates. Removal erases
// attribution and remains effective until an explicit restore.
func editResource(meta, body, attr fieldsMap) error {
	key, _ := body["key"].(string)
	if !validResourceKey(key) {
		return ErrInvalid
	}
	entries := maps.Clone(obj(obj(meta["resources"])["entries"]))
	if entries == nil {
		entries = fieldsMap{}
	}
	row := maps.Clone(obj(entries[key]))
	if row == nil {
		row = fieldsMap{}
	}
	switch body["op"] {
	case "agentUpdate":
		agent := attr["displayAgent"]
		if !shape(body, "key op", "title status") || len(body) == 2 || !validAgent(agent) {
			return ErrInvalid
		}
		for field, target := range map[string]string{"title": "agentTitle", "status": "status"} {
			if value, ok := body[field]; ok {
				row[target] = fieldsMap{"value": value, "agent": agent}
			}
		}
	case "rename":
		if !shape(body, "key op title", "") {
			return ErrInvalid
		}
		row["title"] = body["title"]
	default:
		if !shape(body, "key op", "") {
			return ErrInvalid
		}
		switch body["op"] {
		case "clearTitle":
			delete(row, "title")
		case "pin":
			row["pinned"] = true
		case "unpin":
			delete(row, "pinned")
		case "remove":
			delete(row, "agentTitle")
			delete(row, "status")
			row["removed"] = true
		case "restore":
			delete(row, "removed")
		default:
			return ErrInvalid
		}
	}
	if len(row) == 0 {
		delete(entries, key)
	} else {
		entries[key] = row
	}
	if len(entries) == 0 {
		delete(meta, "resources")
	} else {
		meta["resources"] = fieldsMap{"version": json.Number("1"), "entries": entries}
	}
	return nil
}

// ResourceLinks extracts conversation destinations in reading order. A
// resource link can address another mounted page, unlike a block text mark.
func ResourceLinks(body string, accept func(string) bool, emit func(string, string)) {
	var fence byte
	width := 0
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimLeft(line, " \t>")
		if line == "" {
			continue
		}
		if line[0] == '`' || line[0] == '~' {
			n := 0
			for n < len(line) && line[n] == line[0] {
				n++
			}
			if n >= 3 {
				if fence == 0 {
					fence, width = line[0], n
				} else if line[0] == fence && n >= width && strings.TrimSpace(line[n:]) == "" {
					fence = 0
				}
				continue
			}
		}
		if fence != 0 {
			continue
		}
		chars := []rune(line)
		c := mdConvert(chars, func(int) bool { return false }, [][2]int{{0, len(chars)}}, accept)
		visible := chars[:0]
		start := 0
		for _, cut := range c.removed {
			visible = append(visible, chars[start:cut[0]]...)
			start = cut[1]
		}
		visible = append(visible, chars[start:]...)
		r := richText{chars: visible, attrs: make([][]string, len(marks))}
		for _, m := range c.marks {
			if m.mark == "code" || m.mark == "link" {
				r.format(m.from, m.to, "code", "true")
			}
		}
		r.autolink([][2]int{{0, len(visible)}})
		bare := r.attrs[slices.Index(marks, "link")]
		at := 0
		for i := 0; i < len(visible); i++ {
			for at < len(c.marks) && c.marks[at].from <= i {
				m := c.marks[at]
				at++
				if m.mark == "link" && m.from == i {
					emit(m.value, strings.TrimSpace(string(visible[m.from:m.to])))
				}
			}
			if r.has("code", i) {
				continue
			}
			if bare != nil && bare[i] != "" {
				emit(bare[i], "")
				i += len([]rune(bare[i])) - 1
				continue
			}
			if visible[i] == 'c' && (i == 0 || unicode.IsSpace(visible[i-1]) || visible[i-1] == '(') && i+8 <= len(visible) && string(visible[i:i+8]) == "colab://" {
				end := i + 8
				for end < len(visible) && !unicode.IsSpace(visible[end]) && !strings.ContainsRune(").,;!?", visible[end]) {
					end++
				}
				emit(string(visible[i:end]), "")
				i = end - 1
			}
		}
	}
}
