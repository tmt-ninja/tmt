package usage

import (
	"encoding/hex"
	"regexp"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

var familyRolloutName = regexp.MustCompile("^rollout-([0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}-[0-9]{2}-[0-9]{2})-(.+)[.]jsonl$")

// FamilyRolloutName returns the native filename timestamp and exact session spelling.
func FamilyRolloutName(name string) (stamp, session string) {
	parts := familyRolloutName.FindStringSubmatch(name)
	if parts == nil || !ValidFamilyUUID(parts[2]) {
		return "", ""
	}
	return parts[1], parts[2]
}

// FamilyRolloutPath additionally requires the date directories to agree.
func FamilyRolloutPath(path string) (stamp, session string) {
	date, name, ok := strings.Cut(path, "/rollout-")
	if !ok {
		return "", ""
	}
	stamp, session = FamilyRolloutName("rollout-" + name)
	if stamp == "" || date != strings.ReplaceAll(stamp[:10], "-", "/") {
		return "", ""
	}
	return stamp, session
}

// ValidFamilyUUID accepts the UUID spellings used by native family discovery.
func ValidFamilyUUID(value string) bool {
	switch len(value) {
	case 32:
		_, err := hex.DecodeString(value)
		return err == nil
	case 38:
		if value[0] != '{' || value[37] != '}' {
			return false
		}
		value = value[1:37]
	case 45:
		if !strings.HasPrefix(value, "urn:uuid:") {
			return false
		}
		value = value[9:]
	}
	return core.ValidUUID(strings.ToLower(value))
}
