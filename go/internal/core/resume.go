package core

// ResumeRuntimeMode is a stored provider-owned mode identifier.
type ResumeRuntimeMode string

const (
	ResumeRuntimeEmbedded ResumeRuntimeMode = "embedded"
	ResumeRuntimeShared   ResumeRuntimeMode = "shared"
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
	Selected        *ResumeSession
	LaunchPreset    *ResumeLaunchPreset
	ReplayPreset    *ResumeLaunchPreset
	ResumeModel     *string
	Fence           ResumeFence
}

// PurgedResumeSession identifies the forgotten session for one diagnostic.
type PurgedResumeSession struct {
	IdentityID IdentityID
	Name       Name
	Driver     DriverName
}

// ResumeExpectation pins the selected session after binding activation.
type ResumeExpectation struct {
	IdentityID      IdentityID
	Driver          DriverName
	ProviderSession string
	Fence           ResumeFence
	PendingAtMs     *uint64
	Retry           bool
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
