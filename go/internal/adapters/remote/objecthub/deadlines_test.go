package objecthub

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objects"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
)

// Drive dispatch at the first-prefix and result-write boundaries without
// relying on scheduling delays. R1 still validates each request and reply.
func TestSpentRequestsSuppressDataAndLateEffectsStayUnknown(t *testing.T) {
	p := syncPair(t, false)
	c := p.find("alpha").active
	receive := func(call wire.Call) *exchange {
		p.send(call)
		frame, _, err := c.bus.Recv(time.Now().Add(time.Second))
		check(t, err)
		return &exchange{channel: c, request: frame.(*wire.Request), ctx: c.ctx, until: time.Now().Add(-time.Second)}
	}
	b := begin(1, nil)
	for _, call := range []wire.Call{b, read(b), status(b), wire.ConfigInput{}, wire.UsageScope{}} {
		e := receive(call)
		check(t, c.serve(work{e.request, e.until}))
		r := p.next().(*wire.ResultFrame)
		want(t, r.Failure, failure(wire.CodeUnavailable))
		want(t, r.Success, nil)
	}
	u, err := c.backend.Usage(t.Context(), nil)
	check(t, err)
	want(t, u, objects.Usage{})
	eConfig := receive(wire.ConfigInput{})
	want(t, eConfig.prepare(), wire.Code(0))
	cfg, problemConfig := eConfig.perform()
	want(t, problemConfig == nil, true)
	want(t, eConfig.ask(wire.CheckpointDisclose, disclosure(cfg)), wire.CodeUnavailable)
	check(t, eConfig.reply(nil, failure(wire.CodeUnavailable)))
	want(t, p.next().(*wire.ResultFrame).Failure, failure(wire.CodeUnavailable))
	p.origin = wire.Origin{Mounted: true, ID: uuid()}
	e := receive(status(b))
	check(t, e.reply(nil, failure(wire.CodeDenied)))
	want(t, p.next().(*wire.ResultFrame).Failure, failure(wire.CodeUnavailable))
	p.origin = wire.Origin{}
	e = receive(b)
	e.until = time.Now().Add(time.Second)
	want(t, e.prepare(), wire.Code(0))
	value, problem := e.perform()
	want(t, problem == nil, true)
	e.until = time.Now().Add(-time.Second)
	check(t, e.reply(value, nil))
	r := p.next().(*wire.ResultFrame)
	want(t, r.Failure, failure(wire.CodeUnknown))
	want(t, r.Success, nil)
	c.start()
	want(t, p.ok(status(b)).(wire.Pending).Received, uint64(0))
}

func TestExpiredUnsentCallbackLeavesChannelUsable(t *testing.T) {
	f := fresh(t, objects.ContractQuotas())
	f.bounds.callback = -time.Second
	p := f.pair("alpha")
	for _, call := range []wire.Call{begin(1, nil), status(begin(1, nil)), wire.ConfigInput{}} {
		p.send(call)
		want(t, p.next().(*wire.ResultFrame).Failure, failure(wire.CodeUnavailable))
	}
	want(t, p.Snapshot()[0].State, "ready")
}

func TestUnansweredCallbackEndsGeneration(t *testing.T) {
	f := fresh(t, objects.ContractQuotas())
	f.bounds.callback = 500 * time.Millisecond
	p := f.pair("alpha")
	b := begin(1, nil)
	p.send(b)
	for _, boundary := range []wire.Checkpoint{wire.CheckpointAcquire, wire.CheckpointEffect} {
		a := p.next().(*wire.Admit)
		want(t, a.Boundary, boundary)
		p.answer(a, wire.DecisionAllow)
	}
	want(t, p.next().(*wire.Admit).Boundary, wire.CheckpointDisclose)
	_, _, err := p.bus.Recv(time.Now().Add(3 * time.Second))
	want(t, err != nil && p.bus.Fault() != nil, true)
	p = p.pair("alpha")
	want(t, p.usage().ActiveUploads, uint32(1))
	want(t, p.ok(status(b)).(wire.Pending).Received, uint64(0))
}

func TestCancelledSetupCannotInstallLateCandidate(t *testing.T) {
	f := fresh(t, objects.ContractQuotas())
	ctx, cancel := context.WithCancel(t.Context())
	started := make(chan struct{})
	resume := make(chan struct{})
	base := f.connect
	f.connect = func(ctx context.Context, name string) (net.Conn, error) {
		close(started)
		<-resume
		return base(ctx, name)
	}
	done := make(chan bool, 1)
	go func() { done <- f.Ensure(ctx, "alpha") }()
	<-started
	cancel()
	want(t, <-done, false)
	close(resume)
	check(t, f.Close())
	want(t, f.Pending("alpha", nil) == nil, true)
}

func TestOverflowingOriginNoticesClosesGeneration(t *testing.T) {
	p := syncPair(t, false)
	c := p.find("alpha").active
	want(t, cap(c.events), 32)
	for range 16 {
		ticket := p.Pending("alpha", nil)
		ticket.Establish()
		ticket.Close()
	}
	want(t, c.ctx.Err(), nil)
	ticket := p.Pending("alpha", nil)
	ticket.Establish()
	want(t, c.ctx.Err(), context.Canceled)
	want(t, p.Pending("alpha", nil) == nil, true)
}
