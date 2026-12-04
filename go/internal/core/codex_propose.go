package core

// ProposeCodex is native CodexObservation::propose_with_resume
// (tmt-adapters drivers/codex.rs:171-243) for an independent observation of
// the binding's own runtime: starting is a SessionStart, otherwise a
// SessionEnd. Admission of another process (a gone previous runtime or a
// verified owned resume) belongs to the launch intent path, so a different
// runtime refuses here.
func (s BindingSessionState) ProposeCodex(runtime ProcessIncarnation, session string, transition LaunchTransition,
	starting bool,
) (BindingSessionState, bool) {
	if s.Runtime == nil || *s.Runtime != runtime {
		return BindingSessionState{}, false
	}
	if starting && transition == LaunchTransitionCompacted && s.ProviderSessionID == nil {
		return s.NameLaunch(runtime, &session, transition)
	}
	if !starting || transition == LaunchTransitionCompacted {
		return s.Transition(runtime, &session, transition, nil)
	}
	if s.RuntimeState == "ended" {
		return BindingSessionState{}, false
	}
	if s.RuntimeState == "unknown" && s.lastIs(LaunchTransitionEnded) {
		return s.Admit(runtime, &session, transition)
	}
	if transition == LaunchTransitionCleared || transition == LaunchTransitionResumed {
		// Codex clear-start is the provider's context transition; unlike
		// Claude it need not precede it with a clear-end.
		return s.Transition(runtime, s.ProviderSessionID, transition, &session)
	}
	return s.Admit(runtime, &session, transition)
}

// ProposeCodexChannel is native codex channel_hooks transition (:212-226)
// for a verified shared-server observation of the admitted foreground: its
// startup keeps the running state as it is, and any other event is a plain
// transition of the foreground key.
func (s BindingSessionState) ProposeCodexChannel(session string, transition LaunchTransition) (BindingSessionState, bool) {
	if s.Runtime == nil {
		return BindingSessionState{}, false
	}
	if transition == LaunchTransitionStarted {
		return s, s.RuntimeState == "running"
	}
	return s.Transition(*s.Runtime, &session, transition, nil)
}
