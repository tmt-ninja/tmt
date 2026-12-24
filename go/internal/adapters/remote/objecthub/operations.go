package objecthub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objects"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
)

// The caller supplies only the transfer. Scope it by the installed extension
// and the principal Remote actually attached to this generation.
func original(ext string, c wire.Context, id wire.Uuid4) objects.ID {
	kind, principal := "local", []byte(ext)
	switch c.Kind {
	case wire.ContextMounted:
		kind, principal = "mounted", c.OriginID[:]
	case wire.ContextOwnerSession:
		kind, principal = "owner", c.DeviceID[:]
	}
	h := sha256.New()
	for _, field := range [][]byte{[]byte("tmt.remote.original.v1"), []byte(ext), []byte(kind), principal, id[:]} {
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(field))))
		h.Write(field)
	}
	return objects.ID(h.Sum(nil))
}

func transferID(call wire.Call) *wire.Uuid4 {
	switch x := call.(type) {
	case wire.BeginInput:
		return &x.TransferID
	case wire.PartInput:
		return &x.TransferID
	case wire.CommitInput:
		return &x.TransferID
	case wire.StatusInput:
		return &x.TransferID
	case wire.DiscardInput:
		return &x.TransferID
	}
	return nil
}

func sameSpec(a, b objects.Spec) bool {
	return a.Intent == b.Intent && a.Key == b.Key && a.Length == b.Length && a.Digest == b.Digest && bytes.Equal(a.Binding, b.Binding)
}

func sameTransfer(a, b objects.Transfer) bool {
	return a.State == b.State && a.Progress == b.Progress && a.AdoptedMS == b.AdoptedMS && a.ExpiresMS == b.ExpiresMS && sameSpec(a.Original, b.Original)
}

func retained(s objects.Spec) (wire.Retained, error) {
	policy, err := wire.NewPolicy(s.Binding)
	return wire.Retained{Namespace: wire.Bytes32(s.Key.Namespace), OpaqueKey: wire.Bytes32(s.Key.Object), Policy: policy, PayloadSHA256: s.Digest, PayloadBytes: uint64(s.Length)}, err
}

func receipt(s objects.Spec) wire.Committed {
	return wire.Committed{OpaqueKey: wire.Bytes32(s.Key.Object), PayloadSHA256: s.Digest, PayloadBytes: uint64(s.Length)}
}

func project(t objects.Transfer, method wire.Method) wire.Success {
	switch t.State {
	case objects.Pending:
		if method == wire.MethodPart {
			return wire.Progress{NextIndex: t.Progress.NextIndex, Received: uint64(t.Progress.Received)}
		}
		p := wire.Pending{NextIndex: t.Progress.NextIndex, Received: uint64(t.Progress.Received)}
		if method == wire.MethodStatus {
			expiry := uint64(t.ExpiresMS)
			p.ExpiresAtMs = &expiry
		}
		return p
	case objects.Committed:
		return receipt(t.Original)
	case objects.Expired:
		return wire.StateResult{State: wire.StateExpired}
	case objects.Discarded:
		return wire.StateResult{State: wire.StateDiscarded}
	case objects.Unknown:
		return wire.StateResult{State: wire.StateUnknown}
	case objects.Unavailable:
		return wire.StateResult{State: wire.StateUnavailable}
	default:
		return wire.StateResult{State: wire.StateNotObserved}
	}
}

func disclosure(value wire.Success) wire.Disclosure {
	switch x := value.(type) {
	case wire.ConfigResult:
		return wire.DisclosedConfig{Local: x.Limits.Local}
	case wire.Pending:
		return wire.DisclosedStatus(x)
	case wire.Progress:
		return wire.DisclosedProgress(x)
	case wire.Committed:
		return wire.DisclosedReceipt(x)
	case wire.StateResult:
		return wire.DisclosedTerminal(x)
	case wire.ReadResult:
		return wire.DisclosedBytes{Offset: x.Offset, Length: uint32(x.Bytes.Len())}
	case wire.MintedRead:
		return wire.DisclosedMintedRead{}
	case wire.Removed:
		return wire.DisclosedRemoved{}
	case wire.UsageResult:
		return wire.DisclosedUsage(x)
	case wire.Listing:
		return wire.DisclosedListed{Count: uint32(len(x.Entries))}
	}
	return nil
}

func failure(code wire.Code) *wire.ErrorCode { return &wire.ErrorCode{Code: code} }

var capacityLimits = map[objects.Capacity]wire.Limit{
	"namespace bytes": wire.LimitNamespaceBytes, "extension bytes": wire.LimitExtensionBytes, "installation bytes": wire.LimitInstallationBytes,
	"namespace entries": wire.LimitNamespaceEntries, "extension entries": wire.LimitExtensionEntries, "installation entries": wire.LimitInstallationEntries,
	"active intents": wire.LimitActiveIntents, "retained extension": wire.LimitRetainedExtension, "retained installation": wire.LimitRetainedInstallation,
}

func backendError(err error, mutation bool) *wire.ErrorCode {
	if errors.Is(err, objects.ErrConflict) {
		return failure(wire.CodeConflict)
	}
	if errors.Is(err, objects.ErrInvalid) {
		return failure(wire.CodeInvalid)
	}
	if mutation {
		var c objects.Capacity
		if errors.As(err, &c) && capacityLimits[c] != 0 {
			return &wire.ErrorCode{Code: wire.CodeCapacity, Limit: capacityLimits[c]}
		}
		return failure(wire.CodeUnknown)
	}
	if errors.Is(err, objects.ErrMissing) {
		return failure(wire.CodeNotFound)
	}
	return failure(wire.CodeUnavailable)
}

type exchange struct {
	*channel
	request   *wire.Request
	ctx       context.Context
	until     time.Time
	principal wire.Context
	input     wire.AdmitInput
	intent    objects.ID
	spec      objects.Spec
	expiry    int64
	invoked   bool
	// Only successful operations carry a snapshot through disclosure.
	observed *objects.Transfer
	payload  *objects.Spec
}

func (e *exchange) prepare() wire.Code {
	r := e.request
	switch r.Call.(type) {
	case wire.NamespaceInput, wire.RemoveInput, wire.ListInput, wire.UsageScope:
		if r.Origin.Mounted {
			return wire.CodeDenied
		}
	case wire.MintReadInput:
		if !r.Origin.Mounted {
			return wire.CodeInvalid
		}
	}
	e.input, _ = r.Call.(wire.AdmitInput)
	id := transferID(r.Call)
	if id == nil {
		return 0
	}
	e.intent = original(e.ext, e.principal, *id)
	if r.Call.Method() == wire.MethodStatus {
		return 0
	}
	known, err := e.backend.Status(e.ctx, e.intent)
	if err != nil {
		return wire.CodeUnavailable
	}
	if known.State == objects.Pending {
		e.expiry = known.ExpiresMS
		left := e.expiry - e.service.nowMS()
		if left <= 0 {
			return wire.CodeUnavailable
		}
		if left <= (time.Until(e.until)).Milliseconds() {
			e.until = time.Now().Add(time.Duration(left) * time.Millisecond)
		}
	}
	if x, ok := r.Call.(wire.BeginInput); ok {
		e.spec = objects.Spec{Intent: e.intent, Key: key(x.Namespace, x.OpaqueKey), Length: int64(x.PayloadBytes), Digest: x.PayloadSHA256, Binding: x.Policy.Bytes()}
		if known.State != objects.NotObserved && !sameSpec(known.Original, e.spec) {
			return wire.CodeConflict
		}
		return 0
	}
	if known.State == objects.NotObserved {
		return wire.CodeUnavailable
	}
	e.spec = known.Original
	frozen, err := retained(e.spec)
	if err != nil {
		return wire.CodeUnavailable
	}
	switch x := r.Call.(type) {
	case wire.PartInput:
		e.input = wire.PartAdmit{TransferID: *id, Index: x.Index, Length: uint32(x.Bytes.Len()), Retained: frozen}
	case wire.CommitInput:
		e.input = wire.CommitAdmit{TransferID: *id, Retained: frozen}
	case wire.DiscardInput:
		e.input = wire.DiscardAdmit{TransferID: *id, Retained: frozen}
	}
	return 0
}

func key(ns, k wire.Bytes32) objects.Key {
	return objects.Key{Namespace: objects.ID(ns), Object: objects.ID(k)}
}

// settled checks the session. A read grant asks again while that could not be
// done: a reload opens a new session, and writing it down can hold the session
// lock for longer than one check waits (#7859). Only a yes lets it go on.
func (e *exchange) settled() (wire.Context, wire.Code) {
	// From the arrival, so that grants waiting in the queue do not add up.
	settleBy := e.until.Add(e.service.bounds.settle - e.service.bounds.request)
	for {
		c, code := e.standing(e.request.Origin)
		if code != wire.CodeUnavailable || e.request.Call.Method() != wire.MethodMintRead {
			return c, code
		}
		if !time.Now().Before(settleBy) || !pause(e.ctx) {
			return c, code
		}
	}
}

func (e *exchange) fence() wire.Code {
	if e.ctx.Err() != nil || !time.Now().Before(e.until) {
		return wire.CodeUnavailable
	}
	if c, code := e.settled(); code != 0 {
		return code
	} else if c != e.principal {
		return wire.CodeDenied
	}
	if e.expiry != 0 && e.service.nowMS() >= e.expiry {
		return wire.CodeUnavailable
	}
	if e.request.Call.Method().Mutates() && transferID(e.request.Call) != nil {
		current, err := e.backend.Status(e.ctx, e.intent)
		if err != nil {
			return wire.CodeUnavailable
		}
		if current.State != objects.NotObserved && !sameSpec(e.spec, current.Original) {
			return wire.CodeDenied
		}
		if !e.invoked && e.expiry != 0 && current.State != objects.Pending {
			return wire.CodeUnavailable
		}
	}
	return 0
}

func (e *exchange) perform() (wire.Success, *wire.ErrorCode) {
	b, ctx := e.backend, e.ctx
	var result wire.Success
	var err error
	e.invoked = e.request.Call.Method().Mutates()
	switch x := e.request.Call.(type) {
	case wire.ConfigInput:
		limits := wire.Limits{Bounds: wire.TransferBounds{PayloadBytes: objects.MaxPayloadBytes, ChunkBytes: objects.ChunkBytes}}
		if !e.request.Origin.Mounted {
			q := e.service.quotas
			limits.Local = true
			limits.NamespaceBytes, limits.ExtensionBytes, limits.InstallationBytes = q.NamespaceBytes, q.ExtensionBytes, q.InstallationBytes
		}
		result = wire.ConfigResult{BackendID: objects.BackendID, ImmutableCreate: true, ChunkedRead: true, RecoverByOriginalID: true, Limits: limits}
	case wire.BeginInput:
		var t objects.Transfer
		t, err = b.Begin(ctx, e.spec)
		result = project(t, wire.MethodBegin)
	case wire.PartInput:
		var p objects.Progress
		p, err = b.Append(ctx, e.intent, x.Index, x.Bytes.Bytes())
		result = wire.Progress{NextIndex: p.NextIndex, Received: uint64(p.Received)}
	case wire.CommitInput:
		var s objects.Spec
		s, err = b.Commit(ctx, e.intent)
		result = receipt(s)
	case wire.DiscardInput:
		if err = b.Discard(ctx, e.intent); err == nil {
			var current objects.Transfer
			current, err = b.Status(ctx, e.intent)
			if err == nil && current.State != objects.Discarded {
				err = objects.ErrConflict
			}
		}
		result = wire.StateResult{State: wire.StateDiscarded}
	case wire.StatusInput:
		var t objects.Transfer
		t, err = b.Status(ctx, e.intent)
		if err == nil && t.State != objects.NotObserved && (t.Original.Intent != e.intent || t.Original.Key.Namespace != objects.ID(x.Namespace) || !bytes.Equal(t.Original.Binding, x.Policy.Bytes())) {
			return nil, failure(wire.CodeDenied)
		}
		e.observed = &t
		result = project(t, wire.MethodStatus)
	case wire.ReadInput, wire.MintReadInput:
		return e.read()
	case wire.NamespaceInput:
		err = b.RemoveNamespace(ctx, objects.ID(x.Namespace))
		result = wire.Removed{}
	case wire.RemoveInput:
		err = b.RemoveObject(ctx, key(x.Namespace, x.OpaqueKey), x.PayloadSHA256, int64(x.PayloadBytes))
		result = wire.Removed{}
	case wire.UsageScope:
		var u objects.Usage
		u, err = b.Usage(ctx, (*objects.ID)(x.Namespace))
		result = wire.UsageResult{Usage: wire.Usage(u)}
	case wire.ListInput:
		rows, listErr := b.List(ctx, objects.ID(x.Namespace), (*objects.ID)(x.After), x.Limit+1)
		if listErr != nil {
			return nil, failure(wire.CodeUnavailable)
		}
		page := wire.Listing{}
		for i, r := range rows {
			if i == int(x.Limit) {
				last := page.Entries[i-1].OpaqueKey
				page.Next = &last
				break
			}
			page.Entries = append(page.Entries, wire.Listed{OpaqueKey: wire.Bytes32(r.Object), PayloadSHA256: r.Digest, PayloadBytes: uint64(r.Length), AdoptedAtMs: uint64(r.AdoptedMS)})
		}
		result = page
	}
	if err != nil {
		return nil, backendError(err, e.invoked)
	}
	return result, nil
}

func (e *exchange) read() (wire.Success, *wire.ErrorCode) {
	x, isRead := e.request.Call.(wire.ReadInput)
	if !isRead {
		r := e.request.Call.(wire.MintReadInput).Object
		x = wire.ReadInput{Namespace: r.Namespace, OpaqueKey: r.OpaqueKey, PayloadSHA256: r.PayloadSHA256, PayloadBytes: r.PayloadBytes}
	}
	k := key(x.Namespace, x.OpaqueKey)
	s, err := e.backend.Stat(e.ctx, k)
	if err != nil {
		return nil, backendError(err, false)
	}
	if s.Key != k || s.Digest != x.PayloadSHA256 || s.Length != int64(x.PayloadBytes) {
		return nil, failure(wire.CodeDenied)
	}
	e.payload = &s
	if !isRead {
		return wire.MintedRead{ID: uuid(), Proof: uuid()}, nil
	}
	if code := e.fence(); code != 0 {
		return nil, failure(code)
	}
	p, err := e.backend.Read(e.ctx, k, int64(x.Offset), int(x.Count))
	if err != nil {
		return nil, backendError(err, false)
	}
	chunk, err := wire.NewChunk(p.Bytes)
	if err != nil || p.Offset != int64(x.Offset) || p.TotalBytes != s.Length || len(p.Bytes) != int(min(uint64(x.Count), x.PayloadBytes-x.Offset)) {
		return nil, failure(wire.CodeUnavailable)
	}
	return wire.ReadResult{Offset: x.Offset, TotalBytes: x.PayloadBytes, Bytes: chunk}, nil
}

func (e *exchange) current(value wire.Success) *wire.ErrorCode {
	if e.observed != nil {
		t, err := e.backend.Status(e.ctx, e.intent)
		if err != nil || !sameTransfer(t, *e.observed) {
			return failure(e.spent())
		}
	}
	if e.payload != nil {
		r, err := e.backend.Stat(e.ctx, e.payload.Key)
		if err != nil {
			return backendError(err, false)
		}
		if !sameSpec(r, *e.payload) {
			return failure(wire.CodeUnavailable)
		}
	}
	if u, ok := value.(wire.UsageResult); ok {
		scope := e.request.Call.(wire.UsageScope)
		now, err := e.backend.Usage(e.ctx, (*objects.ID)(scope.Namespace))
		if err != nil || wire.Usage(now) != u.Usage {
			return failure(wire.CodeUnavailable)
		}
	}
	return nil
}
