package serve

import (
	"context"
	"io"
	"net"
	"net/http"
	"time"
)

// Bound request workers before net/http allocates a handler. Hijacked
// connections transfer to the independent tunnel limit at upgrade.
type limitedListener struct {
	net.Listener
	slots, refusing chan struct{}
}

// refusedConn has no place among the slots: its request is only refused.
type refusedConn struct{ net.Conn }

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
		}
		select {
		case l.refusing <- struct{}{}:
			return &refusedConn{conn}, nil
		default:
			conn.Close()
		}
	}
}

func (l limitedListener) state(conn net.Conn, state http.ConnState) {
	if state != http.StateClosed && state != http.StateHijacked {
		return
	}
	if _, refused := conn.(*refusedConn); refused {
		<-l.refusing
	} else {
		<-l.slots
	}
}

type refusedKey struct{}

func markRefused(ctx context.Context, conn net.Conn) context.Context {
	if _, refused := conn.(*refusedConn); refused {
		return context.WithValue(ctx, refusedKey{}, true)
	}
	return ctx
}

// refuseFull answers 429 for a refused connection before next sees its request.
// It reads the request first: a caller that cannot send all of it may lose the
// answer, and then cannot know whether anything was done.
func refuseFull(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Context().Value(refusedKey{}) == nil {
			next.ServeHTTP(w, r)
			return
		}
		io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusTooManyRequests)
		io.WriteString(w, "CAPACITY")
	})
}
