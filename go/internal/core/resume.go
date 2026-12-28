package core

import "reflect"

// ResumeRuntimeMode is a stored provider-owned mode identifier.
type ResumeRuntimeMode string

const (
	ResumeRuntimeEmbedded ResumeRuntimeMode = "embedded"
	ResumeRuntimeShared   ResumeRuntimeMode = "shared"
	// ResumeRuntimeDefault is native MODE_DEFAULT (Claude, Agy and Pi).
	ResumeRuntimeDefault ResumeRuntimeMode = "default"
)

type ResumeDriverState struct {
	Version uint16
	JSON    string
}

// ResumeFence binds saved provider coordinates across binding changes.
type ResumeFence struct {
	Version uint8
	Digest  [32]byte
}

type ResumeSession struct {
	Driver            DriverName
	Mode              ResumeRuntimeMode
	ProviderSession   string
	Channel           *bool
	State             *ResumeDriverState
	StaleAtMs         *uint64
	PendingAtMs       *uint64
	HasMatchingPreset bool
}

// ResumeLaunchPreset is the validated, read-only preset projection.
type ResumeLaunchPreset struct {
	Profile    string // isolated provider profile, "" for none
	Executable string
	Model      *string
	Effort     *string
	Env        map[string]string
	Associated bool
}

type ResumeSnapshot struct {
	Identity        Identity
	PriorBinding    *Binding
	PreferredDriver *DriverName
	// PreferredChannel is the preferred driver's saved nullable channel,
	// independent of whether a selected session has been learned.
	PreferredChannel *bool
	Selected         *ResumeSession
	LaunchPreset     *ResumeLaunchPreset
	ReplayPreset     *ResumeLaunchPreset
	ResumeModel      *string
	Fence            ResumeFence
}

// ReportedIn tells whether the agent that runs in this binding has reported its
// conversation itself. A start with a known conversation records that one
// beforehand, and keeps it pending until the agent has reported.
func (s ResumeSnapshot) ReportedIn(id BindingID) bool {
	b := s.PriorBinding
	return b != nil && b.ID == id && b.Session.RuntimeState == "running" && b.Session.ProviderSessionID != nil &&
		s.Selected != nil && s.Selected.PendingAtMs == nil && s.Selected.ProviderSession == *b.Session.ProviderSessionID
}

// SameConversation reports whether a start that was checked with s can go on
// with now: the same conversation and the same choices for its start, and no
// other start of it has begun. Only what the agent did last can differ, as its
// hooks still write that when it has just ended. As for the fence, the launch
// preset is no part of it. The binding is the caller's.
func (s ResumeSnapshot) SameConversation(now ResumeSnapshot) bool {
	if s.Selected != nil && now.Selected != nil {
		before, after := *s.Selected, *now.Selected
		if after.PendingAtMs != nil && !reflect.DeepEqual(before.PendingAtMs, after.PendingAtMs) {
			return false
		}
		for _, session := range []*ResumeSession{&before, &after} {
			session.State, session.StaleAtMs, session.PendingAtMs, session.HasMatchingPreset = nil, nil, nil, false
		}
		s.Selected, now.Selected = &before, &after
	}
	for _, member := range []*ResumeSnapshot{&s, &now} {
		member.PriorBinding, member.LaunchPreset, member.ReplayPreset, member.Fence = nil, nil, nil, ResumeFence{}
	}
	return reflect.DeepEqual(s, now)
}

// PurgedResumeSession identifies the forgotten session for one diagnostic.
type PurgedResumeSession struct {
	IdentityID IdentityID
	Name       Name
	Driver     DriverName
}

// ResumePlan is the CLI's resolved policy for one exact resume.
// Nil Channel uses legacy admission. False selects plain delivery and true requires a channel.
type ResumePlan struct {
	Channel *bool
}

// ResumeExpectation pins the selected session after binding activation.
type ResumeExpectation struct {
	IdentityID      IdentityID
	Driver          DriverName
	ProviderSession string
	Fence           ResumeFence
	PendingAtMs     *uint64
	// AdmissionFence is minted by BeginResumeLaunch for driver reselection.
	// It travels with the intent and is never stored in the database.
	AdmissionFence *ResumeFence
	ResumePlan
}

// RuntimeDisplay is stored session evidence. Callers establish live presence separately.
type RuntimeDisplay struct {
	Driver        DriverName
	Mode          ResumeRuntimeMode
	Session       string
	StartingModel *string
	StaleAtMs     *uint64
	ObservedModel *RuntimeObservedModel
	Usage         *RuntimeUsage
	Consumption   *ConsumptionReading
	Activity      *RuntimeActivity
}

// SessionLearningDisplay is a stored diagnostic for the newest launch.
// It provides no evidence of process liveness, session ownership or delivery.
type SessionLearningDisplay struct {
	Driver       DriverName
	Status       string
	Step, Reason string
	Detail       *string
}

type RuntimeObservedModel struct {
	Model        string
	ObservedAtMs uint64
}

type RuntimeUsage struct {
	Tokens       uint64
	WindowTokens *uint64
	ObservedAtMs uint64
}

type RuntimeActivity struct {
	Session                 string
	Runtime                 ProcessIncarnation
	Phase                   DigestPhase
	Turn                    *string
	SinceMs, LastActivityMs uint64
}
