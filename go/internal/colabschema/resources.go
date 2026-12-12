package colabschema

import "strings"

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
