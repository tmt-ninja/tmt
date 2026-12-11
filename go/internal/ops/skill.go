package ops

import (
	"embed"
)

// The tmt-ops skill printed by `tmt ops skill show`, byte for byte. Its
// authored source is extensions/tmt-ops/skills/tmt-ops; the test holds
// this copy to those bytes.
//
//go:embed skill
var skillFiles embed.FS

// skillReferences are the on-demand references in the order the entry point
// indexes them and `skill show <name>` lists them (main.rs SKILL_REFERENCES).
var skillReferences = []string{
	"views", "layout", "appearance", "snapshots", "activity", "cron",
	"checklists", "conversations", "keys", "idle-alerts", "configuration", "markup",
}

func skillReferenceNames() []string { return skillReferences }

// skillText returns the entry point, or one admitted reference.
func skillText(reference string) string {
	path := "skill/SKILL.md"
	if reference != "" {
		path = "skill/references/" + reference + ".md"
	}
	body, err := skillFiles.ReadFile(path)
	if err != nil {
		panic("embedded skill " + path + ": " + err.Error())
	}
	return string(body)
}
