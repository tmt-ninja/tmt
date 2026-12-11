package ops

// skillReferences are the tmt-ops skill's on-demand references, in the order
// the entry point indexes them (main.rs SKILL_REFERENCES); `skill show`
// admits these names. The skill's text joins the Go tree at S7, when its
// source moves out of extensions/tmt-ops/skills.
var skillReferences = []string{
	"views", "layout", "appearance", "snapshots", "activity", "cron",
	"checklists", "conversations", "keys", "idle-alerts", "configuration", "markup",
}

func skillReferenceNames() []string { return skillReferences }
