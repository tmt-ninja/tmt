package objecthub

import (
	"context"
	"errors"
	"net"
	"time"

	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
	"github.com/tmt-ninja/tmt/go/internal/extobjects/carrier"
)

const fastSetup = 250 * time.Millisecond

func (k mode) budget() time.Duration {
	if k == explicit {
		return 15 * time.Second
	}
	return fastSetup
}

var (
	ErrCapacity    = errors.New("object channel capacity")
	ErrUnavailable = errors.New("object channel unavailable")
	ErrBusy        = errors.New("object setup in progress")
)

type mode uint8

const (
	explicit mode = iota
	startup
	demand
	recovery
)

type flight struct {
	ctx        context.Context
	kind       mode
	demanded   bool
	done       chan struct{}
	generation wire.Uuid4
	err        error
}

func (s *Service) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Startup attempts each Local extension before door readiness. Failures are
// per-extension and do not prevent the ordinary door from serving.
func (s *Service) Startup(ctx context.Context, report func(string, error)) {
	for _, d := range s.slots {
		if _, err := s.activate(ctx, d.name, startup); err != nil && report != nil {
			report(d.name, err)
		}
	}
}

// Ensure is for validated websocket upgrades only. False means forward
// without an origin using the upgrade's original deadline.
func (s *Service) Ensure(ctx context.Context, name string) bool {
	_, err := s.activate(ctx, name, demand)
	return err == nil
}

func (s *Service) Activate(ctx context.Context, name string) (wire.Uuid4, error) {
	return s.activate(ctx, name, explicit)
}

func (s *Service) activate(ctx context.Context, name string, kind mode) (wire.Uuid4, error) {
	var zero wire.Uuid4
	ctx, cancel := context.WithTimeout(ctx, kind.budget())
	defer cancel()
	s.mu.Lock()
	d := s.find(name)
	if d == nil || ctx.Err() != nil || s.ctx.Err() != nil {
		s.mu.Unlock()
		return zero, ErrUnavailable
	}
	if kind != explicit && d.running() {
		id := d.active.bus.Generation()
		s.mu.Unlock()
		return id, nil
	}
	f := d.setup
	if kind == demand && time.Now().Before(d.cooldown) {
		s.mu.Unlock()
		return zero, ErrUnavailable
	}
	if f != nil && kind == explicit {
		s.mu.Unlock()
		return zero, ErrBusy
	}
	if f == nil {
		if s.full() {
			d.reason = "capacity"
			s.mu.Unlock()
			return zero, ErrCapacity
		}
		f = &flight{ctx: ctx, kind: kind, done: make(chan struct{})}
		d.setup = f
		s.signal()
	}
	if kind == demand {
		f.demanded = true
	}
	s.mu.Unlock()
	select {
	case <-f.done:
		if ctx.Err() != nil || s.ctx.Err() != nil {
			return zero, ErrUnavailable
		}
		return f.generation, f.err
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-s.ctx.Done():
		return zero, ErrUnavailable
	}
}

func (s *Service) full() bool {
	n := 0
	for _, d := range s.slots {
		if d.running() {
			n++
		}
		if d.setup != nil {
			n++
		}
	}
	return n >= 8
}

func (d *slot) recoverLater() {
	d.backoff = min(30*time.Second, max(time.Second, 2*d.backoff))
	d.retry = time.Now().Add(d.backoff)
}

// One worker owns setup and joining. Each slot holds at most one candidate.
// A healthy installation waits on wake alone.
func (s *Service) run() {
	for {
		s.mu.Lock()
		if len(s.retired) > 0 {
			old := s.retired[0]
			s.retired = s.retired[1:]
			s.mu.Unlock()
			old.join()
			continue
		}
		if s.ctx.Err() != nil {
			var live []*channel
			for _, d := range s.slots {
				if d.active != nil {
					live = append(live, d.active)
					d.active = nil
					d.reason = "channel-ended"
				}
				d.setup = nil
			}
			s.mu.Unlock()
			for _, c := range live {
				c.join()
			}
			return
		}
		var next, retry *slot
		for _, d := range s.slots {
			if d.setup != nil {
				next = d
				break
			}
			if !d.retry.IsZero() && (retry == nil || d.retry.Before(retry.retry)) {
				retry = d
			}
		}
		var timer <-chan time.Time
		if next == nil && retry != nil {
			switch wait := time.Until(retry.retry); {
			case wait > 0:
				timer = time.After(wait)
			case s.full():
				retry.reason = "capacity"
				retry.retry = time.Time{}
				s.mu.Unlock()
				continue
			default:
				retry.setup = &flight{ctx: s.ctx, kind: recovery, done: make(chan struct{})}
				next = retry
			}
		}
		s.mu.Unlock()
		if next != nil {
			s.setup(next, next.setup)
			continue
		}
		select {
		case <-timer:
		case <-s.wake:
		case <-s.ctx.Done():
		}
	}
}

func (s *Service) setup(d *slot, f *flight) {
	ctx, cancel := context.WithTimeout(f.ctx, f.kind.budget())
	defer cancel()
	until, _ := ctx.Deadline()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	negotiate := carrier.Negotiate
	if d.http {
		negotiate = carrier.NegotiateHTTP
	}
	var interrupt func() bool
	link, err := negotiate(until, func() (net.Conn, carrier.Offer, error) {
		if interrupt != nil {
			interrupt()
		}
		conn, err := s.connect(ctx, d.name)
		if err != nil {
			return nil, carrier.Offer{}, err
		}
		interrupt = context.AfterFunc(ctx, func() { conn.Close() })
		return conn, carrier.Offer{Host: s.host, Mount: s.mount(d.name), Generation: uuid()}, nil
	})
	if interrupt != nil {
		interrupt()
	}
	var candidate *channel
	if err == nil {
		candidate = s.newChannel(d, carrier.StartBus(link, carrier.ContractBudgets(), carrier.ContractCaps(), s.budget))
	}
	s.mu.Lock()
	d.setup = nil
	if err == nil && (ctx.Err() != nil || s.ctx.Err() != nil || !time.Now().Before(until) || candidate.bus.Fault() != nil) {
		err = ErrUnavailable
	}
	if err != nil {
		d.reason = "setup"
		if f.demanded || f.kind == recovery {
			d.cooldown = time.Now().Add(time.Second)
		}
		if f.kind == startup || f.kind == recovery || f.demanded && !d.retry.IsZero() {
			d.recoverLater()
		}
	} else {
		previous := d.active
		d.active = candidate
		d.retry, d.cooldown, d.backoff = time.Time{}, time.Time{}, 0
		candidate.start()
		f.generation = candidate.bus.Generation()
		candidate = previous
	}
	f.err = err
	close(f.done)
	s.mu.Unlock()
	if candidate != nil {
		candidate.join()
	}
}
