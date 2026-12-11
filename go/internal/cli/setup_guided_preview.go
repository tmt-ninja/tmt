package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// writeGuidedSetupPreview presents the frozen choices before any consent.
func writeGuidedSetupPreview(w io.Writer, terminal clistyle.Terminal, userHome string,
	plan install.GuidedSetupHooks, extensions guidedExtensionPlan,
) error {
	if err := writeGuidedSetupAgentsPreview(w, terminal, userHome, plan); err != nil {
		return err
	}
	return writeGuidedExtensionPreview(w, terminal, extensions)
}

func writeGuidedSetupAgentsPreview(w io.Writer, terminal clistyle.Terminal, userHome string, plan install.GuidedSetupHooks) error {
	homePath := func(path string) string { return clistyle.HomePath(path, userHome) }
	agents := clistyle.NewTable(clistyle.ColumnFixed, clistyle.ColumnName, clistyle.ColumnDetail)
	var absent []string
	for _, row := range plan.Detections {
		var mark clistyle.Mark
		var detail string
		switch row.State {
		case install.GuidedSetupProviderPresent:
			mark, detail = clistyle.MarkDone, "present"
		case install.GuidedSetupProviderConfigOnly:
			mark, detail = clistyle.MarkWarning, "config only; skills, no hooks (no executable on PATH)"
		case install.GuidedSetupProviderBroken:
			mark, detail = clistyle.MarkFailed, "not runnable: "+row.Reason
		default:
			absent = append(absent, row.Provider)
			continue
		}
		agents.AddRow(clistyle.Cell{Text: mark.Glyph(clistyle.CurrentGlyphs()), Token: mark.Token()},
			clistyle.Cell{Text: row.Provider}, clistyle.Cell{Text: detail})
	}
	found := len(plan.Detections) - len(absent)
	sections := []clistyle.ListSection{{Title: "agents", Count: &found, Rows: agents}}
	if len(absent) != 0 {
		sections[0].Note = "not found: " + strings.Join(absent, " · ")
	}
	changes := clistyle.NewTable(clistyle.ColumnFixed, clistyle.ColumnDetail, clistyle.ColumnDetail)
	changeCount := 0
	addChange := func(kind, target, detail string) {
		changes.AddRow(clistyle.Cell{Text: kind, Token: clistyle.TokenDim}, clistyle.Cell{Text: target},
			clistyle.Cell{Text: detail, Token: clistyle.TokenDim})
		changeCount++
	}
	for _, skill := range plan.CoreSkills {
		if skill.State == install.GuidedCoreSkillCurrent {
			continue
		}
		detail := skill.Provider
		if skill.State == install.GuidedCoreSkillForeign {
			detail += "; replaces an older TMT skill from " + homePath(skill.PriorSource)
		}
		addChange("skill", homePath(skill.Path), detail)
	}
	for _, skill := range plan.OwnedSkills {
		addChange("skill", homePath(skill.Path), "extension")
	}
	var notes []string
	usageOn, usageOff := false, false
	recordUsage := func(change install.SetupChange) {
		if !change.Usage {
			notes = append(notes, change.Diagnostic)
		}
		usageOn = usageOn || change.Changed && change.Usage
		usageOff = usageOff || change.Changed && !change.Usage
	}
	for _, hook := range plan.Files {
		change := hook.Preview()
		recordUsage(change)
		if !change.Changed {
			continue
		}
		resolved, directory := hook.SettingsPreviewPaths()
		target := homePath(change.SettingsPath)
		if resolved != change.SettingsPath {
			target += " -> " + homePath(resolved)
		}
		addChange("hooks", target, fmt.Sprintf("%s; backups in %s (warning above 32; manual cleanup only)",
			hook.Events(), homePath(directory)))
	}
	for _, entry := range plan.PerLaunch {
		change := entry.Plan.Preview()
		recordUsage(change)
		if change.Changed {
			choice := "off"
			if change.Usage {
				choice = "on"
			}
			addChange("usage", change.Provider, "per-launch usage collection "+choice+" (saved in setup record)")
		}
	}
	if allowance := plan.Allowance; allowance != nil && allowance.Step != install.GuidedAllowanceBlocked {
		addChange("mod", homePath(allowance.Path), "claude; "+install.ClaudeAllowancePurpose)
	}
	if changeCount != 0 {
		sections = append(sections, clistyle.ListSection{Title: "changes", Count: &changeCount, Rows: changes})
	}
	if len(plan.Kept) != 0 {
		kept := clistyle.NewTable(clistyle.ColumnDetail, clistyle.ColumnDetail)
		for _, row := range plan.Kept {
			kept.AddRow(clistyle.Cell{Text: homePath(row.Path)}, clistyle.Cell{Text: row.Reason})
		}
		count := len(plan.Kept)
		sections = append(sections, clistyle.ListSection{Title: "kept", Count: &count, Rows: kept})
	}
	if err := clistyle.WriteList(w, terminal, sections); err != nil {
		return err
	}
	if usageOff {
		notes = append(notes, setupAnswersNote)
	}
	if usageOn {
		notes = append(notes, setupUsageNote)
	}
	if allowance := plan.Allowance; allowance != nil && allowance.Step == install.GuidedAllowanceBlocked {
		notes = append(notes, "Leaves "+clistyle.Escape(allowance.Path)+" as it is: it is not TMT's, so the claude mod is not installed.")
	}
	for _, note := range notes {
		if _, err := fmt.Fprintln(w, note); err != nil {
			return err
		}
	}
	return nil
}

func writeGuidedExtensionPreview(w io.Writer, terminal clistyle.Terminal, extensions guidedExtensionPlan) error {
	if err := writeGuidedExtensionHeading(w, terminal, extensions); err != nil {
		return err
	}
	for _, row := range extensions {
		selected := " "
		if row.selected {
			selected = "x"
		}
		if _, err := fmt.Fprintf(w, "  [%s] %-7s %s\n", selected, row.label(), row.description()); err != nil {
			return err
		}
	}
	return nil
}

func writeGuidedExtensionHeading(w io.Writer, terminal clistyle.Terminal, extensions guidedExtensionPlan) error {
	if _, err := fmt.Fprintln(w, "Official extensions (bundled agent skills included)"); err != nil {
		return err
	}
	for _, row := range extensions {
		if row.failure != nil {
			if err := clistyle.WriteWarning(w, terminal, row.product+": "+row.failure.Message, ""); err != nil {
				return err
			}
		}
	}
	return nil
}
