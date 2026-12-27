package colabschema

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func closedObject(value any, required, optional []string) (map[string]any, bool) {
	object, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	for _, key := range required {
		if object[key] == nil {
			return nil, false
		}
	}
	for key, value := range object {
		if value == nil || (!containsKey(required, key) && !containsKey(optional, key)) {
			return nil, false
		}
	}
	return object, true
}

func containsKey(keys []string, key string) bool {
	for _, candidate := range keys {
		if candidate == key {
			return true
		}
	}
	return false
}

func plainProjectionText(value any, maxBytes int) (string, bool) {
	text, ok := value.(string)
	return text, ok && len(text) <= maxBytes && strings.IndexFunc(text, unicode.IsControl) == -1
}

func validPublisherLabel(value any) bool {
	text, ok := plainProjectionText(value, 128)
	return ok && text != ""
}

func browserInteger(value any) (uint64, bool) {
	var number float64
	switch value := value.(type) {
	case json.Number:
		var err error
		number, err = strconv.ParseFloat(string(value), 64)
		if err != nil {
			return 0, false
		}
	case float64:
		number = value
	case int64:
		number = float64(value)
	case uint64:
		number = float64(value)
	default:
		return 0, false
	}
	if number < 0 || number > 9_007_199_254_740_991 || math.Trunc(number) != number {
		return 0, false
	}
	return uint64(number), true
}

func generatedProjectionID(value any) (string, bool) {
	id, ok := value.(string)
	return id, ok && colabmodel.ValidGeneratedID(id)
}

func validProjectionSummary(value any) bool {
	summary, ok := closedObject(value, []string{"line1", "line2", "attribution"}, nil)
	if !ok {
		return false
	}
	for _, line := range []struct {
		key string
		max int
	}{{"line1", 24}, {"line2", 60}} {
		text, ok := plainProjectionText(summary[line.key], line.max*4)
		if !ok || utf8.RuneCountInString(text) > line.max {
			return false
		}
	}
	return validProjectionAttribution(summary["attribution"])
}

func validProjectionAttribution(value any) bool {
	attribution, ok := closedObject(value, []string{"writerId", "timeMs"}, []string{"displayAgent"})
	if !ok {
		return false
	}
	if _, ok := generatedProjectionID(attribution["writerId"]); !ok {
		return false
	}
	if _, ok := browserInteger(attribution["timeMs"]); !ok {
		return false
	}
	if value, found := attribution["displayAgent"]; found {
		agent, ok := closedObject(value, []string{"name"}, []string{"id"})
		if !ok || !validPublisherLabel(agent["name"]) {
			return false
		}
		if value, found := agent["id"]; found {
			id, ok := value.(string)
			return ok && colabmodel.ValidCoreID(id)
		}
	}
	return true
}

// projectionWithinBytes reports whether value is canonical and its JSON, as
// jsonv2 writes it, fits. A page is megabytes and every edit asks several
// times, so it counts the encoding instead of making one. A number counts as
// the integer a browser reads, and any other number is refused.
func projectionWithinBytes(value any, maximum int) bool {
	return countJSON(value, &maximum)
}

// countJSON takes value's size from left and stops once that is overdrawn.
func countJSON(value any, left *int) bool {
	switch value := value.(type) {
	case map[string]any:
		*left -= 2 + max(len(value)-1, 0) // braces, commas
		for key, field := range value {
			*left-- // colon
			if !countJSONString(key, left) || !countJSON(field, left) {
				return false
			}
		}
	case []any:
		*left -= 2 + max(len(value)-1, 0)
		for _, item := range value {
			if !countJSON(item, left) {
				return false
			}
		}
	case string:
		if !countJSONString(value, left) {
			return false
		}
	case nil:
		*left -= len("null")
	case bool:
		*left -= len("true")
		if !value {
			*left--
		}
	default:
		number, ok := browserInteger(value)
		if !ok {
			return false
		}
		var digits [20]byte
		*left -= len(strconv.AppendUint(digits[:0], number, 10))
	}
	return *left >= 0
}

func countJSONString(text string, left *int) bool {
	*left -= len(text) + 2
	for i := 0; i < len(text); i++ {
		switch c := text[i]; {
		case c == '"', c == '\\', c == '\b', c == '\f', c == '\n', c == '\r', c == '\t':
			*left--
		case c < 0x20:
			*left -= len(`\u0000`) - 1
		}
	}
	return utf8.ValidString(text)
}

// marshalProjection encodes a projection value for a typed model parser.
func marshalProjection(value any) ([]byte, bool) {
	encoded, err := jsonv2.Marshal(value)
	return encoded, err == nil
}
