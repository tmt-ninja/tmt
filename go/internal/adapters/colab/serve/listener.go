package serve

import (
	"io"
	"net"
	"net/http"
	"time"
)

// Bound request workers before net/http allocates a handler. Hijacked
// connections transfer to the independent tunnel limit at upgrade.
type limitedListener struct {
	net.Listener
	slots chan struct{}
}

func (l limitedListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		select {
		case l.slots <- struct{}{}:
			return &mountedConn{Conn: conn, until: time.Now().Add(2 * time.Second)}, nil
		default:
			conn.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
			io.WriteString(conn, "HTTP/1.1 429 Too Many Requests\r\nConnection: close\r\nContent-Length: 8\r\n\r\nCAPACITY")
			conn.Close()
		}
	}
}
func (l limitedListener) state(_ net.Conn, state http.ConnState) {
	if state == http.StateClosed || state == http.StateHijacked {
		<-l.slots
	}
}
