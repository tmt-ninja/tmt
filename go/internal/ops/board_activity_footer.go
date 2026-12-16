package ops

// The Activity legend follows the visible section and effective bindings.
func (a *boardApp) digestHints(width int) []keyHint {
	s := &a.orch
	snap := s.snapshot()
	keys := a.bindings()
	var moves, actions []keyHint
	add := func(name, preferred, label string) {
		key := a.effectiveKey(keys, isUI(name), preferred)
		if key == "" {
			return
		}
		display := keyLabel(key)
		if key == "space" {
			display = "Space"
		}
		actions = append(actions, keyHint{display, label})
	}
	delivery := func(label string) {
		if k := a.effectiveKey(keys, func(x *Action) bool { return x.Verb == "digest" }, "o"); k != "" {
			moves = append(moves, keyHint{keyLabel(k), label})
		}
	}
	add("OrchestrationSection", "tab", "section")
	switch s.section {
	case sectionChart:
		bar := "day"
		if a.digestWindow == DigestDay {
			bar = "hour"
		}
		if !a.digestMatches() {
			bar = "bar"
		}
		moves = []keyHint{{"←→", bar}}
		add("UsageControls", "b", "range")
		add("SavingsUnit", "$", "TOK/$")
	case sectionAgents:
		moves = []keyHint{{"↑↓", "agent"}}
		moves = append(moves, a.heldHint()...)
		if a.selectedMember() != nil {
			delivery("delivery mode")
		}
		add("Search", "/", "filter")
		add("Why", "w", "why")
		add("DigestDetails", "i", "estimate basis")
	case sectionMatrix:
		moves = []keyHint{{"↑↓←→", "cell"}, {"/", "squad"}, {"Esc", "agent"}}
		add("Why", "w", "why")
		restricted, held := a.matrixActions()
		if restricted {
			add("AllowOnce", "a", "allow once")
		}
		if held {
			add("ReleaseHeld", "r", "release")
		}
		if s.failure != nil || s.unavailable || snap != nil && snap.sending.routes == nil {
			add("ReleaseHeld", "r", "retry")
		}
		add("OwnerView", "c", "owner")
	case sectionDeck:
		switch s.deck {
		case deckRules:
			moves = []keyHint{{"↑↓", "rule"}}
			if snap != nil && snap.writes {
				add("JobNew", "n", "new rule")
				add("FocusHour", "f", "focus agent")
				if s.selectedPlan() != nil {
					add("PlanOnly", "enter", "edit")
					add("PlanToggle", "space", "toggle")
				}
			}
			add("Why", "w", "why")
		case deckOwner:
			if doc, _, _ := a.ownerDocument(); doc != nil && doc.Owner != nil {
				add("PlanOnly", "enter", "send")
			}
			if len(a.ownerOpenCards()) > 0 {
				moves = []keyHint{{"↑↓", "suggestion"}}
				add("AllowOnce", "a", "apply")
				add("DismissSuggestion", "delete", "dismiss")
			}
			delivery("owner")
		case deckJobs:
			moves = []keyHint{{"↑↓", "job"}}
			if job := s.selectedJob(); job != nil {
				add("PlanOnly", "enter", "show text")
				if job.key != nil {
					add("PlanToggle", "space", "pause/resume")
					add("ReleaseHeld", "r", "run")
					add("OrchestrationEdit", "e", "edit")
				}
			}
			add("JobNew", "n", "new job")
		}
		add("DeckNext", "]", "page")
	}
	return fitHints(append(moves, actions...), []keyHint{{"?", "help"}}, width)
}
