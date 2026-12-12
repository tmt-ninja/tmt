package extserve

import (
	"net"
	"os"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Handoff is the worker side of the startup: one monitor and one private
// endpoint. Accept is read before EOF; once read, neither a later EOF nor a
// lost acknowledgment cancels it.
type Handoff struct {
	conn      *net.UnixConn
	monitor   chan bool
	stop      *atomic.Bool
	deadline  time.Time
	handshake Handshake
}

// Adopt makes the calling process the detached worker: a new session, the
// private pair taken from inherited stdin (which is then closed), and the
// handoff monitor running. Call it first in the worker process.
func Adopt(handshake *Handshake, stop *atomic.Bool) (*Handoff, *StartupError) {
	unconfirmed := handshake.Unconfirmed.clone
	if sys.NewDetachedSession() != nil {
		return nil, unconfirmed()
	}
	// FileConn duplicates descriptor 0 close-on-exec and refuses anything but
	// a socket; the inherited descriptor is then closed.
	conn, err := unixConn(os.Stdin)
	if err != nil {
		return nil, unconfirmed()
	}
	return NewHandoff(handshake, conn, stop)
}

// NewHandoff starts the monitor, which sets stop when the launcher cancels,
// disappears or runs out of time before accepting, unwinding the worker
// through its ordinary shutdown.
func NewHandoff(handshake *Handshake, conn *net.UnixConn, stop *atomic.Bool) (*Handoff, *StartupError) {
	deadline := time.Now().Add(handshake.Timing.Startup)
	if conn.SetWriteDeadline(deadline) != nil {
		return nil, handshake.Unconfirmed.clone()
	}
	monitor := make(chan bool, 1)
	go func() {
		var command [1]byte
		accepted := readExactUntil(conn, command[:], deadline, stop) == nil && command[0] == Accept
		if !accepted {
			stop.Store(true)
		}
		monitor <- accepted
	}()
	return &Handoff{conn: conn, monitor: monitor, stop: stop, deadline: deadline, handshake: *handshake}, nil
}

// Ready sends the Ready record and waits for the launcher's decision. nil
// means the handoff is accepted and the serve may start serving. An error
// means it must unwind; the product then calls Fail so the launcher learns
// whether cleanup is confirmed.
func (h *Handoff) Ready(value any) *StartupError {
	if h.stop.Load() {
		return h.handshake.Cancelled.clone()
	}
	if h.conn == nil || h.monitor == nil || !time.Now().Before(h.deadline) {
		return h.handshake.Unconfirmed.clone()
	}
	if WriteFrame(h.conn, Ready, value, h.handshake.Timing.RecordBytes) != nil {
		return h.handshake.Unconfirmed.clone()
	}
	accepted := <-h.monitor
	h.monitor = nil
	if !accepted {
		return h.handshake.Cancelled.clone()
	}
	// The command may have been accepted while a real shutdown signal raced;
	// stop keeps that signal. A lost Accepted write never revokes the handoff.
	_ = h.conn.SetWriteDeadline(time.Now().Add(pulse))
	_, _ = h.conn.Write([]byte{Accepted})
	_ = h.conn.Close()
	h.conn = nil
	return nil
}

// finish stops the monitor if the handoff never reached its decision.
func (h *Handoff) finish() {
	if h.monitor == nil {
		return
	}
	if h.conn != nil {
		_ = h.conn.CloseRead()
	}
	<-h.monitor
	h.monitor = nil
}

// Fail reports a failure before the handoff was accepted, if the endpoint is
// still open. The message is sent only when plain and bounded.
// cleanupConfirmed is the product's claim that nothing it started still runs.
func (h *Handoff) Fail(failure *StartupError, cleanupConfirmed bool) {
	h.finish()
	if h.conn == nil {
		return
	}
	message := failure.Message
	if !plain(message, 1024) {
		message = h.handshake.Unconfirmed.Message
	}
	_ = WriteFrame(h.conn, Failed, failedPayload{
		Code:             failure.Code,
		Message:          message,
		Hint:             failure.Hint,
		CleanupConfirmed: cleanupConfirmed,
	}, h.handshake.Timing.RecordBytes)
}

// Close stops the monitor and closes the startup endpoint; it is safe after
// Ready or Fail.
func (h *Handoff) Close() {
	h.finish()
	if h.conn != nil {
		_ = h.conn.Close()
		h.conn = nil
	}
}

// failedPayload is the Failed record in serde_json's key order.
type failedPayload struct {
	CleanupConfirmed bool    `json:"cleanupConfirmed"`
	Code             string  `json:"code"`
	Hint             *string `json:"hint"`
	Message          string  `json:"message"`
}
