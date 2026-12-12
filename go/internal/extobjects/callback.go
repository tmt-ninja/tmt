package extobjects

// Checkpoint is where in the lifetime of one request the extension is asked.
type Checkpoint uint8

const (
	// CheckpointAcquire is before work starts.
	CheckpointAcquire Checkpoint = iota + 1
	// CheckpointEffect is before a durable change; only mutating methods have one.
	CheckpointEffect
	// CheckpointDisclose is before a result leaves; the frame names the exact
	// class about to be disclosed.
	CheckpointDisclose
)

var checkpointNames = [...]string{"", "acquire", "effect", "disclose"}

// Context is the connection the request actually arrived on, as the service
// established it: an owner session, a mounted origin, or (the zero value) the
// local extension. An owner session names the owner device and grant revision
// for the extension's own decision; it grants no authority.
type Context struct {
	Kind          ContextKind
	OriginID      Uuid4
	DeviceID      Uuid4  // owner session only
	GrantRevision uint64 // owner session only: positive, at most 2^53-1
}

// ContextKind selects a Context.
type ContextKind uint8

const (
	ContextLocalExtension ContextKind = iota
	ContextOwnerSession
	ContextMounted
)

// Admit asks the extension to decide at one boundary of one operation.
type Admit struct {
	Generation Uuid4
	CallbackID Counter
	RequestID  Counter
	Boundary   Checkpoint
	Context    Context
	Operation  Operation
}

// Operation is the operation under decision. Disclosure is present exactly at
// the disclose boundary.
type Operation struct {
	Input      AdmitInput
	Disclosure Disclosure
}

// Disclosure is the exact class of result about to be disclosed, without its
// content: DisclosedRemoved, DisclosedUsage, DisclosedListed, DisclosedConfig,
// DisclosedStatus, DisclosedProgress, DisclosedReceipt, DisclosedTerminal,
// DisclosedMintedRead or DisclosedBytes.
type Disclosure interface {
	answer() answer
	checkDisclosure(Method) error
}

type DisclosedRemoved struct{}
type DisclosedUsage struct{ Usage Usage }

// DisclosedListed is a listing of Count entries.
type DisclosedListed struct{ Count uint32 }
type DisclosedConfig struct{ Local bool }

// DisclosedStatus is a pending answer to begin or status; the expiry only to
// status.
type DisclosedStatus struct {
	NextIndex   uint32
	Received    uint64
	ExpiresAtMs *uint64
}
type DisclosedProgress struct {
	NextIndex uint32
	Received  uint64
}
type DisclosedReceipt struct {
	OpaqueKey     Bytes32
	PayloadSHA256 Sha256Hex
	PayloadBytes  uint64
}
type DisclosedTerminal struct{ State State }
type DisclosedMintedRead struct{}

// DisclosedBytes counts the bytes of a read: at most ChunkBytes, zero for an
// empty read.
type DisclosedBytes struct {
	Offset uint64
	Length uint32
}

func (DisclosedRemoved) answer() answer                  { return answer{kind: answerRemoved} }
func (DisclosedUsage) answer() answer                    { return answer{kind: answerUsage} }
func (DisclosedListed) answer() answer                   { return answer{kind: answerListed} }
func (DisclosedConfig) answer() answer                   { return answer{kind: answerConfig} }
func (DisclosedStatus) answer() answer                   { return answer{kind: answerPending} }
func (DisclosedProgress) answer() answer                 { return answer{kind: answerProgress} }
func (DisclosedReceipt) answer() answer                  { return answer{kind: answerCommitted} }
func (d DisclosedTerminal) answer() answer               { return answer{kind: answerState, state: d.State} }
func (DisclosedMintedRead) answer() answer               { return answer{kind: answerMintedRead} }
func (DisclosedBytes) answer() answer                    { return answer{kind: answerRead} }
func (DisclosedRemoved) checkDisclosure(Method) error    { return nil }
func (DisclosedConfig) checkDisclosure(Method) error     { return nil }
func (DisclosedTerminal) checkDisclosure(Method) error   { return nil }
func (DisclosedMintedRead) checkDisclosure(Method) error { return nil }
func (d DisclosedUsage) checkDisclosure(Method) error {
	return require(d.Usage.ChargedBytes <= MaxSafeInteger)
}
func (d DisclosedListed) checkDisclosure(Method) error { return require(d.Count <= ListEntries) }
func (d DisclosedStatus) checkDisclosure(m Method) error {
	return require(d.Received <= PayloadBytes &&
		(d.ExpiresAtMs == nil || m == MethodStatus && *d.ExpiresAtMs <= MaxSafeInteger))
}
func (d DisclosedProgress) checkDisclosure(Method) error { return require(d.Received <= PayloadBytes) }
func (d DisclosedReceipt) checkDisclosure(Method) error {
	return require(d.PayloadBytes <= PayloadBytes)
}
func (d DisclosedBytes) checkDisclosure(Method) error {
	return require(d.Offset <= PayloadBytes && d.Length <= ChunkBytes)
}

func (a *Admit) check() error {
	if a.CallbackID == 0 || a.RequestID == 0 || a.Boundary < CheckpointAcquire || a.Boundary > CheckpointDisclose || a.Context.Kind > ContextMounted {
		return ErrValue
	}
	if t, ok := a.Operation.Disclosure.(DisclosedTerminal); ok && !t.State.valid() {
		return ErrValue
	}
	if a.Context.Kind == ContextOwnerSession {
		if err := require(a.Context.GrantRevision >= 1 && a.Context.GrantRevision <= MaxSafeInteger); err != nil {
			return err
		}
	}
	input := a.Operation.Input
	if input == nil {
		return ErrShape
	}
	if err := input.checkAdmit(); err != nil {
		return err
	}
	method := input.Method()
	if err := require(a.Boundary != CheckpointEffect || method.Mutates()); err != nil {
		return err
	}
	disclosure := a.Operation.Disclosure
	switch {
	case a.Boundary == CheckpointDisclose && disclosure != nil:
		if err := require(disclosure.answer().allowedFor(method)); err != nil {
			return err
		}
		return disclosure.checkDisclosure(method)
	case a.Boundary == CheckpointDisclose || disclosure != nil:
		return ErrValue
	}
	return nil
}

// Admission is the extension's answer to one Admit. The three decisions are
// the whole vocabulary: no permit, principal, role, target or scope.
type Admission struct {
	Generation Uuid4
	CallbackID Counter
	RequestID  Counter
	Decision   Decision
}

// Decision is the extension's answer.
type Decision uint8

const (
	DecisionAllow Decision = iota + 1
	DecisionDeny
	// DecisionUnavailable: the extension could not decide; neither permission
	// nor a statement that no effect happened.
	DecisionUnavailable
)

var decisionNames = [...]string{"", "allow", "deny", "unavailable"}

func (a *Admission) check() error {
	return require(a.CallbackID != 0 && a.RequestID != 0 && a.Decision >= DecisionAllow && a.Decision <= DecisionUnavailable)
}

// OriginState announces a change in the life of one origin.
type OriginState struct {
	Generation Uuid4
	OriginID   Uuid4
	Phase      OriginPhase
}

// OriginPhase is an origin's lifecycle step.
type OriginPhase uint8

const (
	OriginEstablished OriginPhase = iota + 1
	OriginClosed
)

func (o *OriginState) check() error {
	return require(o.Phase == OriginEstablished || o.Phase == OriginClosed)
}
