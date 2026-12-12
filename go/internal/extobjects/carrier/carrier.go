// Package carrier is the Unix carrier of the extension object channel: the
// route-owned upgrade that opens it, bounded and interruptible frame I/O over
// the resulting stream, the correlation ledger and the bus that drives one
// opened channel. It ports the native carrier of tmt-extension-objects. It
// names no Remote or Colab type and grants no authority: a handshake proves
// only that both ends agreed on one generation of one mount.
package carrier

import (
	"fmt"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/extobjects"
)

// route is the reserved path that opens the channel; protocol is the upgrade
// token, repeated in the reply.
const (
	route    = "/.tmt/remote/object-channel-v1"
	protocol = "tmt-object-channel-v1"
	// versionMax is the highest carrier version this build speaks.
	versionMax = 5
)

// Budgets are every time bound of the carrier. A bound is absolute from its
// start and never renewed by partial progress.
type Budgets struct {
	// Head: the acceptor reads the whole request head within this.
	Head time.Duration
	// Reply: the acceptor writes its reply within this.
	Reply time.Duration
	// Frame: a frame is complete this long after its first prefix byte.
	Frame time.Duration
	// Write: one frame is written within this.
	Write time.Duration
}

// ContractBudgets are the protocol's bounds.
func ContractBudgets() Budgets {
	return Budgets{Head: 2 * time.Second, Reply: time.Second, Frame: 2 * time.Second, Write: time.Second}
}

// Role is which end of the channel this is. Remote opens it and sends
// results, callbacks and origin state; the extension answers the upgrade and
// sends requests and admissions.
type Role uint8

const (
	RoleRemote Role = iota + 1
	RoleExtension
)

// Stage is where a bound ran out.
type Stage uint8

const (
	// StageHead: reading the request or reply head.
	StageHead Stage = iota + 1
	// StageReply: writing the request or reply head.
	StageReply
	// StageIdle: waiting for the first byte of a frame under a caller's bound.
	StageIdle
	// StageFrame: reading the rest of a frame after its first prefix byte.
	StageFrame
	// StageWrite: writing a frame.
	StageWrite
)

// RefusalKind is why a handshake head was refused.
type RefusalKind uint8

const (
	// RefusedHead: not one complete head of at most 8 KiB and 32 fields.
	RefusedHead RefusalKind = iota + 1
	RefusedMethod
	// RefusedPath: not exactly the reserved route (a query is a different path).
	RefusedPath
	RefusedVersion
	// RefusedStatus: not 101 Switching Protocols.
	RefusedStatus
	RefusedUnknownHeader
	RefusedDuplicateHeader
	RefusedMissingHeader
	// RefusedBadValue: a header value outside its exact grammar or not the one
	// expected.
	RefusedBadValue
	// RefusedPipelined: bytes followed the head before the upgrade completed.
	RefusedPipelined
	// RefusedGeneration: the reply names a different generation.
	RefusedGeneration
	// RefusedUnsupportedVersion: a valid offer has no supported version in common.
	RefusedUnsupportedVersion
)

// Refusal is a refused head; Header names the field of a missing header or a
// bad value.
type Refusal struct {
	Kind   RefusalKind
	Header string
}

// FaultKind is why a carrier operation ended. Each is final for the link it
// came from.
type FaultKind uint8

const (
	// FaultUnsupported: the negotiated channel cannot carry this method;
	// nothing was sent.
	FaultUnsupported FaultKind = iota + 1
	FaultUnsupportedSync
	// FaultClosed: the stream ended between frames, or the caller closed or
	// interrupted the wait.
	FaultClosed
	// FaultTruncated: the stream ended inside a head or a frame.
	FaultTruncated
	FaultTimeout
	FaultIO
	FaultHandshake
	// FaultFrame: the bytes are not a valid frame.
	FaultFrame
	// FaultGeneration: a frame names another generation than the link's.
	FaultGeneration
	// FaultCorrelation: a frame breaks direction or correlation.
	FaultCorrelation
)

// Fault ends a carrier operation; the field of its kind is set.
type Fault struct {
	Kind    FaultKind
	Method  extobjects.Method
	Stage   Stage
	IO      string
	Refusal Refusal
	Class   extobjects.ErrorClass
	Reason  Reason
}

func (f *Fault) Error() string {
	switch f.Kind {
	case FaultUnsupported:
		return "object channel cannot carry " + f.Method.String()
	case FaultUnsupportedSync:
		return "object channel cannot carry sync"
	case FaultClosed:
		return "object channel closed"
	case FaultTruncated:
		return "object channel truncated"
	case FaultTimeout:
		return fmt.Sprintf("object channel timed out (stage %d)", f.Stage)
	case FaultIO:
		return "object channel I/O: " + f.IO
	case FaultHandshake:
		return fmt.Sprintf("object channel handshake refused (%d %s)", f.Refusal.Kind, f.Refusal.Header)
	case FaultFrame:
		return "object channel frame: " + f.Class.Error()
	case FaultGeneration:
		return "object channel frame names another generation"
	case FaultCorrelation:
		return fmt.Sprintf("object channel correlation refused (%d)", f.Reason)
	}
	return "object channel fault"
}

func timeout(stage Stage) *Fault { return &Fault{Kind: FaultTimeout, Stage: stage} }
func handshake(kind RefusalKind, header string) *Fault {
	return &Fault{Kind: FaultHandshake, Refusal: Refusal{Kind: kind, Header: header}}
}
func frameFault(err error) *Fault {
	class, _ := err.(extobjects.ErrorClass)
	return &Fault{Kind: FaultFrame, Class: class}
}

// ChannelFrame is either vocabulary of a v3 link: an object frame or a sync
// frame.
type ChannelFrame struct {
	Object extobjects.Frame
	Sync   *extobjects.SyncFrame
}

func generationOf(frame extobjects.Frame) extobjects.Uuid4 {
	switch f := frame.(type) {
	case *extobjects.Request:
		return f.Generation
	case *extobjects.ResultFrame:
		return f.Generation
	case *extobjects.Admit:
		return f.Generation
	case *extobjects.Admission:
		return f.Generation
	case *extobjects.OriginState:
		return f.Generation
	}
	return extobjects.Uuid4{}
}

func frameMethod(frame extobjects.Frame) (extobjects.Method, bool) {
	switch f := frame.(type) {
	case *extobjects.Request:
		return f.Call.Method(), true
	case *extobjects.ResultFrame:
		return f.Method, true
	case *extobjects.Admit:
		return f.Operation.Input.Method(), true
	}
	return 0, false
}

// supports: version 2 adds namespace removal and usage; versions 3 and 4
// carry sync; version 4 adds per-object management; version 5 is Local plus
// HTTP mint.
func supports(version uint8, method extobjects.Method) bool {
	switch method {
	case extobjects.MethodRemoveNamespace, extobjects.MethodUsage:
		return version >= 2
	case extobjects.MethodRemove, extobjects.MethodList:
		return version == 4
	case extobjects.MethodMintRead:
		return version == 5
	}
	return true
}

func syncs(version uint8) bool { return version == 3 || version == 4 }

// UnsupportedHint is the consumer-facing hint for an unsupported namespace
// management action.
func UnsupportedHint() string {
	return "Restart Remote serve to enable this (tmt remote stop && tmt remote serve); if it still fails, upgrade Remote."
}

func channelSupported(version uint8, frame ChannelFrame) bool {
	if frame.Sync != nil {
		return syncs(version)
	}
	method, ok := frameMethod(frame.Object)
	return !ok || supports(version, method)
}

func channelGeneration(frame ChannelFrame) (extobjects.Uuid4, error) {
	if frame.Sync != nil {
		id, err := frame.Sync.GenerationID()
		if err != nil {
			return id, frameFault(err)
		}
		return id, nil
	}
	return generationOf(frame.Object), nil
}

// prepared is the bytes to write for a frame known to belong to this
// generation and to be valid. Nothing is sent or recorded yet.
func prepared(generation extobjects.Uuid4, frame ChannelFrame) ([]byte, error) {
	id, err := channelGeneration(frame)
	if err != nil {
		return nil, err
	}
	if id != generation {
		return nil, &Fault{Kind: FaultGeneration}
	}
	var bytes []byte
	if frame.Sync != nil {
		bytes, err = extobjects.EncodeSync(frame.Sync)
	} else {
		bytes, err = extobjects.Encode(frame.Object)
	}
	if err != nil {
		return nil, frameFault(err)
	}
	return bytes, nil
}

// Link is an opened channel: the stream after a successful upgrade, bound to
// its generation and this end's role. StartBus takes it over.
type Link struct {
	generation extobjects.Uuid4
	role       Role
	version    uint8
	reader     *reader
	writer     *writer
}

func (l *Link) Version() uint8                         { return l.version }
func (l *Link) Generation() extobjects.Uuid4           { return l.generation }
func (l *Link) Role() Role                             { return l.role }
func (l *Link) Supports(method extobjects.Method) bool { return supports(l.version, method) }

// Stamped is one received frame with the monotonic instant its first prefix
// byte was read; queue and decoding time count against a caller's budget.
type Stamped struct {
	Frame       ChannelFrame
	FirstPrefix time.Time
}

// readChannel reads the next frame and the size of its body. The wait for its
// first byte is bounded only by idle; from that byte on, budgets.Frame is
// absolute.
func readChannel(r *reader, generation extobjects.Uuid4, idle Idle, budgets Budgets) (Stamped, int, error) {
	body, first, err := r.frame(idle, budgets.Frame)
	if err != nil {
		return Stamped{}, 0, err
	}
	isSync, err := extobjects.ChannelBody(body)
	if err != nil {
		return Stamped{}, 0, frameFault(err)
	}
	var frame ChannelFrame
	if isSync {
		frame.Sync, err = extobjects.DecodeSync(body)
	} else {
		frame.Object, err = extobjects.Decode(body)
	}
	if err != nil {
		return Stamped{}, 0, frameFault(err)
	}
	id, err := channelGeneration(frame)
	if err != nil {
		return Stamped{}, 0, err
	}
	if id != generation {
		return Stamped{}, 0, &Fault{Kind: FaultGeneration}
	}
	return Stamped{Frame: frame, FirstPrefix: first}, len(body), nil
}
