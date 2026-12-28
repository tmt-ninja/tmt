package ports

import "github.com/tmt-ninja/tmt/go/internal/core"

// IdentityRepo reads current and historical identities. Insert and Promote take the explicit
// write time. The timestamps on the returned Identity reflect stored values.
type IdentityRepo interface {
	core.IdentityReader
	// FindHistoricalIdentity looks up the exact UUID, including retired rows.
	FindHistoricalIdentity(id core.IdentityID) (identity *core.Identity, retired bool, err error)
	List() ([]core.Identity, error)
	Insert(identity core.Identity, nowMs uint64) error
	Promote(id core.IdentityID, nowMs uint64) error
	Rename(expected core.Identity, next core.ValidatedName, nowMs uint64) (*core.Identity, error)
	Retire(expected core.Identity, expectedBinding *core.Binding, removeContent bool, nowMs uint64) (bool, error)
	ReadMetadata(core.IdentityID) (map[string]string, error)
	ListMatchingMetadata([]core.MetadataFilter) ([]core.Identity, error)
	ApplyMetadata(core.IdentityID, []core.MetadataChange) (core.MetadataApplyResult, error)
	ReadStatus(core.IdentityID) (*core.IdentityStatus, error)
	PutStatus(core.IdentityID, core.IdentityStatus) error
	RemoveStatus(core.IdentityID) (bool, error)
	IsRetired(core.IdentityID) (bool, error)
}

// BindingRepo reads recorded bindings. Presence requires separate evidence.
type BindingRepo interface {
	FindByIdentity(core.IdentityID) (*core.Binding, error)
	FindByEndpoint(core.EndpointKey) (*core.Binding, error)
	// ListByPane reads active bindings for one host and pane across servers.
	ListByPane(host, paneID string) ([]core.Binding, error)
	// BindingExists includes durable owners and targets of pending reservations.
	BindingExists(core.BindingID) (bool, error)
	List() ([]core.Binding, error)

	// ReadResume captures saved coordinates for the exact active UUID.
	ReadResume(core.IdentityID) (*core.ResumeSnapshot, error)
	// MayHaveEndedTurn reports whether an agent of the identity ended a turn
	// from sinceMs on, or did so too long ago for Core to have kept it.
	MayHaveEndedTurn(id core.IdentityID, sinceMs, nowMs uint64) (bool, error)
	// ReadBoundResumeBySession returns the sole current bound session in this read snapshot.
	ReadBoundResumeBySession(driver core.DriverName, session string) (*core.ResumeSnapshot, error)
	// ReadResumeDriver projects the explicit driver choice without selecting it.
	ReadResumeDriver(core.IdentityID, core.DriverName) (*core.ResumeSnapshot, error)
	// ActivateResumeDriver selects the same choice after the verified bind or move.
	ActivateResumeDriver(core.ResumeSnapshot, core.Binding, core.DriverName) (*core.ResumeSnapshot, error)
	// ReadRuntimeDisplay shares the read snapshot with identity and binding selection.
	ReadRuntimeDisplay(core.IdentityID) (*core.RuntimeDisplay, error)
	// ReadPreferredDriver observes only the exact active identity's preference.
	ReadPreferredDriver(core.IdentityID) (*core.DriverName, error)
	// ReadSessionLearning observes only the newest unexpired launch's diagnostic.
	ReadSessionLearning(bindingID core.BindingID, nowMs uint64) (*core.SessionLearningDisplay, error)
	// VerifyResume belongs to the same write transaction as the binding change.
	VerifyResume(expected core.ResumeSnapshot) error
	// ReconcileResume runs after attachment preflight in a write transaction.
	// A nil expected snapshot represents an explicit valid name with no identity.
	ReconcileResume(expected *core.ResumeSnapshot) (*core.ResumeSnapshot, []core.PurgedResumeSession, error)
	ForgetResume(expected core.Identity) (*core.DriverName, error)
	ForgetResumeLaunch(expected core.Identity) error
	// RecordLaunchPreset is native run.rs:756-813 after a spawn: it remembers
	// a valid captured launch preset (launch_preset::remember), or, with clear
	// and no valid preset, forgets the launch preset (launch_preset::clear).
	// remembered reports which branch ran.
	RecordLaunchPreset(identity core.IdentityID, preset *LaunchPresetCapture, clear bool) (bool, error)
	// AssociateAdmittedLaunchPreset is native run.rs
	// associate_remembered_preset after the foreground admission: while this
	// owner still holds the exact binding, its launch preset is tied to the
	// session the admission committed, or with no admission the one the
	// binding committed (a start hook can race the admission).
	AssociateAdmittedLaunchPreset(expected core.Binding, owner core.ProcessIncarnation, admitted *core.Binding) error
	// RetainLaunchPreset is native launch_preset::retain at a handoff
	// (run.rs:473-484): the remembered session's matching preset is kept under
	// its driver's key.
	RetainLaunchPreset(identity core.IdentityID) error
	// ChangeLaunchPreset gives the remembered session's own launch preset
	// another model or effort; nil keeps one. False when it has no preset.
	ChangeLaunchPreset(identity core.IdentityID, model, effort *string) (bool, error)
	// ReadStartOptions reads what is known of the options that a person gave to
	// this tool when the member was started.
	ReadStartOptions(identity core.IdentityID, driver core.DriverName) (core.StartOptionsRecord, error)
	// RecordStartOptions replaces them and ends an agreement; it refuses what
	// does not fit.
	RecordStartOptions(identity core.IdentityID, driver core.DriverName, options core.StartOptions) error
	// AgreeStartOptions remembers that a person agreed to a start without the
	// options that missing names.
	AgreeStartOptions(identity core.IdentityID, driver core.DriverName, missing string) error

	FindReservationByIdentity(core.IdentityID) (*core.BindingReservation, error)
	FindReservationByEndpoint(core.EndpointKey) (*core.BindingReservation, error)
	Reserve(reservation core.BindingReservation, expectedBinding *core.Binding) (bool, error)
	// Activate is called after the caller publishes and re-observes the target marker.
	Activate(reservation core.BindingReservation, expectedBinding *core.Binding, nowMs uint64) (*core.Binding, error)
	ReleaseReservation(expected core.BindingReservation) (bool, error)
	Touch(expected core.Binding, nowMs uint64) (bool, error)
	// Detach removes the binding and remembers its agent process and session.
	Detach(expected core.Binding, observedAtMs uint64) (bool, error)
	// FindDetachedAgent answers the recorded process of a session whose
	// binding was removed. It is no evidence that the process still runs.
	FindDetachedAgent(id core.IdentityID, session string) (*core.ProcessIncarnation, error)
	ObserveDigestPrompt(DigestPromptObservation) (bool, error)
	CreateLaunchIntent(LaunchIntent) (bool, error)
	BeginResumeLaunch(LaunchIntent) (*LaunchIntent, error)
	SettleResumeLaunch(ResumeLaunchExit) (markedStale bool, err error)
	AdmitLaunch(LaunchAdmission) (*core.Binding, error)
	// AdmitPlainLaunch records a launch no driver claims; it returns the
	// admitted binding, or nil without a write when the binding or its
	// session changed since Expected was read.
	AdmitPlainLaunch(PlainAdmission) (*core.Binding, error)
	EndLaunch(LaunchEnd) (bool, error)
	// CanClosePane checks the exact ended binding and outstanding launches in
	// a read snapshot. Release the transaction before the verified host close.
	CanClosePane(expected core.Binding, observedAtMs uint64) (bool, error)
	// FindStartingLaunch answers the launcher of a start in this binding that
	// has not recorded its agent yet.
	FindStartingLaunch(bindingID core.BindingID, nowMs uint64) (*core.ProcessIncarnation, error)
	ObserveLaunchActivity(LaunchActivityObservation) (bool, error)
	// OweStartText marks, in the write that admits a start, that the session
	// observed on this process has not received its identity text. A start only
	// staged for a launch changes nothing; that launch's admission owes its text.
	OweStartText(core.BindingID, core.ProcessIncarnation) error
	ObserveClaudeLifecycle(ClaudeLifecycleObservation) (bool, error)
	// RecoverRuntime commits a proved replacement only while the prior
	// identity, binding and preferred driver still match.
	RecoverRuntime(identity core.Identity, expected core.Binding, driver core.DriverName, replacement core.ProcessIncarnation, observedAtMs uint64) (*core.Binding, error)
	// RecordRuntimeLost settles a conclusively gone runtime under the exact
	// identity and binding fence, preserving the recorded session key and owner.
	RecordRuntimeLost(identity core.Identity, expected core.Binding, observedAtMs uint64) (*core.Binding, error)
	ObserveIndependentClaudeStart(IndependentClaudeStart) (bool, error)
	ObserveIndependentCodexLifecycle(IndependentCodexLifecycle) (bool, error)
	// CommitIndependentSession is native commit_session for an ownerless
	// independent start: the proposed state, then launched and remember.
	CommitIndependentSession(IndependentSessionCommit) (bool, error)
	// FenceUnconfirmedRuntime is native can_admit's Unknown fence: on the
	// exact row with the same recorded process and launch owner, a running
	// state becomes unknown. It returns the current row, or nil if changed.
	FenceUnconfirmedRuntime(expected core.Binding) (*core.Binding, error)
	ReadCaptureSelectionFingerprint(core.BindingID) (string, error)
	ObserveCodexHook(CodexHookObservation) (bool, error)
	ReadAgyHookTarget(core.EndpointKey) (*AgyHookTarget, error)
	ReadRememberedStart(harness core.DriverName, session string) (*core.ResumeSnapshot, error)
	ObserveAgyStartup(AgyStartupObservation) (bool, error)
	ContinueAgySession(AgySessionContinuation) (bool, error)
	ContinueClaudeSession(OwnedSessionContinuation) (bool, error)
	ContinueCodexSession(OwnedSessionContinuation) (bool, error)
	// LearnVerifiedSession records the verified main provider’s current session under a binding and preferences fence.
	LearnVerifiedSession(InitialSessionAdoption) (bool, error)
	// AdoptInitialSession commits an independently proved provider's first
	// session while the binding and all saved preferences still match.
	AdoptInitialSession(InitialSessionAdoption) (bool, error)
	RecordAgyStartRefusal(AgyStartRefusalObservation) (bool, error)
	ObserveAgyPreInvocation(AgyPreInvocationObservation) (bool, error)
	ObserveAgyToolActivity(AgyToolActivityObservation) (waitingSince *uint64, observed bool, err error)
	// ObserveClaudeActivity commits a main-session approval prompt or tool
	// finish and returns the waiting period an approval prompt shows in.
	// observed says the event was verified against the current session,
	// whether or not it changed the activity: native names the bound
	// server for exactly those (provider_hook_command.rs :2781-2784).
	ObserveClaudeActivity(ClaudeActivityObservation) (waitingSince *uint64, observed bool, err error)
	ReadPiHookTarget(core.EndpointKey) (*PiHookTarget, error)
	ObservePiHook(PiHookObservation) (bool, error)
	ObservePiActivity(PiActivityObservation) (bool, error)
	ObservePiPrompt(PiPromptObservation) (bool, error)
}

// DigestPromptObservation is an exact prompt observed by an admitted provider hook.
type DigestPromptObservation struct {
	Expected        core.Binding
	Owner, Runtime  core.ProcessIncarnation
	ProviderSession string
	ObservedAtMs    uint64
	Prompt          *string // Prompt input, when supplied.
	KeepOwner       *core.IdentityID
	// Usage is the reading taken before this write, recorded in it. Nil
	// records none. An invalid one fails the whole observation.
	Usage *core.PromptUsageSample
}

// InitialSessionAdoption carries an exact independent main-process proof
// and the binding and preference fence read before the provider prompt.
type InitialSessionAdoption struct {
	Expected        core.Binding
	Fence           core.ResumeFence
	Runtime         core.ProcessIncarnation
	Driver          core.DriverName
	ProviderSession string
	ObservedAtMs    uint64
}

// IndependentClaudeStart carries verified same-key startup evidence and
// the binding and preference fence read before committing it.
type IndependentClaudeStart struct {
	Expected        core.Binding
	Fence           core.ResumeFence
	Runtime         core.ProcessIncarnation
	ProviderSession string
	Model           *string
	ObservedAtMs    uint64
}

// IndependentSessionCommit is native provider_hook_command.rs
// commit_session (:2360-2430) with no launch and fenced preferences: Next
// replaces Expected's session state exactly, and the started driver
// session is remembered in Mode. With Refusal set it is instead native
// record_start_refusal (:2150-2190): a diagnostic-only refusal under the
// same fence, and Next is ignored.
type IndependentSessionCommit struct {
	Expected        core.Binding
	Fence           core.ResumeFence
	Next            core.BindingSessionState
	Driver          core.DriverName
	Mode            core.ResumeRuntimeMode
	ProviderSession string
	// Model is the model the start reported, kept in the driver state.
	Model        *string
	Refusal      *StartRefusalReason
	ObservedAtMs uint64
}

type IndependentCodexLifecycle struct {
	Expected        core.Binding
	Fence           core.ResumeFence
	Runtime         core.ProcessIncarnation
	ProviderSession string
	Transition      core.LaunchTransition
	Model           *string
	ObservedAtMs    uint64
}

// ClaudeLifecycleObservation is native commit_session for a Claude lifecycle
// proposal: Next replaces Expected's session columns only while the whole
// binding is still Expected.
type ClaudeLifecycleObservation struct {
	Expected     core.Binding
	Next         core.BindingSessionState
	ObservedAtMs uint64
}

// LaunchActivityObservation contains startup evidence verified outside SQLite.
type LaunchActivityObservation struct {
	Expected        core.Binding
	Owner           core.ProcessIncarnation
	Runtime         core.ProcessIncarnation
	ProviderSession string
	Transition      core.LaunchTransition
	InitialIdle     bool
	ObservedAtMs    uint64
	// Model is the start payload's reported model, unvalidated. Like native
	// driver_state::after_start, a valid one becomes the remembered and the
	// observed model; otherwise the previous model stays.
	Model *string
	// ContextTokens is a resumed start's reported context usage, if any.
	ContextTokens *uint64
}

// CodexHookObservation carries external proof of the exact launch owner and
// runtime. A shared observation carries the admitted foreground incarnation,
// after the caller verifies the private channel lease and exact thread.
// TurnStarted requires Turn. CaptureStore owns terminal turn events.
// A false observation leaves storage unchanged; errors retain their cause.
type CodexHookObservation struct {
	// RunnerInput is the first userMessage item of an already observed turn.
	RunnerInput          bool
	Expected             core.Binding
	Owner, Runtime       core.ProcessIncarnation
	Session, Turn, Model string
	Kind                 core.CodexHookKind
	Mode                 core.ResumeRuntimeMode
	ObservedAtMs         uint64
	Prompt               *string
	KeepOwner            *core.IdentityID
	// Usage is read on a turn start only, as DigestPromptObservation's.
	Usage *core.PromptUsageSample
}

// AgyHookTarget freezes the full binding and current and retained preferences
// before the caller verifies the independent tmux provider process.
type AgyHookTarget struct {
	Binding                     core.Binding
	PreferencesFingerprint      string
	CaptureSelectionFingerprint string
}

// AgyStartupObservation carries a proved Antigravity session start.
// Owner is present only for a verified managed launch.
// FirstPreInvocation can name an already-admitted sessionless owned runtime
// or resume the exact current remembered Antigravity session on an unowned binding.
// InitialAdoption learns an independent session from a prompt or a
// non-interrupted Stop, without a launch model.
type AgyStartupObservation struct {
	Target             AgyHookTarget
	Owner              *core.ProcessIncarnation
	Runtime            core.ProcessIncarnation
	Session            string
	Model              *string
	ObservedAtMs       uint64
	FirstPreInvocation bool
	InitialAdoption    bool
	// IncumbentEvidence applies only to Target.Binding.Session.Runtime.
	IncumbentEvidence RuntimeIncumbentEvidence
}

// AgySessionContinuation carries the exact managed child and launch owner
// proved by a callback on the active endpoint.
type AgySessionContinuation struct {
	Target         AgyHookTarget
	Owner, Runtime core.ProcessIncarnation
	Session        string
	ObservedAtMs   uint64
}

// OwnedSessionContinuation binds a proved same-runtime continuation to the frozen
// binding and current and retained preferences from ReadResume.
type OwnedSessionContinuation struct {
	Expected         core.Binding
	PreferencesFence core.ResumeFence
	Owner, Runtime   core.ProcessIncarnation
	Session          string
	ObservedAtMs     uint64
}

// StartRefusalReason is native StartRefusalReason: the bounded diagnostic a
// refused provider start records on its binding.
type StartRefusalReason string

const (
	StartRefusalDriverMismatch    StartRefusalReason = "driver_mismatch"
	StartRefusalSharedRuntime     StartRefusalReason = "shared_runtime"
	StartRefusalPaneProcess       StartRefusalReason = "pane_process"
	StartRefusalPreviousUnknown   StartRefusalReason = "previous_session_unknown"
	StartRefusalPreviousLive      StartRefusalReason = "previous_session_live"
	StartRefusalProcessUnverified StartRefusalReason = "private_process_unverified"
	StartRefusalAdmissionRefused  StartRefusalReason = "admission_refused"
)

func (r StartRefusalReason) Valid() bool {
	switch r {
	case StartRefusalDriverMismatch, StartRefusalSharedRuntime, StartRefusalPaneProcess, StartRefusalPreviousUnknown,
		StartRefusalPreviousLive, StartRefusalProcessUnverified, StartRefusalAdmissionRefused:
		return true
	default:
		return false
	}
}

// AgyStartRefusalObservation records diagnostics for an exact verified binding.
// It supplies no process admission authority.
type AgyStartRefusalObservation struct {
	Target       AgyHookTarget
	Session      string
	Reason       StartRefusalReason
	ObservedAtMs uint64
}

// AgyPreInvocationObservation carries a verified turn boundary. Owner is
// present only for the exact admitted managed owner, runtime and session.
// True covers an exact no-op as well as a committed activity transition.
type AgyPreInvocationObservation struct {
	Owner        *core.ProcessIncarnation
	Target       AgyHookTarget
	Runtime      core.ProcessIncarnation
	Session      string
	Invocation   uint64
	Model        *string
	Prompt       *string
	KeepOwner    *core.IdentityID
	ObservedAtMs uint64
}

type ClaudeActivityKind string

const (
	ClaudeApprovalPrompt ClaudeActivityKind = "approvalPrompt"
	ClaudeToolFinished   ClaudeActivityKind = "toolFinished"
	ClaudeIdlePrompt     ClaudeActivityKind = "idlePrompt"
)

// ClaudeActivityObservation is a verified main-session Claude activity
// event that is neither a turn start nor a turn end (native hook_protocol.rs
// :152-175): a form or permission prompt the session now waits on, or a
// finished tool or an idle notification with a verified empty input line.
// A zero Owner is an independent caller, as in
// DigestPromptObservation. Claude names no turn and no model for them.
type ClaudeActivityObservation struct {
	Expected        core.Binding
	Owner, Runtime  core.ProcessIncarnation
	ProviderSession string
	Kind            ClaudeActivityKind
	ObservedAtMs    uint64
}

type AgyToolActivityKind string

const (
	AgyApprovalPrompt AgyToolActivityKind = "approvalPrompt"
	AgyToolFinished   AgyToolActivityKind = "toolFinished"
)

// AgyToolActivityObservation carries exact tool activity evidence. Owner is
// present only for the exact current managed launch.
// Only a current approval prompt can return a waiting-period timestamp.
type AgyToolActivityObservation struct {
	Owner        *core.ProcessIncarnation
	Target       AgyHookTarget
	Runtime      core.ProcessIncarnation
	Session      string
	Kind         AgyToolActivityKind
	Model        *string
	ObservedAtMs uint64
}

// PiHookTarget captures the binding and its current and retained preferences
// in one read, before the adapter verifies the independent Pi process.
type PiHookTarget struct {
	Binding                     core.Binding
	PreferencesFingerprint      string
	CaptureSelectionFingerprint string
}

// RuntimeIncumbentEvidence classifies the exact recorded runtime before replacement.
type RuntimeIncumbentEvidence string

const (
	RuntimeIncumbentUnproved RuntimeIncumbentEvidence = ""
	RuntimeIncumbentGone     RuntimeIncumbentEvidence = "gone"
	RuntimeIncumbentAlive    RuntimeIncumbentEvidence = "alive"
)

func (e RuntimeIncumbentEvidence) Valid() bool {
	return e == RuntimeIncumbentUnproved || e == RuntimeIncumbentGone || e == RuntimeIncumbentAlive
}

type PiIncumbentEvidence = RuntimeIncumbentEvidence

const (
	PiIncumbentUnproved = RuntimeIncumbentUnproved
	PiIncumbentGone     = RuntimeIncumbentGone
	PiIncumbentAlive    = RuntimeIncumbentAlive
)

// PiHookObservation carries verified external process evidence. A nil Owner
// describes an independent callback. Before admission, Owner names the exact proved
// launcher of an unexpired Pi intent. Starts recheck the original preference fence.
type PiHookObservation struct {
	Expected               core.Binding
	PreferencesFingerprint string
	Owner                  *core.ProcessIncarnation
	Runtime                core.ProcessIncarnation
	Session, Model         string
	Kind                   core.PiHookKind
	StartupReady           bool
	// StartupInput is verified evidence from the exact managed launch scope.
	StartupInput bool
	// IncumbentEvidence applies to Expected.Session.Runtime, with zero meaning unproved.
	IncumbentEvidence PiIncumbentEvidence
	ObservedAtMs      uint64
}

// PiActivityKind describes a decoded Pi UI prompt lifecycle event.
type PiActivityKind string

const (
	PiActivityInputPrompt  PiActivityKind = "input-prompt"
	PiActivityToolFinished PiActivityKind = "tool-finished"
	PiActivityTurnEnded    PiActivityKind = "turn-ended"
)

func (k PiActivityKind) Valid() bool {
	return k == PiActivityInputPrompt || k == PiActivityToolFinished || k == PiActivityTurnEnded
}

// PiActivityObservation carries exact verified process evidence for an admitted Pi session.
type PiActivityObservation struct {
	Expected               core.Binding
	PreferencesFingerprint string
	Owner                  *core.ProcessIncarnation
	Runtime                core.ProcessIncarnation
	Session, Model         string
	Kind                   PiActivityKind
	InitialPrompt          bool
	ObservedAtMs           uint64
}

// PiPromptObservation is the verified before-agent event. A nil Prompt starts
// a turn and capture batch without correlating any input.
type PiPromptObservation struct {
	Expected               core.Binding
	PreferencesFingerprint string
	Owner                  *core.ProcessIncarnation
	Runtime                core.ProcessIncarnation
	Session, Model         string
	ObservedAtMs           uint64
	Prompt                 *string
	KeepOwner              *core.IdentityID
}

type RequestRepo interface {
	FindByID(core.RequestID) (*core.RequestAttempt, error)
	FindByAttemptID(core.AttemptID) (*core.RequestAttempt, error)
	Insert(attempt core.RequestAttempt, prompt string) error
	UpdateState(core.AttemptTransition) (bool, error)
	ReleaseWait(id core.AttemptID, nowMs uint64) error
}

type ResponseRepo interface {
	FindByRequest(core.RequestID) (*core.FinalResponse, error)
	Insert(core.FinalResponse) error
}

// LaunchIntent fences one existing binding and the invocation that may launch
// its next foreground runtime. Creating it does not establish runtime state.
type LaunchIntent struct {
	Expected    core.Binding
	Owner       core.ProcessIncarnation
	Driver      core.DriverName
	CreatedAtMs uint64
	ExpiresAtMs uint64
	Resume      *core.ResumeExpectation
}

// ResumeLaunchExit carries an exact foreground incarnation reaped by the caller.
type ResumeLaunchExit struct {
	Intent         LaunchIntent
	Runtime        core.ProcessIncarnation
	ExitStatus     uint32
	HooksInstalled bool
	ObservedAtMs   uint64
	// BeforeAdmission requires the owned foreground incarnation proved before Wait.
	BeforeAdmission bool
	// Channel is the resume's explicit --channel/--no-channel choice, nil when
	// flagless; an exit before admission records it like native admission.rs:295.
	Channel *bool
}

// LaunchAdmission supplies live foreground runtime evidence obtained outside
// the write transaction for the exact intent.
type LaunchAdmission struct {
	Intent       LaunchIntent
	Runtime      core.ProcessIncarnation
	ObservedAtMs uint64
	// LeaseSession is the verified Codex lease thread. Empty means no lease evidence.
	LeaseSession string
	// Channel changes the selected preference when present. Nil preserves it.
	// Fresh Claude true requires verified foreground enrollment rather than a lease session.
	Channel *bool
	// Observed is the exact owned child's one observation before Wait (native
	// admit_foreground's ProcessObservation): Live admits it running; Exited
	// records client_exit (Ended); Stopped records record_stopped_launch
	// (Unknown, key and owner kept). Neither publishes delivery readiness.
	Observed LaunchObserved
}

// LaunchObserved is the state native admission observed the owned child in.
// The zero value is Live.
type LaunchObserved uint8

const (
	LaunchLive LaunchObserved = iota
	LaunchExited
	LaunchStopped
)

// PlainOutcome is what the exact child of a launch no driver claims was
// observed doing at admission. The zero value is invalid and refused.
type PlainOutcome uint8

const (
	// PlainRunning is native BindingSessionState::admit_launched.
	PlainRunning PlainOutcome = iota + 1
	// PlainExited is native RuntimeLifecycle::client_exit, which is
	// record_launched_exit for a launch without a driver (NoLifecycle).
	PlainExited
	// PlainStopped is native BindingSessionState::record_stopped_launch.
	PlainStopped
)

// PlainAdmission is native admission.rs admit_foreground for a launch no
// driver claims, so no launch observation exists: admit_launched,
// client_exit or record_stopped_launch on the exact child, then
// plain_program, as a compare-and-set on the session as read.
type PlainAdmission struct {
	// Expected is the binding, session included, as read before the spawn.
	Expected core.Binding
	// Owner is the launching process; Runtime is its exact spawned child.
	Owner, Runtime core.ProcessIncarnation
	// PlainProgram is native session::plain_program_name of the executable,
	// nil when a driver descriptor names it (a basic driver).
	PlainProgram *string
	Outcome      PlainOutcome
	ObservedAtMs uint64
}

// LaunchEnd carries verified exit evidence for one admitted foreground
// runtime. Storage rechecks the full binding and both process incarnations.
type LaunchEnd struct {
	Expected       core.Binding
	Owner, Runtime core.ProcessIncarnation
	ObservedAtMs   uint64
}

// LaunchPresetCapture is native runtime/launch_preset.rs LaunchPreset as a
// launch records it: the launcher, its driver-parsed model and effort, the
// allowlisted environment values, and the binding and owner that launched it.
// Storage associates it with a session only through that exact owner.
type LaunchPresetCapture struct {
	Executable    string
	Profile       string // isolated provider profile, "" for none
	Model, Effort *string
	Env           map[string]string
	Binding       core.BindingID
	Owner         core.ProcessIncarnation
}
