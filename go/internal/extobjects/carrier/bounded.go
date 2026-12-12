package carrier

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/extobjects"
)

// slice is the longest a wait for a frame's first byte blocks before the
// caller's stop flag is looked at again.
const slice = 50 * time.Millisecond

// Idle is what a caller does while waiting for the next frame to begin. Stop,
// set by another goroutine, ends the wait; a zero Until waits until a byte,
// EOF or Stop.
type Idle struct {
	Stop  *atomic.Bool
	Until time.Time
}

func ioFault(err error) *Fault {
	switch {
	case errors.Is(err, os.ErrDeadlineExceeded):
		return nil
	case errors.Is(err, net.ErrClosed):
		return &Fault{Kind: FaultClosed}
	}
	return &Fault{Kind: FaultIO, IO: err.Error()}
}

// reader reads one stream within absolute deadlines.
type reader struct {
	conn net.Conn
	// first holds bytes read past the upgrade head, consumed before the stream.
	first   []byte
	version uint8
}

func newReader(conn net.Conn, first []byte) *reader {
	return &reader{conn: conn, first: first, version: 1}
}

// fill reads out completely by deadline; EOF before that is truncation.
func (r *reader) fill(out []byte, deadline time.Time, stage Stage) error {
	filled := copy(out, r.first)
	r.first = r.first[filled:]
	for filled < len(out) {
		if !time.Now().Before(deadline) {
			return timeout(stage)
		}
		if err := r.conn.SetReadDeadline(deadline); err != nil {
			return ioFault(err)
		}
		n, err := r.conn.Read(out[filled:])
		filled += n
		switch {
		case err == nil:
		case errors.Is(err, io.EOF):
			if filled < len(out) {
				return &Fault{Kind: FaultTruncated}
			}
		case errors.Is(err, os.ErrDeadlineExceeded):
			if filled < len(out) {
				return timeout(stage)
			}
		default:
			if fault := ioFault(err); fault != nil {
				return fault
			}
		}
	}
	return nil
}

// firstPrefixByte waits for the first byte of a frame. The wait ends on a
// byte, EOF, the stop flag or the caller's own deadline.
func (r *reader) firstPrefixByte(idle Idle) (byte, error) {
	if len(r.first) != 0 {
		b := r.first[0]
		r.first = r.first[1:]
		return b, nil
	}
	var one [1]byte
	for {
		if idle.Stop != nil && idle.Stop.Load() {
			return 0, &Fault{Kind: FaultClosed}
		}
		wait := time.Now().Add(slice)
		if !idle.Until.IsZero() {
			if !time.Now().Before(idle.Until) {
				return 0, timeout(StageIdle)
			}
			if idle.Until.Before(wait) {
				wait = idle.Until
			}
		}
		if err := r.conn.SetReadDeadline(wait); err != nil {
			return 0, ioFault(err)
		}
		n, err := r.conn.Read(one[:])
		if n == 1 {
			return one[0], nil
		}
		switch {
		case errors.Is(err, io.EOF):
			return 0, &Fault{Kind: FaultClosed}
		case errors.Is(err, os.ErrDeadlineExceeded):
		default:
			if fault := ioFault(err); fault != nil {
				return 0, fault
			}
		}
	}
}

// frame reads one frame body. The announced length is checked before
// anything is allocated from it, and budget runs from the first prefix byte
// without renewal.
func (r *reader) frame(idle Idle, budget time.Duration) ([]byte, time.Time, error) {
	first, err := r.firstPrefixByte(idle)
	if err != nil {
		return nil, time.Time{}, err
	}
	firstPrefix := time.Now()
	deadline := firstPrefix.Add(budget)
	var prefix [extobjects.PrefixBytes]byte
	prefix[0] = first
	if err := r.fill(prefix[1:], deadline, StageFrame); err != nil {
		return nil, firstPrefix, err
	}
	length, err := extobjects.DecodeLengthForVersion(prefix, r.version)
	if err != nil {
		return nil, firstPrefix, frameFault(err)
	}
	body := make([]byte, length)
	if err := r.fill(body, deadline, StageFrame); err != nil {
		return nil, firstPrefix, err
	}
	return body, firstPrefix, nil
}

// head reads a request or reply head through its blank line, at most limit
// bytes; what arrived after it is returned separately. complete reports that
// a whole head was seen even when its size is refused.
func (r *reader) head(limit int, deadline time.Time) (head, rest []byte, complete bool, err error) {
	data := r.first
	r.first = nil
	chunk := make([]byte, 1024)
	for {
		if at := bytes.Index(data, []byte("\r\n\r\n")); at >= 0 {
			if at+4 > limit {
				return nil, nil, true, handshake(RefusedHead, "")
			}
			return data[:at+4], data[at+4:], true, nil
		}
		if len(data) >= limit {
			return nil, nil, false, handshake(RefusedHead, "")
		}
		if !time.Now().Before(deadline) {
			return nil, nil, false, timeout(StageHead)
		}
		if err := r.conn.SetReadDeadline(deadline); err != nil {
			return nil, nil, false, ioFault(err)
		}
		n, err := r.conn.Read(chunk)
		data = append(data, chunk[:n]...)
		switch {
		case n > 0 || err == nil:
		case errors.Is(err, io.EOF):
			return nil, nil, false, &Fault{Kind: FaultTruncated}
		case errors.Is(err, os.ErrDeadlineExceeded):
			return nil, nil, false, timeout(StageHead)
		default:
			return nil, nil, false, ioFault(err)
		}
	}
}

// writer writes one stream within absolute deadlines.
type writer struct{ conn net.Conn }

func (w *writer) sendBy(data []byte, deadline time.Time, stage Stage) error {
	if !time.Now().Before(deadline) {
		return timeout(stage)
	}
	if err := w.conn.SetWriteDeadline(deadline); err != nil {
		return ioFault(err)
	}
	if _, err := w.conn.Write(data); err != nil {
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return timeout(stage)
		}
		return ioFault(err)
	}
	return nil
}
