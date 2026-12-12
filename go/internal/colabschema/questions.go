package colabschema

import (
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

const (
	questionsPerPage    = 50
	questionTitlePoints = 200
)

// validAgent is a registered identity: a stable Core ID and its observed
// display name, never authority.
func validAgent(value any) bool {
	agent, ok := closedObject(value, []string{"id", "name"}, nil)
	if !ok {
		return false
	}
	id, ok := agent["id"].(string)
	return ok && colabmodel.ValidCoreID(id) && validPublisherLabel(agent["name"])
}

func validCreator(value any) bool {
	creator, ok := closedObject(value, []string{"agent", "attribution"}, []string{"machineId"})
	if !ok || !validAgent(creator["agent"]) || !validProjectionAttribution(creator["attribution"]) {
		return false
	}
	if machine, found := creator["machineId"]; found {
		_, ok := generatedProjectionID(machine)
		return ok
	}
	return true
}

// validQuestions is the editor-owned registry: only open and handled are
// stored; answered is projected from verified own records.
func validQuestions(value any) bool {
	entries, ok := value.([]any)
	if !ok || len(entries) > questionsPerPage {
		return false
	}
	seen := make(map[string]bool, len(entries))
	for _, value := range entries {
		entry, ok := closedObject(value, []string{"id", "state", "attribution"}, []string{"agent", "title", "group", "task"})
		if !ok {
			return false
		}
		id, ok := entry["id"].(string)
		if !ok || !questionID(id) || seen[id] {
			return false
		}
		seen[id] = true
		if agent, found := entry["agent"]; found && !validAgent(agent) {
			return false
		}
		state, _ := entry["state"].(string)
		if !validProjectionAttribution(entry["attribution"]) || state != "open" && state != "handled" {
			return false
		}
		if title, found := entry["title"]; found {
			text, ok := plainProjectionText(title, questionTitlePoints*4)
			if !ok || text == "" || utf8.RuneCountInString(text) > questionTitlePoints {
				return false
			}
		}
		if group, found := entry["group"]; found {
			if id, ok := group.(string); !ok || !questionID(id) {
				return false
			}
		}
		// A task-era entry may still name the task that handled it (#5825).
		if task, found := entry["task"]; found {
			text, ok := task.(string)
			if !ok || state != "handled" || !legacyTaskNumber(text) {
				return false
			}
		}
	}
	return true
}

// legacyTaskNumber is `T-` and a decimal from 1 to 9,999,999 without a leading zero.
func legacyTaskNumber(value string) bool {
	digits, found := strings.CutPrefix(value, "T-")
	if !found || len(digits) < 1 || len(digits) > 7 || digits[0] == '0' {
		return false
	}
	for i := range len(digits) {
		if digits[i] < '0' || digits[i] > '9' {
			return false
		}
	}
	return true
}

// questionID is the markup checker's lowercase hyphenated UUID shape; unlike
// a Core ID it admits the nil UUID.
func questionID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i := range len(value) {
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if value[i] != '-' {
				return false
			}
		case value[i] >= '0' && value[i] <= '9', value[i] >= 'a' && value[i] <= 'f':
		default:
			return false
		}
	}
	return true
}
