package objecthub

import (
	"context"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objects"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
)

func (p *peer) notice(ticket *Ticket, phase wire.OriginPhase) {
	p.t.Helper()
	want(p.t, p.next(), &wire.OriginState{Generation: p.bus.Generation(), OriginID: ticket.ID(), Phase: phase})
}
func (p *peer) tab(owner *OwnerBinding) *Ticket {
	p.t.Helper()
	ticket := p.Pending(p.name, owner)
	if ticket == nil {
		p.t.Fatal("missing ticket")
	}
	ticket.Establish()
	p.notice(ticket, wire.OriginEstablished)
	p.origin = wire.Origin{Mounted: true, ID: ticket.ID()}
	return ticket
}

func TestUnestablishedOriginIsDeniedBeforeAnyCallback(t *testing.T) {
	b := begin(1, []byte("x"))
	for _, p := range []*peer{running(t), syncPair(t, true)} {
		p.origin = wire.Origin{Mounted: true, ID: uuid()}
		calls := []wire.Call{wire.ConfigInput{}, b, status(b), part(b, 0, []byte("x")), commit(b), discard(b), read(b), wire.NamespaceInput{Namespace: b.Namespace}, wire.UsageScope{}}
		if p.bus.Supports(wire.MethodMintRead) {
			calls = append(calls, wire.MintReadInput{Object: wire.Retained{Namespace: b.Namespace, OpaqueKey: b.OpaqueKey, PayloadSHA256: b.PayloadSHA256, PayloadBytes: b.PayloadBytes, Policy: b.Policy}})
		} else {
			calls = append(calls, wire.ListInput{Namespace: b.Namespace, Limit: 1}, wire.RemoveInput{Namespace: b.Namespace, OpaqueKey: b.OpaqueKey, PayloadSHA256: b.PayloadSHA256, PayloadBytes: b.PayloadBytes})
		}
		for _, call := range calls {
			p.send(call)
			r := p.next().(*wire.ResultFrame)
			want(t, r.Method, call.Method())
			want(t, r.Failure, failure(wire.CodeDenied))
		}
		p.origin = wire.Origin{}
		want(t, p.usage(), wire.Usage{})
	}
}

func TestOnlyEstablishedOriginsOnTheCurrentGenerationCanCall(t *testing.T) {
	f := fresh(t, objects.ContractQuotas())
	want(t, f.Pending("alpha", nil) == nil, true)
	p := f.pair("alpha")
	want(t, p.Pending("other", nil) == nil, true)
	pending := p.Pending("alpha", nil)
	p.origin = wire.Origin{Mounted: true, ID: pending.ID()}
	p.send(wire.ConfigInput{})
	want(t, p.next().(*wire.ResultFrame).Failure, failure(wire.CodeDenied))
	pending.Close()
	pending.Establish()
	closed := false
	pending.BindTransport(func() { closed = true })
	want(t, closed, true)
	first := p.tab(nil)
	first.Establish()
	second := p.tab(nil)
	want(t, first.ID() != second.ID(), true)
	first.Close()
	first.Close()
	p.notice(first, wire.OriginClosed)
	r := p.request(wire.ConfigInput{}, func(a *wire.Admit) wire.Decision {
		want(t, a.Context, wire.Context{Kind: wire.ContextMounted, OriginID: second.ID()})
		return wire.DecisionAllow
	})
	want(t, r.Success.(wire.ConfigResult).Limits, wire.Limits{Bounds: wire.TransferBounds{PayloadBytes: objects.MaxPayloadBytes, ChunkBytes: objects.ChunkBytes}})
	p.origin.ID = first.ID()
	p.fails(wire.ConfigInput{}, wire.CodeDenied)
	done := make(chan struct{})
	second.BindTransport(func() { close(done) })
	next := p.pair("alpha")
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("transport not closed")
	}
	next.origin = wire.Origin{Mounted: true, ID: second.ID()}
	next.fails(wire.ConfigInput{}, wire.CodeDenied)
	next.origin = wire.Origin{}
	want(t, next.ok(wire.ConfigInput{}).(wire.ConfigResult).Limits.Local, true)
}

func TestOwnerRecoveryFollowsDeviceAndAnonymousRecoveryEndsWithTab(t *testing.T) {
	p := running(t)
	owner := OwnerBinding{DeviceID: uuid(), GrantRevision: 1, Current: func() (bool, error) { return true, nil }}
	tab := p.tab(&owner)
	b := begin(5, []byte("x"))
	r := p.request(wire.ConfigInput{}, func(a *wire.Admit) wire.Decision {
		want(t, a.Context, wire.Context{Kind: wire.ContextOwnerSession, OriginID: tab.ID(), DeviceID: owner.DeviceID, GrantRevision: 1})
		return wire.DecisionAllow
	})
	want(t, r.Success.(wire.ConfigResult).Limits.Local, false)
	p.ok(b)
	tab.Close()
	p.notice(tab, wire.OriginClosed)
	owner.GrantRevision++
	p.tab(&owner)
	want(t, p.ok(status(b)).(wire.Pending).Received, uint64(0))
	p.ok(part(b, 0, []byte("x")))
	want(t, p.ok(commit(b)), stored(b))
	owner.DeviceID = uuid()
	p.tab(&owner)
	unseen := wire.StateResult{State: wire.StateNotObserved}
	want(t, p.ok(status(b)), unseen)
	p.fails(commit(b), wire.CodeUnavailable)
	anon := p.tab(nil)
	want(t, p.ok(status(b)), unseen)
	x := begin(6, nil)
	p.ok(x)
	anon.Close()
	p.notice(anon, wire.OriginClosed)
	p.tab(nil)
	want(t, p.ok(status(x)), unseen)
	p.fails(commit(x), wire.CodeUnavailable)
	for _, call := range []wire.Call{wire.NamespaceInput{Namespace: b.Namespace}, wire.UsageScope{}} {
		p.send(call)
		want(t, p.next().(*wire.ResultFrame).Failure, failure(wire.CodeDenied))
	}
	p.origin = wire.Origin{}
	want(t, p.ok(status(x)), unseen)
	want(t, p.ok(status(b)), unseen)
	want(t, p.usage().ActiveUploads, uint32(1))
}

// Only a session known to have ended is denied. One that could not be checked
// in time is unavailable, so its browser asks again. Neither gets anything.
func TestGrantRevocationSuppressesOwnerDisclosure(t *testing.T) {
	t.Run("revoked", func(t *testing.T) { endsDisclosure(t, nil, wire.CodeDenied) })
	t.Run("not checked in time", func(t *testing.T) { endsDisclosure(t, errors.New("busy"), wire.CodeUnavailable) })
}

func endsDisclosure(t *testing.T, unknown error, refusal wire.Code) {
	p := running(t)
	payload := begin(77, []byte("x"))
	p.upload(payload, []byte("x"))
	var live atomic.Bool
	owner := OwnerBinding{DeviceID: uuid(), GrantRevision: 1, Current: func() (bool, error) {
		_ = p.Snapshot() // No registry lock across a session check.
		if live.Load() {
			return true, nil
		}
		return false, unknown
	}}
	p.tab(&owner)
	p.fails(wire.ConfigInput{}, refusal)
	var n byte
	for _, step := range []wire.Checkpoint{wire.CheckpointAcquire, wire.CheckpointEffect, wire.CheckpointDisclose} {
		n++
		b := begin(n, nil)
		for _, call := range []wire.Call{wire.ConfigInput{}, status(b), read(payload), b} {
			if !call.Method().Mutates() && step == wire.CheckpointEffect {
				continue
			}
			live.Store(true)
			r := p.request(call, func(a *wire.Admit) wire.Decision {
				if a.Boundary == step {
					live.Store(false)
				}
				return wire.DecisionAllow
			})
			code := refusal
			if call.Method().Mutates() && step == wire.CheckpointDisclose {
				code = wire.CodeUnknown
			}
			want(t, r.Failure, failure(code))
			want(t, r.Success, nil)
		}
	}
	p.origin = wire.Origin{}
	want(t, p.usage().ActiveUploads, uint32(1))
}

func TestClosingOriginFencesInFlightDisclosure(t *testing.T) {
	for _, mutation := range []bool{false, true} {
		p := running(t)
		payload := begin(77, []byte("x"))
		p.upload(payload, []byte("x"))
		tab := p.tab(nil)
		var call wire.Call = read(payload)
		if mutation {
			call = begin(1, nil)
		}
		p.send(call)
		for {
			a := p.next().(*wire.Admit)
			if a.Boundary == wire.CheckpointDisclose {
				tab.Close()
				p.notice(tab, wire.OriginClosed)
				p.answer(a, wire.DecisionAllow)
				break
			}
			p.answer(a, wire.DecisionAllow)
		}
		code := wire.CodeDenied
		if mutation {
			code = wire.CodeUnknown
		}
		want(t, p.next().(*wire.ResultFrame).Failure, failure(code))
	}
}

func TestChannelLossClosesTabsAndDemandReopensWithFreshOrigins(t *testing.T) {
	f := fresh(t, objects.ContractQuotas())
	want(t, f.Ensure(t.Context(), "other"), false)
	start := make(chan bool, 2)
	go func() { start <- f.Ensure(t.Context(), "alpha") }()
	p := f.accept("alpha")
	want(t, <-start, true)
	want(t, f.Ensure(t.Context(), "alpha"), true)
	want(t, f.Snapshot()[0], Status{Extension: "alpha", State: "ready"})
	tab := p.tab(nil)
	closed := make(chan struct{})
	tab.BindTransport(func() { close(closed) })
	p.bus.Close()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("lost channel retained tab")
	}
	want(t, f.Pending("alpha", nil) == nil, true)
	want(t, f.Snapshot()[0].Reason, "channel-ended")
	go func() { start <- f.Ensure(t.Context(), "alpha") }()
	other := f.accept("alpha")
	want(t, <-start, true)
	want(t, other.bus.Generation() != p.bus.Generation(), true)
	other.origin = p.origin
	other.fails(wire.ConfigInput{}, wire.CodeDenied)
}

func TestConcurrentSetupSharesOneCandidateAndStopsOnShutdown(t *testing.T) {
	for _, shutdown := range []bool{false, true} {
		f := fresh(t, objects.ContractQuotas())
		done := make(chan bool, 2)
		go func() { done <- f.Ensure(t.Context(), "alpha") }()
		var conn net.Conn
		select {
		case conn = <-f.incoming:
		case <-time.After(3 * time.Second):
			t.Fatal("no candidate")
		}
		t.Cleanup(func() { conn.Close() })
		check(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
		f.mu.Lock()
		candidate := f.find("alpha").setup
		f.mu.Unlock()
		if candidate == nil {
			t.Fatal("candidate ended before concurrent setup")
		}
		want(t, f.Snapshot()[0].State, "starting")
		idle, err := f.WhileIdle(t.Context(), func() { t.Fatal("restart during activation") })
		check(t, err)
		want(t, idle, false)
		_, err = f.Activate(t.Context(), "alpha")
		want(t, err, ErrBusy)
		go func() { done <- f.Ensure(t.Context(), "alpha") }()
		if shutdown {
			check(t, f.Close())
		}
		for range 2 {
			want(t, <-done, false)
		}
		// Both Ensure callers can time out before the worker closes its
		// failed handshake. Reading earlier can accept the blocked offer.
		select {
		case <-candidate.done:
		case <-time.After(3 * time.Second):
			t.Fatal("candidate teardown did not complete")
		}
		var buf [1]byte
		n, err := conn.Read(buf[:])
		want(t, n, 0)
		want(t, err, io.EOF)
		want(t, f.Ensure(t.Context(), "alpha"), false)
		want(t, f.Pending("alpha", nil) == nil, true)
	}
}

func TestStartupRetriesLateExtensionWithCappedExponentialBackoff(t *testing.T) {
	f := fresh(t, objects.ContractQuotas())
	base := f.connect
	var attempts atomic.Int32
	f.connect = func(ctx context.Context, name string) (net.Conn, error) {
		if attempts.Add(1) == 1 {
			return nil, ErrUnavailable
		}
		return base(ctx, name)
	}
	_, err := f.activate(t.Context(), "alpha", startup)
	want(t, err != nil, true)
	p := f.accept("alpha")
	p.ok(wire.ConfigInput{})
	want(t, attempts.Load(), int32(2))
	p.bus.Close()
	reopened := f.accept("alpha")
	want(t, reopened.bus.Generation() != p.bus.Generation(), true)
	reopened.ok(wire.ConfigInput{})
	want(t, attempts.Load(), int32(3))
	check(t, f.Close())
	want(t, f.Ensure(t.Context(), "alpha"), false)
	want(t, attempts.Load(), int32(3))
	want(t, explicit.budget(), 15*time.Second)
	want(t, startup.budget(), 250*time.Millisecond)
	want(t, demand.budget(), 250*time.Millisecond)
	d := slot{}
	for _, seconds := range []int{1, 2, 4, 8, 16, 30, 30} {
		before := time.Now()
		d.recoverLater()
		want(t, d.backoff, time.Duration(seconds)*time.Second)
		want(t, d.retry.Before(before.Add(d.backoff)) || d.retry.After(time.Now().Add(d.backoff)), false)
	}
}

func TestSixteenTicketsAreIsolatedAndBounded(t *testing.T) {
	p := running(t)
	owner := OwnerBinding{DeviceID: uuid(), GrantRevision: 3, Current: func() (bool, error) { return true, nil }}
	tabs := make([]*Ticket, 16)
	for i := range tabs {
		tabs[i] = p.tab(&owner)
	}
	want(t, p.Pending("alpha", &owner) == nil, true)
	for _, tab := range tabs[:2] {
		p.origin.ID = tab.ID()
		r := p.request(wire.ConfigInput{}, func(a *wire.Admit) wire.Decision {
			want(t, a.Context.OriginID, tab.ID())
			want(t, a.Context.DeviceID, owner.DeviceID)
			return wire.DecisionAllow
		})
		want(t, r.Failure == nil, true)
		tab.Close()
		p.notice(tab, wire.OriginClosed)
		p.fails(wire.ConfigInput{}, wire.CodeDenied)
	}
	p.tab(&owner)
}
