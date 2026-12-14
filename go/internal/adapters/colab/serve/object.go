package serve

import (
	"bytes"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/extobjects/carrier"
)

// net/http canonicalizes the request, losing duplicate Host fields and
// whitespace. Retain the original bounded head for the carrier's admission.
type mountedConn struct {
	net.Conn
	until    time.Time
	head     []byte
	complete bool
}

func (c *mountedConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if !c.complete && n > 0 {
		const max = 8192
		c.head = append(c.head, b[:min(n, max-len(c.head))]...)
		if i := bytes.Index(c.head, []byte("\r\n\r\n")); i >= 0 {
			c.head = c.head[:i+4]
			c.complete = true
		} else if len(c.head) == max {
			c.complete = true
			c.head = nil
		}
	}
	return n, err
}
func (s *Server) objectChannel(w http.ResponseWriter) {
	select {
	case s.objectSlots <- struct{}{}:
		defer func() { <-s.objectSlots }()
	default:
		deny(w, 503)
		return
	}
	s.hub.Lock()
	if s.shutdown || s.core == "" {
		s.hub.Unlock()
		deny(w, 503)
		return
	}
	s.tunnels.Add(1)
	s.hub.Unlock()
	defer s.tunnels.Done()
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	c, ok := conn.(*mountedConn)
	if !ok || len(c.head) == 0 {
		conn.Close()
		return
	}
	rest, err := rw.Reader.Peek(rw.Reader.Buffered())
	if err != nil {
		conn.Close()
		return
	}
	_ = s.objects.Serve(c, c.head, rest, c.until, func() (carrier.Expect, error) {
		r := remote{s.core, func() bool {
			select {
			case <-s.closed:
				return true
			default:
				return false
			}
		}, c.until}
		origin, path, _ := r.machine()
		if origin == "" {
			return carrier.Expect{}, ErrUnavailable
		}
		return carrier.Expect{Host: strings.TrimPrefix(origin, "http://"), Mount: path + "/x/colab/"}, nil
	})
}
