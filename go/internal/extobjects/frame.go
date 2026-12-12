package extobjects

import (
	"bytes"
	"encoding/binary"
)

// ListEntries is the most entries one objects.list answer may carry.
const ListEntries = 256

// Frame is one decoded frame body: *Request, *ResultFrame, *Admit, *Admission
// or *OriginState. Requests, results and admission replies carry no principal,
// role, permit, retry or scope, and no context grants authority. Which side
// may send which kind, and every ordering or generation rule, belongs to the
// channel.
type Frame interface{ check() error }

// Decode decodes one frame body of exactly the length DecodeLength announced.
// Decoding and encoding apply one set of checks, so bytes that decode
// re-encode to the same canonical text.
func Decode(body []byte) (Frame, error) {
	root, err := strictValue(body, FrameBytes)
	if err != nil {
		return nil, err
	}
	frame, err := readFrame(root)
	if err != nil {
		return nil, err
	}
	if err := frame.check(); err != nil {
		return nil, err
	}
	return frame, nil
}

// Encode returns the length prefix followed by the compact canonical body. An
// invalid frame cannot be encoded.
func Encode(frame Frame) ([]byte, error) {
	if err := frame.check(); err != nil {
		return nil, err
	}
	body := writeFrame(frame)
	if len(body) > FrameBytes {
		return nil, ErrLength
	}
	out := binary.BigEndian.AppendUint32(make([]byte, 0, PrefixBytes+len(body)), uint32(len(body)))
	return append(out, body...), nil
}

// Method is a generic object operation, spelled objects.<name> on the wire.
type Method uint8

const (
	MethodConfig Method = iota + 1
	MethodBegin
	MethodPart
	MethodCommit
	MethodStatus
	MethodRead
	MethodMintRead
	MethodDiscard
	MethodRemoveNamespace
	MethodUsage
	// MethodRemove removes one committed object pinned by digest and length.
	MethodRemove
	// MethodList pages a namespace's committed objects.
	MethodList
)

var methodNames = [...]string{"", "objects.config", "objects.begin", "objects.part", "objects.commit",
	"objects.status", "objects.read", "objects.mint-read", "objects.discard",
	"objects.remove-namespace", "objects.usage", "objects.remove", "objects.list"}

func (m Method) String() string { return methodNames[m] }

// carriesTransfer: results and errors of the method repeat the transfer id.
func (m Method) carriesTransfer() bool {
	return m == MethodBegin || m == MethodPart || m == MethodCommit || m == MethodStatus || m == MethodDiscard
}

// Mutates reports whether the method may change durable state, so an effect
// boundary exists and its failure may leave a possible effect (unknown).
func (m Method) Mutates() bool {
	switch m {
	case MethodBegin, MethodPart, MethodCommit, MethodDiscard, MethodRemoveNamespace, MethodRemove:
		return true
	}
	return false
}

// Origin is where a request entered the extension: correlation of the
// connection, never a statement about who may do what. The zero value is the
// local extension.
type Origin struct {
	Mounted bool
	ID      Uuid4 // the origin of a mounted request
}

// Request is one object request.
type Request struct {
	Generation Uuid4
	RequestID  Counter
	Origin     Origin
	Call       Call
}

// Call is a method together with its input, so a request cannot name one and
// carry another: ConfigInput, BeginInput, PartInput, CommitInput, StatusInput,
// ReadInput, MintReadInput, DiscardInput, NamespaceInput (remove-namespace),
// UsageScope, RemoveInput or ListInput.
type Call interface {
	Method() Method
	checkCall() error
}

// AdmitInput is the request input as the extension may see it at an admission
// boundary: the same inputs for config, begin, status, read, mint-read,
// remove-namespace, usage, remove and list; for part, commit and discard the
// transfer plus what was frozen at its begin, and never the bytes of a part.
type AdmitInput interface {
	Method() Method
	checkAdmit() error
}

// NamespaceInput is objects.remove-namespace.
type NamespaceInput struct{ Namespace Bytes32 }

// RemoveInput names the exact committed original to remove.
type RemoveInput struct {
	Namespace     Bytes32
	OpaqueKey     Bytes32
	PayloadSHA256 Sha256Hex
	PayloadBytes  uint64
}

// ListInput is a page of committed objects in ascending key order, after After.
type ListInput struct {
	Namespace Bytes32
	After     *Bytes32
	Limit     uint32 // 1 to ListEntries
}

// UsageScope is objects.usage: the extension, or one namespace.
type UsageScope struct{ Namespace *Bytes32 }

// ConfigInput is objects.config.
type ConfigInput struct {
	Namespace Bytes32
	Policy    Policy
}

// BeginInput is objects.begin.
type BeginInput struct {
	TransferID    Uuid4
	Namespace     Bytes32
	OpaqueKey     Bytes32
	Policy        Policy
	PayloadSHA256 Sha256Hex
	PayloadBytes  uint64
}

// PartInput is one part. Index is any uint32: ordering, full parts and the
// final remainder are the backend's to enforce.
type PartInput struct {
	TransferID Uuid4
	Index      uint32
	Bytes      Chunk
}

// CommitInput is objects.commit: the original transfer id alone.
type CommitInput struct{ TransferID Uuid4 }

// DiscardInput is objects.discard: the original transfer id alone.
type DiscardInput struct{ TransferID Uuid4 }

// StatusInput is objects.status.
type StatusInput struct {
	TransferID Uuid4
	Namespace  Bytes32
	Policy     Policy
}

// ReadInput is objects.read.
type ReadInput struct {
	Namespace     Bytes32
	OpaqueKey     Bytes32
	Policy        Policy
	PayloadSHA256 Sha256Hex
	PayloadBytes  uint64
	Offset        uint64
	Count         uint32
}

// MintReadInput is objects.mint-read of one retained object.
type MintReadInput struct{ Object Retained }

// Retained is what a transfer froze when it began.
type Retained struct {
	Namespace     Bytes32
	OpaqueKey     Bytes32
	Policy        Policy
	PayloadSHA256 Sha256Hex
	PayloadBytes  uint64
}

// PartAdmit is a part under decision: its position and size, not its bytes.
type PartAdmit struct {
	TransferID Uuid4
	Index      uint32
	Length     uint32 // 1 to ChunkBytes
	Retained   Retained
}

// CommitAdmit is a commit under decision.
type CommitAdmit struct {
	TransferID Uuid4
	Retained   Retained
}

// DiscardAdmit is a discard under decision.
type DiscardAdmit struct {
	TransferID Uuid4
	Retained   Retained
}

func (NamespaceInput) Method() Method { return MethodRemoveNamespace }
func (RemoveInput) Method() Method    { return MethodRemove }
func (ListInput) Method() Method      { return MethodList }
func (UsageScope) Method() Method     { return MethodUsage }
func (ConfigInput) Method() Method    { return MethodConfig }
func (BeginInput) Method() Method     { return MethodBegin }
func (PartInput) Method() Method      { return MethodPart }
func (CommitInput) Method() Method    { return MethodCommit }
func (DiscardInput) Method() Method   { return MethodDiscard }
func (StatusInput) Method() Method    { return MethodStatus }
func (ReadInput) Method() Method      { return MethodRead }
func (MintReadInput) Method() Method  { return MethodMintRead }
func (PartAdmit) Method() Method      { return MethodPart }
func (CommitAdmit) Method() Method    { return MethodCommit }
func (DiscardAdmit) Method() Method   { return MethodDiscard }

func (i NamespaceInput) checkCall() error { return nil }
func (i RemoveInput) checkCall() error    { return require(i.PayloadBytes <= PayloadBytes) }
func (i ListInput) checkCall() error      { return require(i.Limit >= 1 && i.Limit <= ListEntries) }
func (i UsageScope) checkCall() error     { return nil }
func (i ConfigInput) checkCall() error    { return nil }
func (i BeginInput) checkCall() error     { return require(i.PayloadBytes <= PayloadBytes) }
func (i PartInput) checkCall() error      { return require(i.Bytes.Len() != 0) }
func (i CommitInput) checkCall() error    { return nil }
func (i DiscardInput) checkCall() error   { return nil }
func (i StatusInput) checkCall() error    { return nil }
func (i MintReadInput) checkCall() error  { return i.Object.check() }

// checkCall: the count is a request for at most one chunk; offset equal to
// the payload length is a valid start only for the empty payload.
func (i ReadInput) checkCall() error {
	return require(i.PayloadBytes <= PayloadBytes && i.Count >= 1 && i.Count <= ChunkBytes &&
		(i.Offset < i.PayloadBytes || i.Offset == 0 && i.PayloadBytes == 0))
}

func (r Retained) check() error { return require(r.PayloadBytes <= PayloadBytes) }

func (i NamespaceInput) checkAdmit() error { return nil }
func (i RemoveInput) checkAdmit() error    { return i.checkCall() }
func (i ListInput) checkAdmit() error      { return i.checkCall() }
func (i UsageScope) checkAdmit() error     { return nil }
func (i ConfigInput) checkAdmit() error    { return nil }
func (i BeginInput) checkAdmit() error     { return i.checkCall() }
func (i StatusInput) checkAdmit() error    { return nil }
func (i ReadInput) checkAdmit() error      { return i.checkCall() }
func (i MintReadInput) checkAdmit() error  { return i.Object.check() }
func (i CommitAdmit) checkAdmit() error    { return i.Retained.check() }
func (i DiscardAdmit) checkAdmit() error   { return i.Retained.check() }
func (i PartAdmit) checkAdmit() error {
	if err := i.Retained.check(); err != nil {
		return err
	}
	return require(i.Length >= 1 && i.Length <= ChunkBytes)
}

// ResultFrame answers one request. TransferID is present exactly for the
// methods that name a transfer, on success and on error alike. Exactly one of
// Success and Failure is set.
type ResultFrame struct {
	Generation Uuid4
	RequestID  Counter
	Method     Method
	TransferID *Uuid4
	Success    Success
	Failure    *ErrorCode
}

// Success is what a successful result carries: ConfigResult, Removed,
// UsageResult, Listing, Pending, Progress, Committed, StateResult,
// MintedRead or ReadResult.
type Success interface {
	answer() answer
	checkSuccess(Method) error
}

// ConfigResult is the server-selected backend, its capabilities and bounds.
// Display only: it grants no way to change the backend.
type ConfigResult struct {
	BackendID           string // ^[a-z][a-z0-9-]{0,31}$
	ImmutableCreate     bool
	ChunkedRead         bool
	RecoverByOriginalID bool
	Limits              Limits
}

// Limits are browser-projected bounds, or the owner's with the quotas added
// (Local).
type Limits struct {
	Bounds            TransferBounds
	Local             bool
	NamespaceBytes    uint64
	ExtensionBytes    uint64
	InstallationBytes uint64
}

// TransferBounds: ChunkBytes is the backend's canonical part size.
type TransferBounds struct {
	PayloadBytes uint64
	ChunkBytes   uint32
}

// Removed answers remove and remove-namespace.
type Removed struct{}

// Usage is the conservative ledger projection, including cleanup-pending
// charges.
type Usage struct {
	ChargedBytes       uint64
	Entries            uint32
	ActiveUploads      uint32
	RetainedIdentities uint32
}

// UsageResult answers objects.usage.
type UsageResult struct{ Usage Usage }

// Listed is one committed object of a listing. Observation only: it grants
// no read.
type Listed struct {
	OpaqueKey     Bytes32
	PayloadSHA256 Sha256Hex
	PayloadBytes  uint64
	AdoptedAtMs   uint64
}

// Listing answers objects.list. Next is the last listed key when more
// committed objects follow it.
type Listing struct {
	Entries []Listed
	Next    *Bytes32
}

// Pending answers begin or status. ExpiresAtMs is the actual stored expiry and
// appears only when answering status.
type Pending struct {
	NextIndex   uint32
	Received    uint64
	ExpiresAtMs *uint64
}

// Progress answers objects.part.
type Progress struct {
	NextIndex uint32
	Received  uint64
}

// Committed answers begin, commit or status.
type Committed struct {
	OpaqueKey     Bytes32
	PayloadSHA256 Sha256Hex
	PayloadBytes  uint64
}

// StateResult is a transfer's terminal or unobserved state.
type StateResult struct{ State State }

// MintedRead answers objects.mint-read.
type MintedRead struct{ ID, Proof Uuid4 }

// ReadResult answers objects.read.
type ReadResult struct {
	Offset     uint64
	TotalBytes uint64
	Bytes      Chunk
}

// State is a transfer's terminal or unobserved state. None proves that a
// possibly published effect did not happen.
type State uint8

const (
	StateExpired State = iota + 1
	StateDiscarded
	StateUnavailable
	StateUnknown
	StateNotObserved
)

var stateNames = [...]string{"", "expired", "discarded", "unavailable", "unknown", "notObserved"}

func (s State) String() string { return stateNames[s] }

func (s State) valid() bool { return s >= StateExpired && s <= StateNotObserved }

// Code is why a request failed.
type Code uint8

const (
	CodeDenied Code = iota + 1
	CodeUnavailable
	CodeInvalid
	CodeConflict
	CodeCapacity
	CodeNotFound
	// CodeUnknown is possible only where an effect may have happened.
	CodeUnknown
)

var codeNames = [...]string{"", "denied", "unavailable", "invalid", "conflict", "capacity", "not-found", "unknown"}

// ErrorCode is a failure; Limit is set exactly for CodeCapacity.
type ErrorCode struct {
	Code  Code
	Limit Limit
}

// Limit is the bound a capacity error names.
type Limit uint8

const (
	LimitNamespaceBytes Limit = iota + 1
	LimitExtensionBytes
	LimitInstallationBytes
	LimitNamespaceEntries
	LimitExtensionEntries
	LimitInstallationEntries
	LimitActiveIntents
	LimitRetainedExtension
	LimitRetainedInstallation
	LimitRequests
)

var limitNames = [...]string{"", "namespace-bytes", "extension-bytes", "installation-bytes",
	"namespace-entries", "extension-entries", "installation-entries", "active-intents",
	"retained-extension", "retained-installation", "requests"}

func (e ErrorCode) allowedFor(method Method) bool {
	switch e.Code {
	case CodeNotFound:
		return method == MethodRead || method == MethodMintRead
	case CodeUnknown:
		return method.Mutates()
	}
	return true
}

// answer is the kind of answer a result carries or a disclosure announces:
// the one place that knows which method may produce which.
type answer struct {
	kind  byte
	state State
}

const (
	answerConfig byte = iota + 1
	answerRemoved
	answerUsage
	answerListed
	answerPending
	answerProgress
	answerCommitted
	answerState
	answerRead
	answerMintedRead
)

func (a answer) allowedFor(m Method) bool {
	switch a.kind {
	case answerConfig:
		return m == MethodConfig
	case answerRemoved:
		return m == MethodRemoveNamespace || m == MethodRemove
	case answerUsage:
		return m == MethodUsage
	case answerListed:
		return m == MethodList
	case answerPending:
		return m == MethodBegin || m == MethodStatus
	case answerProgress:
		return m == MethodPart
	case answerCommitted:
		return m == MethodBegin || m == MethodCommit || m == MethodStatus
	case answerState:
		if a.state == StateDiscarded {
			return m == MethodBegin || m == MethodStatus || m == MethodDiscard
		}
		return m == MethodBegin || m == MethodStatus
	case answerRead:
		return m == MethodRead
	case answerMintedRead:
		return m == MethodMintRead
	}
	return false
}

func (ConfigResult) answer() answer  { return answer{kind: answerConfig} }
func (Removed) answer() answer       { return answer{kind: answerRemoved} }
func (UsageResult) answer() answer   { return answer{kind: answerUsage} }
func (Listing) answer() answer       { return answer{kind: answerListed} }
func (Pending) answer() answer       { return answer{kind: answerPending} }
func (Progress) answer() answer      { return answer{kind: answerProgress} }
func (Committed) answer() answer     { return answer{kind: answerCommitted} }
func (s StateResult) answer() answer { return answer{kind: answerState, state: s.State} }
func (ReadResult) answer() answer    { return answer{kind: answerRead} }
func (MintedRead) answer() answer    { return answer{kind: answerMintedRead} }

func (c ConfigResult) checkSuccess(Method) error {
	id := c.BackendID
	ok := id != "" && len(id) <= BackendIDBytes && id[0] >= 'a' && id[0] <= 'z'
	for i := 1; ok && i < len(id); i++ {
		ch := id[i]
		ok = ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-'
	}
	quotas := [3]uint64{1, 1, 1}
	if c.Limits.Local {
		quotas = [3]uint64{c.Limits.NamespaceBytes, c.Limits.ExtensionBytes, c.Limits.InstallationBytes}
	}
	for _, quota := range quotas {
		ok = ok && quota >= 1 && quota <= MaxSafeInteger
	}
	b := c.Limits.Bounds
	return require(ok && b.PayloadBytes >= 1 && b.PayloadBytes <= PayloadBytes &&
		b.ChunkBytes >= 1 && b.ChunkBytes <= ChunkBytes)
}
func (Removed) checkSuccess(Method) error { return nil }
func (u UsageResult) checkSuccess(Method) error {
	return require(u.Usage.ChargedBytes <= MaxSafeInteger)
}

// checkSuccess: keys strictly ascend, and Next, when present, is the last
// listed key.
func (l Listing) checkSuccess(Method) error {
	ok := len(l.Entries) <= ListEntries
	for i, entry := range l.Entries {
		ok = ok && entry.PayloadBytes <= PayloadBytes && entry.AdoptedAtMs <= MaxSafeInteger
		if i > 0 {
			ok = ok && bytes.Compare(l.Entries[i-1].OpaqueKey[:], entry.OpaqueKey[:]) < 0
		}
	}
	if l.Next != nil {
		ok = ok && len(l.Entries) != 0 && l.Entries[len(l.Entries)-1].OpaqueKey == *l.Next
	}
	return require(ok)
}
func (p Pending) checkSuccess(m Method) error {
	return require(p.Received <= PayloadBytes &&
		(p.ExpiresAtMs == nil || m == MethodStatus && *p.ExpiresAtMs <= MaxSafeInteger))
}
func (p Progress) checkSuccess(Method) error  { return require(p.Received <= PayloadBytes) }
func (c Committed) checkSuccess(Method) error { return require(c.PayloadBytes <= PayloadBytes) }
func (StateResult) checkSuccess(Method) error { return nil }
func (MintedRead) checkSuccess(Method) error  { return nil }
func (r ReadResult) checkSuccess(Method) error {
	end := r.Offset + uint64(r.Bytes.Len())
	if end < r.Offset {
		end = ^uint64(0)
	}
	return require(r.TotalBytes <= PayloadBytes && end <= r.TotalBytes)
}

func (r *Request) check() error {
	if r.RequestID == 0 {
		return ErrValue
	}
	if r.Call == nil {
		return ErrShape
	}
	return r.Call.checkCall()
}

func (r *ResultFrame) check() error {
	if r.RequestID == 0 || r.Method < MethodConfig || r.Method > MethodList {
		return ErrValue
	}
	if s, ok := r.Success.(StateResult); ok && !s.State.valid() {
		return ErrValue
	}
	if r.Failure != nil && (r.Failure.Code < CodeDenied || r.Failure.Code > CodeUnknown || r.Failure.Limit > LimitRequests) {
		return ErrValue
	}
	if err := require((r.TransferID != nil) == r.Method.carriesTransfer()); err != nil {
		return err
	}
	switch {
	case r.Failure != nil && r.Success == nil:
		return require(r.Failure.allowedFor(r.Method) && (r.Failure.Code == CodeCapacity) == (r.Failure.Limit != 0))
	case r.Success != nil && r.Failure == nil:
		if err := require(r.Success.answer().allowedFor(r.Method)); err != nil {
			return err
		}
		return r.Success.checkSuccess(r.Method)
	}
	return ErrShape
}
