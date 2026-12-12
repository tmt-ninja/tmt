package herdr

import (
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
)

const markerSource = "tmt"
const nameParts = 4
const valueCharacters = 80

var markerIDs = [...]string{"tmt_identity", "tmt_binding", "tmt_server", "tmt_pid"}
var markerNames = [...]string{"tmt_name", "tmt_cname"}

func partKey(key string, i int) string {
	if i == 0 {
		return key
	}
	return key + "_" + strconv.Itoa(i+1)
}

func markerKeys() []string {
	keys := append([]string(nil), markerIDs[:]...)
	for _, key := range markerNames {
		for i := range nameParts {
			keys = append(keys, partKey(key, i))
		}
	}
	return keys
}

func encodeMarker(marker driverprotocol.Marker) []string {
	tokens := []string{
		"tmt_identity=" + marker.IdentityID, "tmt_binding=" + marker.BindingID,
		"tmt_server=" + marker.ServerID, "tmt_pid=" + strconv.FormatUint(marker.PanePID, 10),
	}
	names := [...]string{marker.Name, marker.CanonicalName}
	for i, key := range markerNames {
		text := []rune(names[i])
		if len(text) == 0 || len(text) > nameParts*valueCharacters {
			return nil
		}
		for part := 0; len(text) != 0; part++ {
			n := min(len(text), valueCharacters)
			tokens = append(tokens, partKey(key, part)+"="+string(text[:n]))
			text = text[n:]
		}
	}
	return tokens
}

func decodeMarker(tokens object) *driverprotocol.Marker {
	name := func(key string) string {
		base := field[string](tokens, key)
		if base == "" {
			return ""
		}
		var text strings.Builder
		text.WriteString(base)
		for i := 1; i < nameParts; i++ {
			part := field[string](tokens, partKey(key, i))
			if part == "" {
				break
			}
			text.WriteString(part)
		}
		return text.String()
	}
	pid, ok := unsignedText(field[string](tokens, "tmt_pid"))
	marker := driverprotocol.Marker{IdentityID: field[string](tokens, "tmt_identity"), BindingID: field[string](tokens, "tmt_binding"),
		ServerID: field[string](tokens, "tmt_server"), PanePID: pid, Name: name("tmt_name"), CanonicalName: name("tmt_cname")}
	if !ok || !validPID(pid) || marker.Name == "" || marker.CanonicalName == "" ||
		marker.IdentityID == "" || marker.BindingID == "" || marker.ServerID == "" {
		return nil
	}
	return &marker
}

func unsignedText(s string) (uint64, bool) {
	// Rust's unsigned integer parser accepts one optional leading plus.
	digits := strings.TrimPrefix(s, "+")
	if digits == "" || strings.ContainsFunc(digits, func(r rune) bool { return r < '0' || r > '9' }) {
		return 0, false
	}
	n, err := strconv.ParseUint(digits, 10, 64)
	return n, err == nil
}

func bindingMatches(tokens object, id string) bool {
	current := field[*string](tokens, "tmt_binding")
	return current != nil && *current == id
}
