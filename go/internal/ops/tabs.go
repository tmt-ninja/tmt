package ops

import "strings"

// Tab keys (tabs.rs): a squad's name, or a built-in key starting with @.
const (
	tabLeads = "@leads"
	tabAll   = "@all"
)

func builtinTab(key string) bool { return key == tabLeads || key == tabAll }

func userTabKey(name string) string { return "@tab:" + name }

func userTabName(key string) (string, bool) { return strings.CutPrefix(key, "@tab:") }

func aggregateTab(key string) bool {
	_, user := userTabName(key)
	return builtinTab(key) || user
}

func reservedTabName(name string) bool {
	switch name {
	case "leads", "all", "colors", "order", "pin", "hide":
		return true
	}
	return false
}

// validSquadName is squad.rs valid_name: [a-z][a-z0-9-], up to 24 bytes.
func validSquadName(name string) bool {
	if len(name) < 1 || len(name) > 24 || !(name[0] >= 'a' && name[0] <= 'z') {
		return false
	}
	for _, b := range []byte(name[1:]) {
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '-') {
			return false
		}
	}
	return true
}
