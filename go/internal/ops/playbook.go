package ops

import (
	"fmt"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// Playbooks are optional guidance. Core alone publishes or retracts them.
const playbookName = "tmux-squad"

func (a *app) runPlaybook(sub *Matches) int {
	action := sub.Command.Spec.Name
	var core *Core
	if action == "install" || action == "rm" {
		var err *SquadError
		core, err = discoverCore()
		if err != nil {
			return a.finish(nil, err, nil)
		}
	}
	if name, _ := sub.Value("playbook"); action != "ls" && name != playbookName {
		return a.finish(nil, newError("SQUAD_PLAYBOOK_UNKNOWN", fmt.Sprintf("No playbook named '%s'. Available: %s.", name, playbookName)), nil)
	}
	raw, err := guidance.ReadFile("guides/" + playbookName + "/SKILL.md")
	if err != nil {
		return a.finish(nil, newError("SQUAD_PLAYBOOK_UNKNOWN", "Missing embedded playbook."), nil)
	}
	skill := string(raw)
	switch action {
	case "ls":
		header, _, _ := strings.Cut(skill, "\n---")
		_, rest, _ := strings.Cut(header, "\ndescription: ")
		description, _, _ := strings.Cut(rest, "\n")
		doc := Obj("playbooks", []any{Obj("name", playbookName, "description", description)})
		return a.finish(doc, nil, func(term clistyle.Terminal) string {
			rows := clistyle.NewTable(clistyle.ColumnName, clistyle.ColumnDetail)
			rows.AddRow(clistyle.Cell{Text: playbookName}, clistyle.Cell{Text: description})
			var out strings.Builder
			clistyle.WriteList(&out, term, []clistyle.ListSection{{Title: "playbooks", Count: intPtr(1), Rows: rows, Hint: "tmt ops playbook show " + playbookName}})
			return out.String()
		})
	case "show":
		return a.finish(Obj("name", playbookName, "content", skill), nil, func(clistyle.Terminal) string { return skill })
	case "install":
		return a.installPlaybook(core, sub, skill)
	default:
		return a.removePlaybook(core, sub)
	}
}

func (a *app) installPlaybook(core *Core, sub *Matches, skill string) int {
	force := sub.Flag("force")
	policy := "A path there that tmt does not manage is left alone, and the install is refused."
	if force {
		policy = "A path there that tmt does not manage is backed up and replaced."
	}
	plan := fmt.Sprintf("tmt ops playbook install will publish the skill '%s' (%d bytes) into the skill directory of each agent tmt detects, owned by 'ops'.\n  %s\n  Squad never runs a playbook; it is guidance for your lead agent.", playbookName, len(skill), policy)
	if sub.Flag("print") {
		return a.finish(Obj("name", playbookName, "owner", "ops", "bytes", Num(len(skill)), "force", force, "plan", plan), nil, func(clistyle.Terminal) string { return plan + "\n" })
	}
	if err := a.asker().ask(a.consent(sub), plan, "Install this playbook?"); err != nil {
		return a.finish(nil, err, nil)
	}
	entry := Obj("name", playbookName, "files", []any{Obj("path", "SKILL.md", "content", skill)})
	reply, err := core.API("skills.install", Obj("owner", "ops", "consent", true, "force", force, "skills", []any{entry}))
	if err != nil {
		if err.Code == "SKILL_CONFLICT" {
			err = hintedError(err.Code, err.Message+" Nothing was changed", "; ", "pass --force to back that path up and replace it.")
		}
		return a.finish(nil, err, nil)
	}
	published := Path(reply, "published")
	targets, _ := Arr(published)
	var lines []string
	for _, target := range targets {
		if Path(target, "changed") != true {
			continue
		}
		line := "Installed " + playbookName
		if agent, ok := Str(Path(target, "agent")); ok {
			line += " for " + agent
		}
		path, _ := Str(Path(target, "target"))
		line += ": " + path
		if backup, ok := Str(Path(target, "backup")); ok {
			line += " (backup: " + backup + ")"
		}
		lines = append(lines, line)
	}
	return a.finish(Obj("name", playbookName, "owner", "ops", "published", published, "changed", len(lines) > 0), nil, func(term clistyle.Terminal) string {
		if len(lines) == 0 {
			return "Already installed; nothing changed.\n"
		}
		var out strings.Builder
		for _, line := range lines {
			clistyle.WriteSuccess(&out, term, line)
		}
		return out.String()
	})
}

func (a *app) removePlaybook(core *Core, sub *Matches) int {
	plan := fmt.Sprintf("tmt ops playbook rm will remove the skill '%s' that squad published into your agents' skill directories.\n  A copy you replaced or edited is kept, and squad's other skills (such as tmt-ops) stay.", playbookName)
	if err := a.asker().ask(a.consent(sub), plan, "Remove this playbook?"); err != nil {
		return a.finish(nil, err, nil)
	}
	reply, err := core.API("skills.remove", Obj("owner", "ops", "consent", true, "skills", []any{playbookName}))
	if err != nil {
		return a.finish(nil, err, nil)
	}
	paths := func(key string) []string {
		values, _ := Arr(Path(reply, key))
		var out []string
		for _, v := range values {
			s, _ := Str(v)
			out = append(out, s)
		}
		return out
	}
	removed, kept := paths("removed"), paths("kept")
	doc := Obj("name", playbookName, "owner", "ops", "removed", Path(reply, "removed"), "kept", Path(reply, "kept"), "changed", len(removed) > 0)
	return a.finish(doc, nil, func(term clistyle.Terminal) string {
		var out strings.Builder
		if len(removed) > 0 {
			clistyle.WriteSuccess(&out, term, "Removed "+playbookName+": "+strings.Join(removed, ", "))
		} else {
			out.WriteString(playbookName + " was not installed; nothing changed.\n")
		}
		if len(kept) > 0 {
			out.WriteString("Kept (no longer squad's copy): " + strings.Join(kept, ", ") + "\n")
		}
		return out.String()
	})
}
