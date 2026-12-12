package carrier

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/extobjects"
)

// The inbound queue holds the contract's eight frames and 524,288 body bytes.
const (
	queueFrames = 8
	queueBytes  = 8 * 65_536
)

// Bus is the owned driver of one opened channel: one reader goroutine that
// keeps reading while consumers wait, a bounded inbound queue, serialized
// bounded writes, and a close that waits for the reader and releases the
// socket. No frame starts a goroutine. A frame is checked against direction
// and the correlation ledger before it is queued or written. A refusal of
// something this end tried to send is returned and nothing is sent; a refusal
// of something received, a framing violation, a stalled or failed write or
// the end of the stream is final: the first such fault is kept, the socket is
// shut down and every later call reports it.
type Bus struct {
	role       Role
	version    uint8
	generation extobjects.Uuid4
	budgets    Budgets
	stop       atomic.Bool

	mu      sync.Mutex
	changed *sync.Cond
	frames  []queued
	bytes   int
	fault   *Fault

	ledgerMu sync.Mutex
	ledger   *ledger
	writeMu  sync.Mutex
	writer   *writer
	done     chan struct{}
	closing  sync.Once
}

type queued struct {
	frame Stamped
	size  int
}

// StartBus starts driving link. limits bound this channel's outstanding
// entries, budget those shared with the installation's other channels.
func StartBus(link *Link, budgets Budgets, limits Caps, budget *Budget) *Bus {
	b := &Bus{role: link.role, version: link.version, generation: link.generation, budgets: budgets,
		ledger: newLedger(link.role, limits, budget), writer: link.writer, done: make(chan struct{})}
	b.changed = sync.NewCond(&b.mu)
	go b.drive(link.reader)
	return b
}

func (b *Bus) SupportsSync() bool                { return syncs(b.version) }
func (b *Bus) Supports(m extobjects.Method) bool { return supports(b.version, m) }
func (b *Bus) Role() Role                        { return b.role }
func (b *Bus) Generation() extobjects.Uuid4      { return b.generation }

// Fault is the fault that ended the channel, if one has.
func (b *Bus) Fault() *Fault {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.fault
}

// fail keeps the first fault, ends the channel and wakes every waiter.
func (b *Bus) fail(fault *Fault) {
	b.mu.Lock()
	if b.fault == nil {
		b.fault = fault
	}
	b.mu.Unlock()
	b.stop.Store(true)
	b.writer.conn.Close()
	b.changed.Broadcast()
}

// Send sends one object frame within the write bound.
func (b *Bus) Send(frame extobjects.Frame) error {
	return b.SendChannelUntil(ChannelFrame{Object: frame}, time.Now().Add(b.budgets.Write))
}

// SendUntil sends within both the write bound and until. A spent outer budget
// refuses before ledger admission or any write, leaving the channel usable; a
// failure after admission ends the channel.
func (b *Bus) SendUntil(frame extobjects.Frame, until time.Time) error {
	return b.SendChannelUntil(ChannelFrame{Object: frame}, until)
}

// SendChannel sends either vocabulary within the write bound.
func (b *Bus) SendChannel(frame ChannelFrame) error {
	return b.SendChannelUntil(frame, time.Now().Add(b.budgets.Write))
}

// SendChannelUntil sends one frame. A frame this end may not send, or whose
// identifiers the ledger refuses, comes back as a correlation fault with
// nothing written and the channel still usable.
func (b *Bus) SendChannelUntil(frame ChannelFrame, until time.Time) error {
	if fault := b.Fault(); fault != nil {
		return fault
	}
	deadline := time.Now().Add(b.budgets.Write)
	if until.Before(deadline) {
		deadline = until
	}
	if !channelSupported(b.version, frame) {
		if frame.Sync != nil {
			return &Fault{Kind: FaultUnsupportedSync}
		}
		method, _ := frameMethod(frame.Object)
		return &Fault{Kind: FaultUnsupported, Method: method}
	}
	bytes, err := prepared(b.generation, frame)
	if err != nil {
		return err
	}
	// The ledger and the wire see frames in one order: the writer is held
	// across both.
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	if !time.Now().Before(deadline) {
		return timeout(StageWrite)
	}
	b.ledgerMu.Lock()
	reason, ok := b.ledger.applyChannel(frame, true)
	b.ledgerMu.Unlock()
	if !ok {
		return &Fault{Kind: FaultCorrelation, Reason: reason}
	}
	if err := b.writer.sendBy(bytes, deadline, StageWrite); err != nil {
		b.fail(err.(*Fault))
		if fault := b.Fault(); fault != nil {
			return fault
		}
		return err
	}
	return nil
}

// Recv returns the next object frame, waiting until until (zero waits for a
// frame or the end of the channel). Frames received before a fault are
// delivered before it is reported. A sync frame ends the channel.
func (b *Bus) Recv(until time.Time) (extobjects.Frame, time.Time, error) {
	received, err := b.receive(until)
	if err != nil {
		return nil, time.Time{}, err
	}
	if received.Frame.Sync != nil {
		b.fail(&Fault{Kind: FaultUnsupportedSync})
		return nil, time.Time{}, &Fault{Kind: FaultUnsupportedSync}
	}
	return received.Frame.Object, received.FirstPrefix, nil
}

// RecvChannel returns the next frame of either vocabulary.
func (b *Bus) RecvChannel(until time.Time) (Stamped, error) { return b.receive(until) }

func (b *Bus) receive(until time.Time) (Stamped, error) {
	var timer *time.Timer
	if !until.IsZero() {
		timer = time.AfterFunc(time.Until(until), func() {
			b.mu.Lock()
			b.changed.Broadcast()
			b.mu.Unlock()
		})
		defer timer.Stop()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for {
		if len(b.frames) != 0 {
			next := b.frames[0]
			b.frames = b.frames[1:]
			b.bytes -= next.size
			b.changed.Broadcast()
			return next.frame, nil
		}
		if b.fault != nil {
			return Stamped{}, b.fault
		}
		if !until.IsZero() && !time.Now().Before(until) {
			return Stamped{}, timeout(StageIdle)
		}
		b.changed.Wait()
	}
}

// Close ends the channel: shuts the socket down, wakes every waiter and waits
// for the reader. The ledger's installation slots are returned.
func (b *Bus) Close() {
	b.closing.Do(func() {
		b.fail(&Fault{Kind: FaultClosed})
		<-b.done
		b.ledgerMu.Lock()
		b.ledger.release()
		b.ledgerMu.Unlock()
	})
}

// drive is the reader: read, check, queue, repeat, until a fault or a stop.
func (b *Bus) drive(r *reader) {
	defer close(b.done)
	idle := Idle{Stop: &b.stop}
	for {
		received, size, err := readChannel(r, b.generation, idle, b.budgets)
		if err != nil {
			b.fail(err.(*Fault))
			return
		}
		if !channelSupported(b.version, received.Frame) {
			b.fail(&Fault{Kind: FaultFrame, Class: extobjects.ErrValue})
			return
		}
		b.ledgerMu.Lock()
		reason, ok := b.ledger.applyChannel(received.Frame, false)
		b.ledgerMu.Unlock()
		if !ok {
			b.fail(&Fault{Kind: FaultCorrelation, Reason: reason})
			return
		}
		b.mu.Lock()
		// Reading pauses while the consumer is behind; the peer's own write
		// bound ends a peer that outruns it.
		for len(b.frames) != 0 && (len(b.frames) >= queueFrames || b.bytes+size > queueBytes) {
			if b.stop.Load() {
				b.mu.Unlock()
				return
			}
			b.changed.Wait()
		}
		b.bytes += size
		b.frames = append(b.frames, queued{received, size})
		b.mu.Unlock()
		b.changed.Broadcast()
	}
}
