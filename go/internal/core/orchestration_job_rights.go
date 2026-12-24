package core

import "slices"

// JobActor is the caller of a job write as Core verified it. A nil actor is a
// caller Core cannot verify.
type JobActor struct {
	ID   IdentityID
	Name Name
	// RecordedUser is the person this installation records as its user.
	RecordedUser bool
}

// JobSquad is the active squad room a job belongs to.
type JobSquad struct {
	Name      string
	Members   []IdentityID
	Leads     []IdentityID
	LeadNames []string
}

// JobStanding is who may change one job: its owner and, when it has one, its
// squad.
type JobStanding struct {
	Owner     *IdentityID
	OwnerName string
	Squad     *JobSquad
}

// Admit is the one rule for changing a job: the recorded user, the lead of the
// job's squad, or the job's owner for its own job, who in a squad must still be
// a member of it. It guards against mistakes by cooperating agents, not against
// code running as the same OS user.
func (s JobStanding) Admit(actor *JobActor) *RequestFailure {
	if actor == nil {
		return &RequestFailure{Code: "ORCH_SENDER_UNKNOWN", Status: 1,
			Message: "Not done: TMT cannot tell which agent is asking. Run it in that agent's own pane."}
	}
	if actor.RecordedUser || s.Squad != nil && slices.Contains(s.Squad.Leads, actor.ID) ||
		s.Owner != nil && *s.Owner == actor.ID && (s.Squad == nil || slices.Contains(s.Squad.Members, actor.ID)) {
		return nil
	}
	var message string
	switch {
	case s.Squad == nil && s.Owner == nil:
		message = "Not done: only the user can change this job, in their own terminal."
	case s.Squad == nil:
		message = "Not done: only its owner " + s.OwnerName + " or the user can change this job, in their own terminal."
	default:
		lead := "the squad lead"
		if len(s.Squad.LeadNames) > 0 {
			lead = "the lead " + s.Squad.LeadNames[0]
		}
		if slices.Contains(s.Squad.Members, actor.ID) {
			message = string(actor.Name) + " can change only its own jobs in " + s.Squad.Name + ". For this one, ask " + lead + " or the user."
			if s.Owner == nil {
				message = "Not done: only " + lead + " or the user can do this in " + s.Squad.Name + "."
			}
		} else {
			message = string(actor.Name) + " is not in " + s.Squad.Name + ". To change its jobs, ask " + lead + " or the user."
		}
	}
	return &RequestFailure{Code: "ORCH_JOB_NOT_PERMITTED", Status: 1, Message: message}
}

// AdmitNewOwner is the one rule for giving a job another owner: the recorded
// user or the lead of the job's squad. The owner may not hand its job on.
func (s JobStanding) AdmitNewOwner(actor *JobActor) *RequestFailure {
	s.Owner = nil
	failure := s.Admit(actor)
	if failure != nil && actor != nil && s.Squad == nil {
		failure.Message = "Not done: only the user can give this job another owner, in their own terminal."
	}
	return failure
}

// AdmitSend is the one rule for sending a job now: in a squad the recorded user
// or its lead, otherwise the recorded user or the job's owner.
func (s JobStanding) AdmitSend(actor *JobActor) *RequestFailure {
	if s.Squad == nil {
		return s.Admit(actor)
	}
	// The same refusals as a change, with the owner's own right left out.
	s.Owner = nil
	return s.Admit(actor)
}
