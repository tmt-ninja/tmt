package colabschema

import (
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func validProjectionAgent(value any) bool {
	owner, ok := closedObject(value, []string{"id", "name"}, nil)
	if !ok {
		return false
	}
	id, ok := owner["id"].(string)
	return ok && colabmodel.ValidCoreID(id) && validPublisherLabel(owner["name"])
}

func validPageWorkField(key string, value any) bool {
	switch key {
	case "owner", "agent":
		return validProjectionAgent(value)
	case "priority":
		priority, _ := value.(string)
		return priority == "high" || priority == "normal" || priority == "low"
	case "next", "blocked":
		text, ok := plainProjectionText(value, 800)
		return ok && text != "" && utf8.RuneCountInString(text) <= 200
	case "team":
		name, ok := value.(string)
		if !ok || len(name) == 0 || len(name) > 64 {
			return false
		}
		for index := range len(name) {
			b := name[index]
			if b >= 'a' && b <= 'z' || b >= '0' && b <= '9' {
				continue
			}
			if b != '-' || index == 0 || index == len(name)-1 {
				return false
			}
		}
		return true
	default:
		return false
	}
}
