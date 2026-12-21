package serve

import (
	"context"
	"errors"
	"log"
	"net"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// The contract's outstanding object requests for one peer.
const objectQueue = 8

// lanes run one socket's frames. The document lane keeps every write, its
// chunks and its status in wire order. The object lane keeps attachment
// requests in their own order, so an image read never delays an answer and a
// slow save never delays an image. The read loop admits acks itself: both
// lanes' replies wait for their credit.
type lanes struct {
	documents, objects chan laneFrame
	waiting            atomic.Int32 // object requests queued or running
	running            sync.WaitGroup
	needsHello         atomic.Bool
	closed             atomic.Bool
}

// A hello or subscribe changes what every later request is checked against.
// Its turn crosses both lanes: earlier object requests finish first, later
// ones start after it.
type laneFrame struct {
	frame
	turn *turn
}
type turn struct{ reached, done chan struct{} }

func (p *peer) startLanes() {
	l := &p.lanes
	l.documents = make(chan laneFrame, 16)
	// Turns share the queue, so it has room for them beyond the requests.
	l.objects = make(chan laneFrame, 2*objectQueue)
	l.running.Add(2)
	time.AfterFunc(0, p.documentLane)
	time.AfterFunc(0, p.objectLane)
}

// finish runs what the socket had already delivered, as the peer may have
// closed right after an answer, and waits for both lanes.
func (l *lanes) finish() {
	close(l.documents)
	close(l.objects)
	l.running.Wait()
}

func (p *peer) dispatch(f frame) {
	l := &p.lanes
	switch f.Type {
	case "ack":
		if p.catchupAck(f) {
			return
		}
		p.run(f)
	case "object":
		if l.waiting.Add(1) > objectQueue {
			l.waiting.Add(-1)
			if p.send(f.scope, "object-result", object{"requestId": f.RequestID, "result": object{"error": object{"code": "unavailable"}}}) != nil {
				p.end()
			}
			return
		}
		l.objects <- laneFrame{frame: f}
	case "hello", "subscribe":
		t := &turn{make(chan struct{}), make(chan struct{})}
		select {
		case l.objects <- laneFrame{turn: t}:
			l.documents <- laneFrame{f, t}
		default:
			p.end()
		}
	default:
		l.documents <- laneFrame{frame: f}
	}
}

func (p *peer) objectLane() {
	defer p.lanes.running.Done()
	for f := range p.lanes.objects {
		if f.turn != nil {
			close(f.turn.reached)
			<-f.turn.done
			continue
		}
		p.run(f.frame)
		p.lanes.waiting.Add(-1)
	}
}

func (p *peer) documentLane() {
	defer p.lanes.running.Done()
	for {
		f, ok := p.nextDocument()
		if !ok {
			return
		}
		if f.turn != nil {
			<-f.turn.reached
		}
		if p.run(f.frame) != nil {
			p.partial = nil
		}
		if f.turn != nil {
			close(f.turn.done)
		}
	}
}

// nextDocument ends the socket when an unfinished transfer passes its
// deadline without another frame.
func (p *peer) nextDocument() (laneFrame, bool) {
	if p.partial != nil {
		late := time.NewTimer(time.Until(p.partial.deadline))
		defer late.Stop()
		select {
		case f, ok := <-p.lanes.documents:
			return f, ok
		case <-late.C:
			p.partial = nil
			p.end()
		}
	}
	f, ok := <-p.lanes.documents
	return f, ok
}

// end closes the socket and drops every frame not yet started.
func (p *peer) end() {
	p.lanes.closed.Store(true)
	p.conn.CloseNow()
}

// run handles one frame and reports its refusal to the peer. A panic ends this
// socket alone, as it does in an HTTP handler: lanes run outside net/http's own
// recovery, and one page's frame must not stop the serve for every other.
func (p *peer) run(f frame) (err error) {
	l := &p.lanes
	if l.closed.Load() {
		return net.ErrClosed
	}
	defer func() {
		if cause := recover(); cause != nil {
			log.Printf("colab: panic in a %s frame: %v\n%s", f.Type, cause, debug.Stack())
			p.end()
			err = net.ErrClosed
		}
	}()
	// A request already in flight can cross RESYNC_REQUIRED. It must
	// not mutate the page while the client catches up on a new socket.
	if l.needsHello.Load() && f.Type != "hello" && f.Type != "ack" {
		err = colabstore.ErrResync
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		err = p.handle(ctx, f)
		cancel()
		if err == nil && f.Type == "hello" {
			l.needsHello.Store(false)
		}
	}
	if err == nil {
		return nil
	}
	code := "INVALID"
	switch {
	case errors.Is(err, colabstore.ErrDenied):
		code = "DENIED"
	case errors.Is(err, colabstore.ErrResync):
		l.needsHello.Store(true)
		code = "RESYNC_REQUIRED"
	case errors.Is(err, colabstore.ErrStaleEpoch):
		code = "STALE_EPOCH"
	case errors.Is(err, colabstore.ErrConflict):
		code = "CONFLICT"
	case errors.Is(err, colabstore.ErrGap):
		code = "GAP"
	case errors.Is(err, colabstore.ErrCapacity):
		code = "CAPACITY"
	}
	staleCatchup := code == "STALE_EPOCH" && (f.Type == "hello" || f.Type == "subscribe")
	if p.send(f.scope, "error", object{"code": code}) != nil || code == "DENIED" || staleCatchup {
		p.end()
	}
	return err
}
