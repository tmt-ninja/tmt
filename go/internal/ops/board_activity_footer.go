package ops

// The Activity legend follows the visible section and effective bindings.
func (a *boardApp) digestHints(width int) []keyHint {
	s := &a.orch
	snap := s.snapshot()
	keys := a.bindings()
	var moves, actions []keyHint
	tail := []keyHint{{"?", "help"}}
	if a.workspace.Query != "" {
		tail = append(tail, keyHint{"Esc", "clear filter"})
	}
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
	if keys["["] != nil && keys["]"] != nil && uiIs(keys["["], "DeckPrevious") && uiIs(keys["]"], "DeckNext") {
		actions = append(actions, keyHint{"[ ]", "page"})
	} else {
		add("DeckPrevious", "[", "prev")
		add("DeckNext", "]", "next")
	}
	switch s.section {
	case sectionChart:
		if a.showImpact() && s.trialMinutes != 0 {
			moves = []keyHint{{"←→", "interval"}, {"↑↓", "agent"}}
			if a.liveRules() {
				add("PlanOnly", "enter", "draft rule")
			}
			back := "actual"
			if s.routeBack != nil {
				back = "route"
			}
			if a.workspace.Query == "" {
				tail = append(tail, keyHint{"Esc", back})
			}
			break
		}
		if a.showImpact() {
			moves = []keyHint{{"←→", "period"}, {"↑↓", "agent"}}
			action := "people"
			if a.selectedMember() != nil {
				action = "adjust"
			}
			add("PlanOnly", "enter", action)
			if keys["t"] == nil {
				actions = append(actions, keyHint{"t", "what if"})
			}
			if keys["V"] == nil {
				actions = append(actions, keyHint{"V", "sort"})
			}
			add("PlanToggle", "space", "usage")
			add("DigestDetails", "i", "basis")
			break
		}
		if a.impactAvailable() {
			add("PlanToggle", "space", "savings")
		}
		bar := "day"
		if a.digestWindow == DigestDay {
			bar = "hour"
		}
		if !a.digestMatches() {
			bar = "bar"
		}
		moves = []keyHint{{"←→", bar}}
		if a.digestPanels().Shown(DigestList) {
			moves = append(moves, keyHint{"↑↓", "agent"})
			add("PlanOnly", "enter", "people")
		}
		add("UsageControls", "b", "range")
		add("SavingsUnit", "$", "TOK/$")
		add("DigestDetails", "i", "estimate basis")
	case sectionAgents:
		moves = []keyHint{{"↑↓", "agent"}}
		moves = append(moves, a.heldHint()...)
		if a.selectedMember() != nil {
			add("PlanOnly", "enter", "adjust")
			add("Why", "w", "why")
			if s.followNow && a.selectedMember().HasRoom {
				delivery("base mode")
			}
		} else {
			if a.digestPanels().SideShown() {
				add("PlanOnly", "enter", "rules")
			}
			add("Why", "w", "snapshots")
		}
		add("Search", "/", "filter")
	case sectionMatrix:
		moves = []keyHint{{"↑↓", "from"}, {"←→", "to"}, {"/", "squad"}}
		if s.matrix.narrow {
			moves[0].label = "to"
			moves[1].label = "from"
		}
		add("PlanToggle", "space", "find")
		if !s.matrix.heat && s.matrix.header == matrixHeaderNone {
			add("PlanOnly", "enter", "actions")
		}
		if s.matrix.heat {
			moves = []keyHint{{"↑↓", "pair"}, {"←→", "direction"}, {"Enter", "routes"}, {"/", "squad"}}
		}
		if a.routeTrialAvailable() && a.bindings()["t"] == nil {
			actions = append(actions, keyHint{"t", "what if"})
		}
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
			if a.liveRules() {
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
				add("PlanOnly", "enter", "message")
			}
			if s.followNow && len(a.ownerOpenCards()) > 0 {
				moves = []keyHint{{"↑↓", "suggestion"}}
				add("AllowOnce", "a", "preview")
				add("DismissSuggestion", "delete", "dismiss")
			}
			if s.followNow {
				delivery("owner")
			}
		case deckJobs:
			moves = []keyHint{{"↑↓", "job"}}
			if job := s.selectedJob(); job != nil {
				add("PlanOnly", "enter", "show text")
				if job.key != nil && s.followNow {
					if job.state != cronJobNoOwner {
						label := "pause"
						if job.state == cronJobPaused {
							label = "resume"
						}
						add("PlanToggle", "space", label)
						add("ReleaseHeld", "r", "run")
					}
					add("OrchestrationEdit", "e", "edit")
				}
			}
			if s.followNow {
				add("JobNew", "n", "new job")
			}
		}
	}
	return fitHints(append(moves, actions...), tail, width)
}
