// Package objectchannel serves Colab's side of the private Remote object
// channel. A client belongs to one generation and cannot follow a reconnect.
package objectchannel

import (
	"context"
	"errors"
	"sync"
	"time"

	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
	"github.com/tmt-ninja/tmt/go/internal/extobjects/carrier"
)

var (
	ErrUnavailable = errors.New("object channel unavailable")
	ErrDenied      = errors.New("object request denied")
	ErrInvalid     = errors.New("invalid attachment")
	ErrUnknown     = errors.New("object effect unknown")
	ErrGone        = errors.New("upload expired or discarded")
	ErrStale       = errors.New("attachment base changed")
)

type Refusal struct{ Failure wire.ErrorCode }

// Full reports that the store has no room, for one page or for all of them.
func Full(err error) (page, atAll bool) {
	var r Refusal
	if !errors.As(err, &r) || r.Failure.Code != wire.CodeCapacity {
		return false, false
	}
	return r.Failure.Limit == wire.LimitNamespaceBytes || r.Failure.Limit == wire.LimitNamespaceEntries, true
}

func (r Refusal) Error() string { return "object request refused" }
func (r Refusal) Unwrap() error {
	switch r.Failure.Code {
	case wire.CodeDenied:
		return ErrDenied
	case wire.CodeInvalid:
		return ErrInvalid
	case wire.CodeUnknown:
		return ErrUnknown
	case wire.CodeUnavailable:
		return ErrUnavailable
	}
	return nil
}

type event struct {
	frame wire.Frame
	first time.Time
}

// Client.Run is the socket worker's sole receive loop. Each caller handles
// its own callbacks while waiting for the result. A slow authority check
// cannot prevent the receiver from dispatching an unrelated result.
type Client struct {
	bus       *carrier.Bus
	send      sync.Mutex
	next      wire.Counter
	mu        sync.Mutex
	pending   map[wire.Counter]chan event
	origins   map[wire.Uuid4]bool
	permits   map[wire.Uuid4]permit
	changed   chan struct{}
	done      chan struct{}
	once      sync.Once
	callbacks chan struct{}
}

func New(link *carrier.Link) (*Client, error) {
	if link == nil || link.Role() != carrier.RoleExtension {
		return nil, ErrUnavailable
	}
	return &Client{
		bus:     carrier.StartBus(link, carrier.ContractBudgets(), carrier.ContractCaps(), nil),
		pending: make(map[wire.Counter]chan event), origins: make(map[wire.Uuid4]bool),
		permits: make(map[wire.Uuid4]permit),
		changed: make(chan struct{}), done: make(chan struct{}), callbacks: make(chan struct{}, 2),
	}, nil
}

func (c *Client) Close() {
	c.once.Do(func() {
		close(c.done)
		c.mu.Lock()
		clear(c.permits)
		clear(c.origins)
		c.mu.Unlock()
		c.send.Lock()
		c.bus.Close()
		c.send.Unlock()
	})
}

func (c *Client) active() bool {
	select {
	case <-c.done:
		return false
	default:
		return c.bus.Fault() == nil
	}
}

func (c *Client) standing(origin wire.Origin) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.active() && (!origin.Mounted || c.origins[origin.ID])
}

func (c *Client) WaitOrigin(ctx context.Context, id wire.Uuid4) error {
	for {
		c.mu.Lock()
		ok, changed := c.origins[id], c.changed
		c.mu.Unlock()
		if !c.active() || ctx.Err() != nil {
			return ErrUnavailable
		}
		if ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return ErrUnavailable
		case <-c.done:
			return ErrUnavailable
		case <-changed:
		}
	}
}

func (c *Client) Run() error {
	defer c.Close()
	for {
		frame, first, err := c.bus.Recv(time.Time{})
		if err != nil {
			return err
		}
		var id wire.Counter
		switch f := frame.(type) {
		case *wire.OriginState:
			c.mu.Lock()
			if f.Phase == wire.OriginEstablished {
				if len(c.origins) >= 16 {
					c.mu.Unlock()
					return ErrUnavailable
				}
				c.origins[f.OriginID] = true
			} else {
				delete(c.origins, f.OriginID)
			}
			close(c.changed)
			c.changed = make(chan struct{})
			c.mu.Unlock()
			continue
		case *wire.Admit:
			id = f.RequestID
		case *wire.ResultFrame:
			id = f.RequestID
		default:
			return ErrUnavailable
		}
		c.mu.Lock()
		ch := c.pending[id]
		c.mu.Unlock()
		// R1 allows one outstanding callback per request, and no result
		// until its decision. A full mailbox therefore signals lost correlation.
		select {
		case ch <- event{frame, first}:
		default:
			return ErrUnavailable
		}
	}
}

// Binding comes from the actual accepted peer. A reader ticket always
// disables writes, including when the peer also supplied an owner cookie.
type Binding struct {
	Context wire.Context
	Reader  bool
}

func (b Binding) origin() wire.Origin {
	return wire.Origin{Mounted: b.Context.Kind != wire.ContextLocalExtension, ID: b.Context.OriginID}
}

// Check must re-open current authority, scope and target from the admitted
// Colab peer. It runs before the call, on each callback and before release.
type Check func(context.Context) error

type request struct {
	binding Binding
	call    wire.Call
	input   wire.AdmitInput
	receipt *wire.Committed
	check   Check
}

func (r request) current(ctx context.Context, c *Client) error {
	if ctx.Err() != nil || !c.standing(r.binding.origin()) {
		return ErrUnavailable
	}
	if r.check == nil || r.binding.Context.Kind == wire.ContextMounted && !r.binding.Reader || r.binding.Reader && r.call.Method().Mutates() {
		return ErrDenied
	}
	if err := r.check(ctx); err != nil {
		return err
	}
	if ctx.Err() != nil || !c.standing(r.binding.origin()) {
		return ErrUnavailable
	}
	return nil
}

func (c *Client) issue(ctx context.Context, r request, until time.Time) (wire.Counter, chan event, error) {
	c.send.Lock()
	defer c.send.Unlock()
	if !c.active() || ctx.Err() != nil {
		return 0, nil, ErrUnavailable
	}
	c.mu.Lock()
	if len(c.pending) >= carrier.ContractCaps().Requests {
		c.mu.Unlock()
		return 0, nil, ErrUnavailable
	}
	c.next++
	id := c.next
	ch := make(chan event, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	if err := c.bus.SendUntil(&wire.Request{Generation: c.bus.Generation(), RequestID: id, Origin: r.binding.origin(), Call: r.call}, until); err != nil {
		c.forget(id)
		return 0, nil, err
	}
	return id, ch, nil
}

func (c *Client) forget(id wire.Counter) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

func (r request) matches(a *wire.Admit) bool {
	if a.Context != r.binding.Context || !sameInput(a.Operation.Input, r.input) {
		return false
	}
	switch d := a.Operation.Disclosure.(type) {
	case wire.DisclosedReceipt:
		return r.receipt != nil && wire.Committed(d) == *r.receipt
	case wire.DisclosedBytes:
		x, ok := r.call.(wire.ReadInput)
		return ok && x.Offset == d.Offset && x.Count == d.Length
	}
	return true
}

func sameInput(got, want wire.AdmitInput) bool {
	switch x := want.(type) {
	case wire.UsageScope:
		y, ok := got.(wire.UsageScope)
		return ok && equalKey(x.Namespace, y.Namespace)
	case wire.ListInput:
		y, ok := got.(wire.ListInput)
		return ok && x.Namespace == y.Namespace && x.Limit == y.Limit && equalKey(x.After, y.After)
	}
	return got == want
}
func equalKey(x, y *wire.Bytes32) bool { return x == y || x != nil && y != nil && *x == *y }

// refused reports whether a check's error is an answer. Any other error is a
// check that failed to finish, which says nothing about access.
func refused(err error) bool { return errors.Is(err, ErrDenied) || errors.Is(err, ErrStale) }

func (c *Client) answer(ctx context.Context, r request, a *wire.Admit, first time.Time, ordered bool) (wire.Decision, error) {
	ctx, cancel := context.WithDeadline(ctx, first.Add(5*time.Second))
	defer cancel()
	until, _ := ctx.Deadline()
	select {
	case <-ctx.Done():
		return 0, ErrUnavailable
	case <-c.done:
		return 0, ErrUnavailable
	case c.callbacks <- struct{}{}:
	}
	defer func() { <-c.callbacks }()
	decision := wire.DecisionDeny
	if ordered && r.matches(a) {
		switch err := r.current(ctx, c); {
		case err == nil:
			decision = wire.DecisionAllow
		case !refused(err):
			decision = wire.DecisionUnavailable
		}
	}
	c.send.Lock()
	defer c.send.Unlock()
	if !c.active() || ctx.Err() != nil {
		return 0, ErrUnavailable
	}
	if !c.standing(r.binding.origin()) {
		decision = wire.DecisionDeny
	}
	return decision, c.bus.SendUntil(&wire.Admission{Generation: c.bus.Generation(), RequestID: a.RequestID, CallbackID: a.CallbackID, Decision: decision}, until)
}

func (c *Client) do(ctx context.Context, r request) (wire.Success, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := r.current(ctx, c); err != nil {
		return nil, err
	}
	until, _ := ctx.Deadline()
	id, ch, err := c.issue(ctx, r, until)
	if err != nil {
		return nil, err
	}
	defer c.forget(id)
	effect, denied := false, false
	var disclosure wire.Disclosure
	expected := wire.CheckpointAcquire
	lost := func() (wire.Success, error) {
		if effect {
			return nil, ErrUnknown
		}
		return nil, ErrUnavailable
	}
	for {
		select {
		case <-ctx.Done():
			// A late decision cannot be reassigned. End the entire generation.
			c.Close()
			return lost()
		case <-c.done:
			return lost()
		case ev := <-ch:
			switch x := ev.frame.(type) {
			case *wire.Admit:
				d, err := c.answer(ctx, r, x, ev.first, !denied && disclosure == nil && x.Boundary == expected)
				expected = wire.CheckpointDisclose
				if x.Boundary == wire.CheckpointAcquire && r.call.Method().Mutates() {
					expected = wire.CheckpointEffect
				}
				if x.Boundary == wire.CheckpointEffect && d == wire.DecisionAllow {
					effect = true
				}
				if err != nil {
					c.Close()
					return lost()
				}
				if d != wire.DecisionAllow {
					denied = true
				}
				if x.Boundary == wire.CheckpointDisclose {
					disclosure = x.Operation.Disclosure
				}
			case *wire.ResultFrame:
				if r.current(ctx, c) != nil {
					return lost()
				}
				if x.Failure != nil {
					return nil, Refusal{*x.Failure}
				}
				if denied || !approved(disclosure, x.Success) || r.call.Method().Mutates() && !effect {
					return lost()
				}
				return x.Success, nil
			}
		}
	}
}

// The frame codec checks method shape. Bind the actual response to the
// projection that this caller admitted, including the optional expiry value.
func approved(d wire.Disclosure, s wire.Success) bool {
	switch x := s.(type) {
	case wire.Pending:
		y, ok := d.(wire.DisclosedStatus)
		a, b := x.ExpiresAtMs, y.ExpiresAtMs
		return ok && x.NextIndex == y.NextIndex && x.Received == y.Received && (a == b || a != nil && b != nil && *a == *b)
	case wire.Progress:
		return d == wire.DisclosedProgress(x)
	case wire.Committed:
		return d == wire.DisclosedReceipt(x)
	case wire.StateResult:
		return d == wire.DisclosedTerminal(x)
	case wire.ConfigResult:
		return d == wire.DisclosedConfig{Local: x.Limits.Local}
	case wire.Listing:
		return d == wire.DisclosedListed{Count: uint32(len(x.Entries))}
	case wire.UsageResult:
		return d == wire.DisclosedUsage(x)
	case wire.Removed:
		return d == wire.DisclosedRemoved{}
	case wire.MintedRead:
		return d == wire.DisclosedMintedRead{}
	case wire.ReadResult:
		return d == wire.DisclosedBytes{Offset: x.Offset, Length: uint32(x.Bytes.Len())}
	}
	return false
}
