package core

import "testing"

func TestAStartGoesOnOnlyWithTheSameConversationAndChoices(t *testing.T) {
	claude, codex, opus := DriverClaude, DriverCodex, "opus"
	member := func() ResumeSnapshot {
		return ResumeSnapshot{
			Identity: Identity{ID: "id", Name: "worker"}, PriorBinding: &Binding{ID: "one"},
			PreferredDriver: &claude, PreferredChannel: new(false), ResumeModel: &opus,
			Selected: &ResumeSession{
				Driver: claude, Mode: ResumeRuntimeDefault, ProviderSession: "session",
				State: &ResumeDriverState{Version: 1, JSON: "{}"}, PendingAtMs: new(uint64(4)),
			},
			LaunchPreset: &ResumeLaunchPreset{Executable: "claude"}, Fence: ResumeFence{Version: 1},
		}
	}
	for name, test := range map[string]struct {
		change func(*ResumeSnapshot)
		same   bool
	}{
		"nothing":            {func(*ResumeSnapshot) {}, true},
		"the last activity":  {func(s *ResumeSnapshot) { s.Selected.State.JSON, s.Fence.Version = `{"a":1}`, 2 }, true},
		"the time it ended":  {func(s *ResumeSnapshot) { s.Selected.StaleAtMs = new(uint64(5)) }, true},
		"the binding":        {func(s *ResumeSnapshot) { s.PriorBinding = nil }, true},
		"a start that ended": {func(s *ResumeSnapshot) { s.Selected.PendingAtMs = nil }, true},
		"another start":      {func(s *ResumeSnapshot) { s.Selected.PendingAtMs = new(uint64(5)) }, false},
		"the conversation":   {func(s *ResumeSnapshot) { s.Selected.ProviderSession = "other" }, false},
		"no conversation":    {func(s *ResumeSnapshot) { s.Selected = nil }, false},
		"the tool":           {func(s *ResumeSnapshot) { s.PreferredDriver = &codex }, false},
		"the model":          {func(s *ResumeSnapshot) { s.ResumeModel = nil }, false},
		"the channel":        {func(s *ResumeSnapshot) { s.PreferredChannel = new(true) }, false},
		"the launch preset":  {func(s *ResumeSnapshot) { s.LaunchPreset = nil }, true},
		"the name":           {func(s *ResumeSnapshot) { s.Identity.Name = "other" }, false},
	} {
		t.Run(name, func(t *testing.T) {
			before, now := member(), member()
			test.change(&now)
			if same := before.SameConversation(now); same != test.same {
				t.Fatalf("same = %v", same)
			}
		})
	}
}

func TestReportedInNeedsTheAgentsOwnReport(t *testing.T) {
	session, pending := "conversation", uint64(1)
	reported := func() ResumeSnapshot {
		return ResumeSnapshot{Selected: &ResumeSession{ProviderSession: session},
			PriorBinding: &Binding{ID: "binding", Session: BindingSessionState{RuntimeState: "running", ProviderSessionID: &session}}}
	}
	if !reported().ReportedIn("binding") {
		t.Fatal("a reported conversation does not count")
	}
	for name, change := range map[string]func(*ResumeSnapshot){
		"another binding":            func(s *ResumeSnapshot) { s.PriorBinding.ID = "later" },
		"ended":                      func(s *ResumeSnapshot) { s.PriorBinding.Session.RuntimeState = "ended" },
		"a first start, no report":   func(s *ResumeSnapshot) { s.PriorBinding.Session.ProviderSessionID = nil },
		"a resume still pending":     func(s *ResumeSnapshot) { s.Selected.PendingAtMs = &pending },
		"another conversation":       func(s *ResumeSnapshot) { s.Selected.ProviderSession = "older" },
		"no conversation remembered": func(s *ResumeSnapshot) { s.Selected = nil },
	} {
		s := reported()
		change(&s)
		if s.ReportedIn("binding") {
			t.Errorf("%s counts as reported", name)
		}
	}
}
