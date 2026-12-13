package mount

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	chunk         = 16 << 10
	writeBound    = 5 * time.Second
	checkInterval = 100 * time.Millisecond
)

// Upgrade runs in the caller's connection worker. Hijacking transfers both
// buffers as well as the sockets. Never drop bytes coalesced with the heads.
func (m *Mounts) upgrade(ctx context.Context, w http.ResponseWriter, upstream net.Conn, r response, owner *session.Admitted, ticket Ticket, started, authenticated time.Time) {
	peer, ok := upstream.(*net.UnixConn)
	if !ok {
		refuse(w, 502)
		return
	}
	var state *session.State
	if owner != nil {
		state = owner.Session
		release, ok := state.Attach()
		if !ok {
			refuse(w, 404)
			return
		}
		defer release()
	}
	client, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		refuse(w, 502)
		return
	}
	if !m.retain(client) {
		return
	}
	defer m.release(client)
	tcp, ok := client.(*net.TCPConn)
	if !ok {
		return
	}
	if ticket != nil {
		ticket.BindTransport(func() { client.Close(); peer.Close() })
	}
	deadline, _ := ctx.Deadline()
	if client.SetDeadline(deadline) != nil {
		return
	}
	h := make(http.Header)
	r.project(h, false)
	h.Set("Connection", "upgrade")
	h.Set("Upgrade", "websocket")
	if _, err := rw.WriteString("HTTP/1.1 101 Switching Protocols\r\n"); err != nil {
		return
	}
	if h.Write(rw) != nil {
		return
	}
	if _, err := rw.WriteString("\r\n"); err != nil {
		return
	}
	initial, _ := r.reader.Peek(r.reader.Buffered())
	initial = bytes.Clone(initial)
	if _, err := io.CopyN(rw, r.reader, int64(r.reader.Buffered())); err != nil || rw.Flush() != nil {
		return
	}
	if _, err := io.CopyN(peer, rw.Reader, int64(rw.Reader.Buffered())); err != nil {
		return
	}
	if client.SetDeadline(time.Time{}) != nil || peer.SetDeadline(time.Time{}) != nil {
		return
	}
	if ticket != nil {
		ticket.Establish()
	}
	var trace Trace
	if m.cfg.Trace != nil {
		trace = m.cfg.Trace(authenticated.Sub(started), time.Since(started))
	}
	if trace != nil {
		trace.Observe(false, initial)
	}
	reason := splice(tcp, peer, state, m.idle, trace)
	if trace != nil {
		trace.Close(reason)
	}
}

// Each direction owns one bounded chunk. Do not read again while its
// destination is blocked. On EOF drain both pending chunks before releasing
// the transport and capacity. Authority loss instead stops immediately.
func splice(client *net.TCPConn, peer *net.UnixConn, state *session.State, idle time.Duration, trace Trace) string {
	sockets := [2]net.Conn{client, peer}
	pending := [2][]byte{make([]byte, 0, chunk), make([]byte, 0, chunk)}
	var lastWrite [2]time.Time
	activity := time.Now()
	closing := false
	reason := "idle"
	for {
		if state != nil && state.Ended() {
			return "session-ended"
		}
		if len(pending[0])+len(pending[1]) == 0 && (closing || time.Since(activity) >= idle) {
			return reason
		}
		var interest [2]sys.SocketInterest
		for i := range pending {
			interest[i].Read = !closing && len(pending[i]) == 0
			interest[1-i].Write = len(pending[i]) != 0
			if len(pending[i]) > 0 && time.Since(lastWrite[i]) >= writeBound {
				return "write-timeout"
			}
		}
		ready, err := sys.PollSockets(client, peer, interest, checkInterval)
		if state != nil && state.Ended() {
			return "session-ended"
		}
		if err != nil {
			return "io"
		}
		for i, socket := range sockets {
			if !ready[i].Read || closing {
				continue
			}
			if socket.SetReadDeadline(time.Now().Add(checkInterval)) != nil {
				return "io"
			}
			n, err := socket.Read(pending[i][:chunk])
			if n > 0 {
				pending[i] = pending[i][:n]
				if trace != nil {
					trace.Observe(i == 0, pending[i])
				}
				activity = time.Now()
				lastWrite[i] = activity
				if state != nil {
					state.Touch()
				}
			}
			if errors.Is(err, io.EOF) {
				closing = true
				reason = [2]string{"browser", "extension"}[i]
			} else if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
				return "io"
			}
		}
		for i, socket := range sockets {
			if !ready[i].Write {
				continue
			}
			j := 1 - i
			if socket.SetWriteDeadline(time.Now().Add(checkInterval)) != nil {
				return "io"
			}
			n, err := socket.Write(pending[j])
			if n > 0 {
				lastWrite[j] = time.Now()
				remaining := copy(pending[j], pending[j][n:])
				pending[j] = pending[j][:remaining]
			}
			if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
				return "io"
			}
		}
	}
}
