package ops

import (
	"embed"
	"io"
)

// The extension archive owns the authored skill and the optional playbook
// stays outside its skill inventory. TestEmbeddedGuidance checks both copies.
// The references are here only: the command prints them and nothing installs them.
//
//go:embed guides
var guidance embed.FS

func (a *app) showSkill(sub *Matches) int {
	path := "guides/tmt-ops/SKILL.md"
	if ref, ok := sub.Value("reference"); ok {
		path = "guides/tmt-ops/references/" + ref + ".md"
	}
	data, err := guidance.Open(path)
	if err != nil {
		return 1
	}
	defer data.Close()
	_, err = io.Copy(a.streams.Stdout, data)
	return exitOf(err, 0)
}

// The grammar admits only the authored reference names.
var skillReferences = []string{
	"views", "layout", "appearance", "snapshots", "activity", "cron",
	"checklists", "conversations", "keys", "idle-alerts", "configuration", "markup",
}

func skillReferenceNames() []string { return skillReferences }
