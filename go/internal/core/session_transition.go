package core

// sessionKeyIs is native `self.key == Some(key)`: the observed key is the
// recorded runtime incarnation and its provider session, if any.
func (s BindingSessionState) sessionKeyIs(runtime ProcessIncarnation, session *string) bool {
	if s.Runtime == nil || *s.Runtime != runtime {
		return false
	}
	if s.ProviderSessionID == nil || session == nil {
		return s.ProviderSessionID == nil && session == nil
	}
	return *s.ProviderSessionID == *session
}

func (s BindingSessionState) lastIs(transition LaunchTransition) bool {
	return s.LastTransition != nil && *s.LastTransition == string(transition)
}

// Transition is native BindingSessionState::transition (binding/session.rs):
// an end, compaction, clear or resume of the exact observed key. An ended
// runtime refuses; after a recorded end only another end applies. A next
// session renames the key only for a clear or resume. An end leaves the
// runtime unknown; anything else keeps it running.
func (s BindingSessionState) Transition(runtime ProcessIncarnation, session *string, transition LaunchTransition,
	next *string,
) (BindingSessionState, bool) {
	if !s.sessionKeyIs(runtime, session) || s.RuntimeState == "ended" {
		return BindingSessionState{}, false
	}
	if s.RuntimeState == "unknown" && s.lastIs(LaunchTransitionEnded) && transition != LaunchTransitionEnded {
		return BindingSessionState{}, false
	}
	switch transition {
	case LaunchTransitionEnded, LaunchTransitionCompacted, LaunchTransitionCleared, LaunchTransitionResumed:
	default:
		return BindingSessionState{}, false
	}
	if next != nil && transition != LaunchTransitionCleared && transition != LaunchTransitionResumed {
		return BindingSessionState{}, false
	}
	out := s
	if next != nil {
		value := *next
		out.ProviderSessionID = &value
	}
	last := string(transition)
	out.LastTransition = &last
	out.RuntimeState = "running"
	if transition == LaunchTransitionEnded {
		out.RuntimeState = "unknown"
	}
	return out, true
}

// NameLaunch is native BindingSessionState::name_launch: a resume or
// compaction names the running launch-owned key of the same process that no
// start named yet.
func (s BindingSessionState) NameLaunch(runtime ProcessIncarnation, session *string, transition LaunchTransition,
) (BindingSessionState, bool) {
	if transition != LaunchTransitionResumed && transition != LaunchTransitionCompacted ||
		s.Runtime == nil || *s.Runtime != runtime || s.ProviderSessionID != nil || session == nil ||
		s.LaunchOwner == nil || s.RuntimeState != "running" {
		return BindingSessionState{}, false
	}
	value, named, owner := runtime, *session, *s.LaunchOwner
	last := string(transition)
	return BindingSessionState{RuntimeState: "running", LastTransition: &last, Runtime: &value,
		ProviderSessionID: &named, LaunchOwner: &owner}, true
}

// HoldSwitch is native BindingSessionState::hold_switch: a launch-owned
// running runtime whose same process starts another conversation by clear or
// resume before its matching end is held as unknown until that end.
func (s BindingSessionState) HoldSwitch(runtime ProcessIncarnation, session *string, transition LaunchTransition,
) (BindingSessionState, bool) {
	if s.Runtime == nil || s.RuntimeState != "running" || s.LaunchOwner == nil || *s.Runtime != runtime ||
		s.ProviderSessionID == nil || session != nil && *s.ProviderSessionID == *session ||
		transition != LaunchTransitionCleared && transition != LaunchTransitionResumed {
		return BindingSessionState{}, false
	}
	out := s
	out.RuntimeState = "unknown"
	last := string(transition)
	out.LastTransition = &last
	return out, true
}

// Admit is native BindingSessionState::admit for a live process: a started,
// resumed or forked conversation (or a clear right after a recorded end of
// the same process) becomes the running key. The same process keeps its
// launch owner; an ended runtime, or another conversation of a named key
// without that turnover, refuses.
func (s BindingSessionState) Admit(runtime ProcessIncarnation, session *string, transition LaunchTransition,
) (BindingSessionState, bool) {
	same := s.Runtime != nil && *s.Runtime == runtime
	turnover := same && s.RuntimeState == "unknown" && s.lastIs(LaunchTransitionEnded)
	switch {
	case transition == LaunchTransitionStarted || transition == LaunchTransitionResumed || transition == LaunchTransitionForked:
	case turnover && transition == LaunchTransitionCleared:
	default:
		return BindingSessionState{}, false
	}
	if same && (s.RuntimeState == "ended" ||
		s.ProviderSessionID != nil && (session == nil || *s.ProviderSessionID != *session) && !turnover) {
		return BindingSessionState{}, false
	}
	value := runtime
	last := string(transition)
	out := BindingSessionState{RuntimeState: "running", LastTransition: &last, Runtime: &value}
	if session != nil {
		named := *session
		out.ProviderSessionID = &named
	}
	if same && s.LaunchOwner != nil {
		owner := *s.LaunchOwner
		out.LaunchOwner = &owner
	}
	return out, true
}
