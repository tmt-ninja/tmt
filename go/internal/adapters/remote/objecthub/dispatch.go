package objecthub

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objects"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
	"github.com/tmt-ninja/tmt/go/internal/extobjects/carrier"
)

type work struct {
	request  *wire.Request
	deadline time.Time
}

type channel struct {
	service *Service
	ext     string
	backend objects.Handle
	bus     *carrier.Bus
	ctx     context.Context
	stop    context.CancelFunc
	workers sync.WaitGroup
	endOnce sync.Once
	queue   chan work
	events  chan *wire.OriginState
	// Serialize allocation through SendUntil, never through the decision.
	issue   sync.Mutex
	last    wire.Counter
	mu      sync.Mutex
	waiting map[wire.Counter]chan wire.Decision
}

func (s *Service) newChannel(d *slot, bus *carrier.Bus) *channel {
	ctx, cancel := context.WithCancel(s.ctx)
	return &channel{
		service: s, ext: d.name, backend: d.backend, bus: bus, ctx: ctx, stop: cancel,
		queue:   make(chan work, carrier.ContractCaps().Requests),
		events:  make(chan *wire.OriginState, 2*d.tunnels),
		waiting: make(map[wire.Counter]chan wire.Decision),
	}
}

func (c *channel) start() {
	c.workers.Go(c.dispatch)
	c.workers.Go(c.announce)
	for range 2 {
		c.workers.Go(c.worker)
	}
}

func (c *channel) end() {
	c.endOnce.Do(func() {
		c.stop()
		c.service.detach(c)
		c.bus.Close()
	})
}

func (c *channel) join() {
	c.end()
	c.workers.Wait()
}

// This is the only receiver. Decisions cannot be stuck behind requests
// waiting for the two workers. R1 bounds all outstanding requests.
func (c *channel) dispatch() {
	defer c.end()
	for c.ctx.Err() == nil {
		frame, first, err := c.bus.Recv(time.Time{})
		if err != nil {
			return
		}
		switch x := frame.(type) {
		case *wire.Request:
			select {
			case c.queue <- work{x, first.Add(c.service.bounds.request)}:
			case <-c.ctx.Done():
				return
			}
		case *wire.Admission:
			c.mu.Lock()
			answer := c.waiting[x.CallbackID]
			c.mu.Unlock()
			if answer == nil {
				return
			}
			answer <- x.Decision
		}
	}
}

func (c *channel) announce() {
	defer c.end()
	for {
		select {
		case <-c.ctx.Done():
			return
		case event := <-c.events:
			if c.bus.Send(event) != nil {
				return
			}
		}
	}
}

func (c *channel) worker() {
	defer c.end()
	for {
		select {
		case <-c.ctx.Done():
			return
		case w := <-c.queue:
			if c.ctx.Err() != nil || c.serve(w) != nil {
				return
			}
		}
	}
}

func (c *channel) serve(w work) error {
	ctx, cancel := context.WithDeadline(c.ctx, w.deadline)
	defer cancel()
	e := exchange{channel: c, request: w.request, ctx: ctx, until: w.deadline}
	value, problem := e.execute()
	return e.reply(value, problem)
}

func (e *exchange) reply(value wire.Success, problem *wire.ErrorCode) error {
	c := e.channel
	if c.ctx.Err() != nil {
		return c.ctx.Err()
	}
	result := &wire.ResultFrame{
		Generation: c.bus.Generation(), RequestID: e.request.RequestID,
		Method: e.request.Call.Method(), TransferID: transferID(e.request.Call),
		Success: value, Failure: problem,
	}
	err := c.bus.SendUntil(result, e.until)
	if c.unsent(err) {
		result.Success = nil
		result.Failure = failure(e.spent())
		return c.bus.Send(result)
	}
	return err
}

// Only a timeout before carrier admission can leave the channel usable.
func (c *channel) unsent(err error) bool {
	var fault *carrier.Fault
	return errors.As(err, &fault) && fault.Kind == carrier.FaultTimeout && fault.Stage == carrier.StageWrite && c.bus.Fault() == nil
}

func (e *exchange) spent() wire.Code {
	if e.invoked {
		return wire.CodeUnknown
	}
	return wire.CodeUnavailable
}

func (e *exchange) refuse(code wire.Code) (wire.Success, *wire.ErrorCode) {
	if e.invoked {
		code = wire.CodeUnknown
	}
	return nil, failure(code)
}

func (e *exchange) execute() (wire.Success, *wire.ErrorCode) {
	if e.ctx.Err() != nil {
		return e.refuse(wire.CodeUnavailable)
	}
	var code wire.Code
	if e.principal, code = e.standing(e.request.Origin); code != 0 {
		return e.refuse(code)
	}
	if code := e.prepare(); code != 0 {
		return e.refuse(code)
	}
	if e.expiry != 0 {
		ctx, cancel := context.WithDeadline(e.ctx, e.until)
		defer cancel()
		e.ctx = ctx
	}
	if code := e.ask(wire.CheckpointAcquire, nil); code != 0 {
		return e.refuse(code)
	}
	if e.request.Call.Method().Mutates() {
		if code := e.ask(wire.CheckpointEffect, nil); code != 0 {
			return e.refuse(code)
		}
	}
	if code := e.fence(); code != 0 {
		return e.refuse(code)
	}
	value, problem := e.perform()
	if code := e.fence(); code != 0 {
		return e.refuse(code)
	}
	if problem != nil {
		return nil, problem
	}
	if e.invoked && transferID(e.request.Call) != nil {
		// A sibling request may have advanced the same original already.
		t, err := e.backend.Status(e.ctx, e.intent)
		if err != nil || project(t, e.request.Call.Method()) != value {
			return e.refuse(wire.CodeUnknown)
		}
		e.observed = &t
	}
	if code := e.ask(wire.CheckpointDisclose, disclosure(value)); code != 0 {
		return e.refuse(code)
	}
	if problem := e.current(value); problem != nil {
		return nil, problem
	}
	if code := e.fence(); code != 0 {
		return e.refuse(code)
	}
	if mint, ok := value.(wire.MintedRead); ok && !e.service.insert(e, mint) {
		return e.refuse(wire.CodeUnavailable)
	}
	return value, nil
}

func (e *exchange) ask(boundary wire.Checkpoint, d wire.Disclosure) wire.Code {
	if code := e.fence(); code != 0 {
		return code
	}
	until := time.Now().Add(e.service.bounds.callback)
	if e.until.Before(until) {
		until = e.until
	}
	answer := make(chan wire.Decision, 1)
	e.issue.Lock()
	e.last++
	id := e.last
	e.mu.Lock()
	e.waiting[id] = answer
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.waiting, id)
		e.mu.Unlock()
	}()
	err := e.bus.SendUntil(&wire.Admit{Generation: e.bus.Generation(), RequestID: e.request.RequestID, CallbackID: id, Context: e.principal, Boundary: boundary, Operation: wire.Operation{Input: e.input, Disclosure: d}}, until)
	e.issue.Unlock()
	if err != nil {
		if !e.unsent(err) {
			e.end()
		}
		return wire.CodeUnavailable
	}
	timer := time.NewTimer(time.Until(until))
	defer timer.Stop()
	select {
	case <-e.channel.ctx.Done():
		return wire.CodeUnavailable
	case <-timer.C:
		// No result is legal while a sent callback is outstanding.
		e.end()
		return wire.CodeUnavailable
	case decision := <-answer:
		switch decision {
		case wire.DecisionAllow:
			return 0
		case wire.DecisionDeny:
			return wire.CodeDenied
		default:
			return wire.CodeUnavailable
		}
	}
}
