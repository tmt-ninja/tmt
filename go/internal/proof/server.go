package proof

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/coder/websocket"
)

// Frame is everything on the socket. A device sends Change; the owner sends
// the page or what was missed once, then every change in order, the device's
// own included: that is its receipt.
type Frame struct {
	Change  *Change  `json:"change,omitempty"`
	Applied *Applied `json:"applied,omitempty"`
	Joined  *Joined  `json:"joined,omitempty"`
	Error   string   `json:"error,omitempty"`
}

// Handler serves one page. Sign-in is out of the proof: the query names the
// device, and only its role is checked.
func Handler(p *Page) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		device := r.URL.Query().Get("device")
		from, _ := strconv.ParseUint(r.URL.Query().Get("from"), 10, 64)
		sub, joined, err := p.Join(r.Context(), device, r.URL.Query().Get("writer"), r.URL.Query().Get("fresh") == "true", from)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		defer p.Leave(sub)
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		c.SetReadLimit(1 << 20)
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		write := func(f Frame) error {
			raw, err := json.Marshal(f)
			if err != nil {
				return err
			}
			return c.Write(ctx, websocket.MessageText, raw)
		}
		if write(Frame{Joined: &joined}) != nil {
			return
		}
		failed := make(chan string, 1)
		go func() {
			defer cancel()
			for {
				_, raw, err := c.Read(ctx)
				if err != nil {
					return
				}
				var f Frame
				if decodeInto(raw, &f) != nil || f.Change == nil {
					return
				}
				// A repeated change was already in what was missed.
				if _, err = p.Change(ctx, sub, *f.Change, time.Now().UnixMilli()); err != nil {
					failed <- err.Error()
					return
				}
			}
		}()
		for {
			select {
			case <-ctx.Done():
				select {
				case text := <-failed:
					ctx = context.WithoutCancel(ctx)
					_ = write(Frame{Error: text})
				default:
				}
				return
			case a, ok := <-sub.Out:
				if !ok {
					_ = write(Frame{Error: ErrClosed.Error()})
					return
				}
				if write(Frame{Applied: &a}) != nil {
					return
				}
			}
		}
	})
}

// Serve owns one page of a store until ctx ends.
func Serve(ctx context.Context, path, page, socket string) error {
	store, err := OpenStore(ctx, path)
	if err != nil {
		return err
	}
	defer store.Close()
	p, err := Open(ctx, store, page)
	if err != nil {
		return err
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	s := &http.Server{Handler: Handler(p)}
	stop := context.AfterFunc(ctx, func() { s.Close() })
	defer stop()
	if err = s.Serve(l); errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
