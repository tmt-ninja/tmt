package carrier

import (
	"sync/atomic"

	"github.com/tmt-ninja/tmt/go/internal/extobjects"
)

// Reason is why a frame was refused by the correlation ledger.
type Reason uint8

const (
	// ReasonDirection: this end may not send this kind, or the peer may not have.
	ReasonDirection Reason = iota + 1
	// ReasonOrder: an identifier is not above everything its issuer used.
	ReasonOrder
	// ReasonUnknown: no outstanding entry has this identifier.
	ReasonUnknown
	// ReasonMismatch: the entry names another operation, transfer or request.
	ReasonMismatch
	// ReasonBusy: a callback is already outstanding for the request, or still is.
	ReasonBusy
	// ReasonCapacity: a bound on outstanding entries is full.
	ReasonCapacity
)

// Caps bound the outstanding entries of one channel.
type Caps struct{ Requests, Callbacks int }

// ContractCaps are the contract's per-channel bounds.
func ContractCaps() Caps { return Caps{Requests: 8, Callbacks: 8} }

// Budget is the outstanding entries shared by every channel of one
// installation. A holder returns its entries when it ends, so a closed
// channel never keeps a slot.
type Budget struct{ requests, callbacks, subscriptions *slots }

type slots struct {
	used  atomic.Int64
	limit int64
}

// NewBudget bounds an installation's outstanding requests and callbacks.
func NewBudget(requests, callbacks int) *Budget {
	return &Budget{requests: &slots{limit: int64(requests)}, callbacks: &slots{limit: int64(callbacks)},
		subscriptions: &slots{limit: extobjects.InstallationSyncInterests}}
}

// ContractBudget is the contract's installation bounds: 32 and 32.
func ContractBudget() *Budget { return NewBudget(32, 32) }

// IsIdle observes request and callback slots without changing anything.
// Registered subscriptions are long-lived interests, not outstanding calls.
func (b *Budget) IsIdle() bool { return b.requests.used.Load() == 0 && b.callbacks.used.Load() == 0 }

func (s *slots) take() bool {
	for {
		used := s.used.Load()
		if used >= s.limit {
			return false
		}
		if s.used.CompareAndSwap(used, used+1) {
			return true
		}
	}
}

func (s *slots) give() { s.used.Add(-1) }

func (b *Budget) take(pick func(*Budget) *slots) bool { return b == nil || pick(b).take() }
func (b *Budget) give(pick func(*Budget) *slots) {
	if b != nil {
		pick(b).give()
	}
}

func requestSlots(b *Budget) *slots      { return b.requests }
func callbackSlots(b *Budget) *slots     { return b.callbacks }
func subscriptionSlots(b *Budget) *slots { return b.subscriptions }

type open struct {
	method   extobjects.Method
	transfer *extobjects.Uuid4
	callback uint64 // 0 when none
}

type syncOpen struct {
	method       extobjects.SyncMethod
	subscription uint64 // 0 when none
}

type interest struct {
	ready, terminal bool
	last            uint64
}

// ledger is the correlation ledger of one channel generation. Both ends keep
// the same one. Every frame, sent or received, is applied before it is sent
// or queued, so a duplicate, stale, mismatched or out-of-order frame is
// refused here and can never satisfy a successor. Identifiers strictly
// increase per issuer with a remembered high-water mark, outstanding entries
// are bounded, and a request has at most one callback outstanding.
type ledger struct {
	role          Role
	limits        Caps
	budget        *Budget
	requests      map[uint64]*open
	callbacks     map[uint64]uint64 // callback id -> request id
	syncRequests  map[uint64]*syncOpen
	subscriptions map[uint64]*interest
	requestHigh   uint64
	callbackHigh  uint64
}

func newLedger(role Role, limits Caps, budget *Budget) *ledger {
	return &ledger{role: role, limits: limits, budget: budget, requests: map[uint64]*open{},
		callbacks: map[uint64]uint64{}, syncRequests: map[uint64]*syncOpen{}, subscriptions: map[uint64]*interest{}}
}

// release returns every slot this ledger holds to the installation budget.
func (l *ledger) release() {
	for range len(l.requests) + len(l.syncRequests) {
		l.budget.give(requestSlots)
	}
	for range len(l.subscriptions) {
		l.budget.give(subscriptionSlots)
	}
	for range len(l.callbacks) {
		l.budget.give(callbackSlots)
	}
	l.requests, l.syncRequests, l.subscriptions, l.callbacks = nil, nil, nil, nil
}

func counter(text string) (uint64, bool) {
	c, err := extobjects.ParseCounter(text)
	return uint64(c), err == nil
}

func (l *ledger) applyChannel(frame ChannelFrame, sending bool) (Reason, bool) {
	if frame.Sync == nil {
		return l.apply(frame.Object, sending)
	}
	f := frame.Sync
	fromRemote := (l.role == RoleRemote) == sending
	if f.Kind == extobjects.SyncNoticeKind {
		if !fromRemote {
			return ReasonDirection, false
		}
		id, ok := counter(f.SubscriptionID)
		sequence, ok2 := counter(f.Sequence)
		if !ok || !ok2 {
			return ReasonMismatch, false
		}
		in := l.subscriptions[id]
		switch {
		case in == nil:
			return ReasonUnknown, false
		case !in.ready || in.terminal:
			return ReasonBusy, false
		case sequence <= in.last:
			return ReasonOrder, false
		}
		in.last, in.terminal = sequence, f.Terminal
		return 0, true
	}
	id, ok := counter(f.RequestID)
	if !ok {
		return ReasonMismatch, false
	}
	switch f.Kind {
	case extobjects.SyncRequestKind:
		if fromRemote {
			return ReasonDirection, false
		}
		if id <= l.requestHigh {
			return ReasonOrder, false
		}
		var subscription uint64
		switch f.Call.Method {
		case extobjects.SyncSubscribe:
			if len(l.subscriptions) >= extobjects.SyncInterests {
				return ReasonCapacity, false
			}
			// Strict request order makes this id fresh without history.
			subscription = id
		case extobjects.SyncCancel:
			sub, ok := counter(f.Call.SubscriptionID)
			if !ok {
				return ReasonMismatch, false
			}
			if in := l.subscriptions[sub]; in == nil || !in.ready {
				return ReasonUnknown, false
			}
			subscription = sub
		}
		if len(l.requests)+len(l.syncRequests) >= l.limits.Requests || !l.budget.take(requestSlots) {
			return ReasonCapacity, false
		}
		if f.Call.Method == extobjects.SyncSubscribe {
			if !l.budget.take(subscriptionSlots) {
				l.budget.give(requestSlots)
				return ReasonCapacity, false
			}
			l.subscriptions[subscription] = &interest{}
		}
		l.requestHigh = id
		l.syncRequests[id] = &syncOpen{method: f.FrameMethod(), subscription: subscription}
	case extobjects.SyncResultKind:
		if !fromRemote {
			return ReasonDirection, false
		}
		o := l.syncRequests[id]
		if o == nil {
			return ReasonUnknown, false
		}
		if o.method != f.FrameMethod() {
			return ReasonMismatch, false
		}
		outcome := f.Outcome
		if outcome.Kind == extobjects.OutcomeSubscribed || outcome.Kind == extobjects.OutcomeCancelled {
			named, ok := counter(outcome.ID)
			if !ok {
				return ReasonMismatch, false
			}
			if o.subscription == 0 || named != o.subscription {
				return ReasonMismatch, false
			}
		}
		if o.subscription != 0 {
			switch {
			case o.method == extobjects.SyncSubscribe && outcome.Kind == extobjects.OutcomeSubscribed:
				in := l.subscriptions[o.subscription]
				if in == nil {
					return ReasonUnknown, false
				}
				in.ready = true
			case o.method == extobjects.SyncSubscribe,
				o.method == extobjects.SyncCancel && outcome.Kind == extobjects.OutcomeCancelled:
				delete(l.subscriptions, o.subscription)
				l.budget.give(subscriptionSlots)
			}
		}
		delete(l.syncRequests, id)
		l.budget.give(requestSlots)
	}
	return 0, true
}

// apply applies an object frame this end is sending or has received. On
// refusal nothing changes.
func (l *ledger) apply(frame extobjects.Frame, sending bool) (Reason, bool) {
	// Remote sends results, callbacks and lifecycle; the extension sends
	// requests and admissions. Receiving is the mirror image.
	fromRemote := (l.role == RoleRemote) == sending
	switch frame.(type) {
	case *extobjects.ResultFrame, *extobjects.Admit, *extobjects.OriginState:
		if !fromRemote {
			return ReasonDirection, false
		}
	default:
		if fromRemote {
			return ReasonDirection, false
		}
	}
	switch f := frame.(type) {
	case *extobjects.Request:
		id := uint64(f.RequestID)
		if id <= l.requestHigh {
			return ReasonOrder, false
		}
		if len(l.requests)+len(l.syncRequests) >= l.limits.Requests || !l.budget.take(requestSlots) {
			return ReasonCapacity, false
		}
		l.requestHigh = id
		l.requests[id] = &open{method: f.Call.Method(), transfer: callTransfer(f.Call)}
	case *extobjects.Admit:
		callback, id := uint64(f.CallbackID), uint64(f.RequestID)
		o := l.requests[id]
		if o == nil {
			return ReasonUnknown, false
		}
		if t := admitTransfer(f.Operation.Input); o.method != f.Operation.Input.Method() ||
			t != nil && (o.transfer == nil || *o.transfer != *t) {
			return ReasonMismatch, false
		}
		if o.callback != 0 {
			return ReasonBusy, false
		}
		if callback <= l.callbackHigh {
			return ReasonOrder, false
		}
		if len(l.callbacks) >= l.limits.Callbacks || !l.budget.take(callbackSlots) {
			return ReasonCapacity, false
		}
		l.callbackHigh = callback
		l.callbacks[callback] = id
		o.callback = callback
	case *extobjects.Admission:
		callback := uint64(f.CallbackID)
		owner, ok := l.callbacks[callback]
		if !ok {
			return ReasonUnknown, false
		}
		if owner != uint64(f.RequestID) {
			return ReasonMismatch, false
		}
		delete(l.callbacks, callback)
		l.budget.give(callbackSlots)
		if o := l.requests[owner]; o != nil {
			o.callback = 0
		}
	case *extobjects.ResultFrame:
		id := uint64(f.RequestID)
		o := l.requests[id]
		if o == nil {
			return ReasonUnknown, false
		}
		sameTransfer := (o.transfer == nil) == (f.TransferID == nil) &&
			(o.transfer == nil || *o.transfer == *f.TransferID)
		if o.method != f.Method || !sameTransfer {
			return ReasonMismatch, false
		}
		if o.callback != 0 {
			return ReasonBusy, false
		}
		delete(l.requests, id)
		l.budget.give(requestSlots)
	}
	return 0, true
}

func callTransfer(call extobjects.Call) *extobjects.Uuid4 {
	var id extobjects.Uuid4
	switch c := call.(type) {
	case extobjects.BeginInput:
		id = c.TransferID
	case extobjects.PartInput:
		id = c.TransferID
	case extobjects.CommitInput:
		id = c.TransferID
	case extobjects.DiscardInput:
		id = c.TransferID
	case extobjects.StatusInput:
		id = c.TransferID
	default:
		return nil
	}
	return &id
}

func admitTransfer(input extobjects.AdmitInput) *extobjects.Uuid4 {
	var id extobjects.Uuid4
	switch c := input.(type) {
	case extobjects.BeginInput:
		id = c.TransferID
	case extobjects.PartAdmit:
		id = c.TransferID
	case extobjects.CommitAdmit:
		id = c.TransferID
	case extobjects.DiscardAdmit:
		id = c.TransferID
	case extobjects.StatusInput:
		id = c.TransferID
	default:
		return nil
	}
	return &id
}
