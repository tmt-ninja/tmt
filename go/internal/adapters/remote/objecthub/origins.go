package objecthub

import wire "github.com/tmt-ninja/tmt/go/internal/extobjects"

// OwnerBinding is supplied only by the door. Current checks the captured
// session, device and grant against live state under the session check bound.
// Its error means that it cannot tell, which neither admits nor ends anything.
type OwnerBinding struct {
	DeviceID      wire.Uuid4
	GrantRevision uint64
	Current       func() (bool, error)
}

type Ticket struct {
	channel        *channel
	principal      wire.Context
	current        func() (bool, error)
	established    bool
	closeTransport func()
}

func (t *Ticket) ID() wire.Uuid4 { return t.principal.OriginID }

// Pending issues a new connection identity, never a caller-selected one.
func (s *Service) Pending(name string, owner *OwnerBinding) *Ticket {
	t := &Ticket{principal: wire.Context{Kind: wire.ContextMounted, OriginID: uuid()}}
	if owner != nil {
		if _, err := wire.ParseUuid4(owner.DeviceID.String()); err != nil || owner.GrantRevision == 0 || owner.GrantRevision > 1<<53-1 || owner.Current == nil {
			return nil
		}
		t.principal.Kind = wire.ContextOwnerSession
		t.principal.DeviceID = owner.DeviceID
		t.principal.GrantRevision = owner.GrantRevision
		t.current = owner.Current
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.find(name)
	if d == nil || !d.running() || s.origins[t.ID()] != nil {
		return nil
	}
	count := 0
	for _, other := range s.origins {
		if other.channel == d.active {
			count++
		}
	}
	if count >= d.tunnels {
		return nil
	}
	t.channel = d.active
	s.origins[t.ID()] = t
	return t
}

func (t *Ticket) BindTransport(closeTransport func()) {
	s := t.channel.service
	s.mu.Lock()
	if s.origins[t.ID()] == t && t.closeTransport == nil {
		t.closeTransport = closeTransport
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	closeTransport()
}

// Establish follows session attachment, the 101 and tunnel adoption.
func (t *Ticket) Establish() { t.transition(true) }
func (t *Ticket) Close()     { t.transition(false) }

func (t *Ticket) transition(establish bool) {
	c := t.channel
	s := c.service
	s.mu.Lock()
	if s.origins[t.ID()] != t || establish && t.established {
		s.mu.Unlock()
		return
	}
	phase := wire.OriginEstablished
	var closeTransport func()
	if establish {
		t.established = true
	} else {
		phase = wire.OriginClosed
		delete(s.origins, t.ID())
		closeTransport = t.closeTransport
	}
	if t.established {
		select {
		case c.events <- &wire.OriginState{Generation: c.bus.Generation(), OriginID: t.ID(), Phase: phase}:
		default:
			// A dropped notice would leave the peer with stale authority. Wake
			// the announcer to end the generation without waiting on frame I/O.
			c.stop()
		}
	}
	s.mu.Unlock()
	if closeTransport != nil {
		closeTransport()
	}
}

// standing returns the origin's context, or the code of its refusal: denied
// when it is gone, unavailable when its session could not be checked.
func (c *channel) standing(o wire.Origin) (wire.Context, wire.Code) {
	s := c.service
	s.mu.Lock()
	live := func() bool { d := s.find(c.ext); return d.active == c && d.running() }
	if !o.Mounted {
		ok := live()
		s.mu.Unlock()
		return wire.Context{}, denied(ok)
	}
	t := s.origins[o.ID]
	ok := t != nil && t.channel == c && t.established && live()
	s.mu.Unlock()
	if !ok {
		return wire.Context{}, wire.CodeDenied
	}
	if t.current != nil {
		if current, err := t.current(); err != nil {
			return wire.Context{}, wire.CodeUnavailable
		} else if !current {
			return wire.Context{}, wire.CodeDenied
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return t.principal, denied(s.origins[o.ID] == t && live())
}

func denied(stands bool) wire.Code {
	if stands {
		return 0
	}
	return wire.CodeDenied
}

func (s *Service) detach(c *channel) {
	s.mu.Lock()
	var closes []func()
	for id, t := range s.origins {
		if t.channel == c {
			delete(s.origins, id)
			if t.closeTransport != nil {
				closes = append(closes, t.closeTransport)
			}
		}
	}
	d := s.find(c.ext)
	if d.active == c {
		d.active = nil
		d.reason = "channel-ended"
		d.recoverLater()
		s.retired = append(s.retired, c)
		s.signal()
	}
	s.mu.Unlock()
	for _, closeTransport := range closes {
		closeTransport()
	}
}
