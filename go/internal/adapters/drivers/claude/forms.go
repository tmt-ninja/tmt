package claude

import (
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// FormKeys mirrors the captured native Claude Code 2.1.325 key plan.
func FormKeys(form core.ProviderForm, version string, answer core.FormAnswer) []ports.KeyStep {
	if version != "2.1.325" || form.Truncated {
		return nil
	}
	enter := ports.KeyStep{Key: "Enter"}
	down := ports.KeyStep{Key: "Down"}
	if form.Kind == core.FormPlanApproval && answer.Decision != nil {
		if *answer.Decision {
			// Choose manual approval, never auto mode.
			return []ports.KeyStep{down, enter}
		}
		return []ports.KeyStep{{Key: "Escape"}}
	}
	if form.Kind != core.FormQuestion || answer.Decision != nil || len(form.Questions) != len(answer.Questions) {
		return nil
	}
	keys := make([]ports.KeyStep, 0)
	tabbed := len(form.Questions) > 1
	for i, question := range form.Questions {
		if !question.FreeText {
			return nil
		}
		checked := answer.Questions[i]
		other := len(question.Options)
		if question.Choice == core.FormSingle {
			switch {
			case len(checked.Picks) == 1 && checked.Other == nil && checked.Picks[0] < uint64(other):
				keys = append(keys, slices.Repeat([]ports.KeyStep{down}, int(checked.Picks[0]))...)
			case len(checked.Picks) == 0 && checked.Other != nil:
				keys = append(keys, slices.Repeat([]ports.KeyStep{down}, other)...)
				keys = append(keys, ports.KeyStep{Literal: *checked.Other})
			default:
				return nil
			}
			keys = append(keys, enter)
			continue
		}
		tabbed = true
		cursor := 0
		for _, pick := range checked.Picks {
			if pick >= uint64(other) || pick < uint64(cursor) {
				return nil
			}
			keys = append(keys, slices.Repeat([]ports.KeyStep{down}, int(pick)-cursor)...)
			keys = append(keys, enter)
			cursor = int(pick)
		}
		if checked.Other != nil {
			keys = append(keys, slices.Repeat([]ports.KeyStep{down}, other-cursor)...)
			keys = append(keys, ports.KeyStep{Literal: *checked.Other})
			cursor = other
		}
		keys = append(keys, slices.Repeat([]ports.KeyStep{down}, other+1-cursor)...)
		keys = append(keys, enter)
	}
	if tabbed {
		keys = append(keys, enter)
	}
	return keys
}
