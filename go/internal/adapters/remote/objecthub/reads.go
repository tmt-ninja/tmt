package objecthub

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objects"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
)

type permit struct {
	channel   *channel
	principal wire.Context
	mint      wire.MintedRead
	payload   objects.Spec
	expires   time.Time
}

// recheckPause separates two checks of a read whose authority is not settled.
const recheckPause = 50 * time.Millisecond

// standing is 0 while the grant may be read, denied once it may not, and
// unavailable when that could not be checked. Only 0 lets a byte pass.
func (p *permit) standing() wire.Code {
	c, code := p.channel.standing(wire.Origin{Mounted: true, ID: p.principal.OriginID})
	if code == 0 && (c != p.principal || !time.Now().Before(p.expires)) {
		return wire.CodeDenied
	}
	return code
}

func (s *Service) insert(e *exchange, m wire.MintedRead) bool {
	p := &permit{e.channel, e.principal, m, *e.payload, time.Now().Add(30 * time.Second)}
	// Issues nothing it could not check: the caller answers unavailable, and
	// the reader asks for a new grant.
	if p.standing() != 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for id, old := range s.permits {
		if !now.Before(old.expires) {
			delete(s.permits, id)
		}
	}
	if len(s.permits) >= 512 || s.permits[m.ID] != nil {
		return false
	}
	s.permits[m.ID] = p
	return true
}

// authorize checks the grant once, here and with the extension that asked for
// it. A check that could not finish is unavailable, never a refusal.
func (p *permit) authorize(ctx context.Context) wire.Code {
	if ctx.Err() != nil {
		return wire.CodeUnavailable
	}
	if code := p.standing(); code != 0 {
		return code
	}
	s, ext := p.channel.service, p.channel.ext
	conn, err := s.connect(ctx, ext)
	if err != nil {
		return wire.CodeUnavailable
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if conn.SetDeadline(deadline) != nil {
		return wire.CodeUnavailable
	}
	_, err = fmt.Fprintf(conn, "GET /.tmt/objects/confirm/%s/%s HTTP/1.1\r\nHost: %s\r\ntmt-mount: %s\r\nConnection: close\r\n\r\n", p.mint.ID.String(), p.mint.Proof.String(), s.host, s.mount(ext))
	if err != nil {
		return wire.CodeUnavailable
	}
	if code := confirmed(conn); code != 0 {
		return code
	}
	if ctx.Err() != nil {
		return wire.CodeUnavailable
	}
	return p.standing()
}

// settle repeats authorize until it has an answer or ctx ends. The caller
// holds no lock or store lease meanwhile.
func (p *permit) settle(ctx context.Context) wire.Code {
	for {
		code := p.authorize(ctx)
		if code != wire.CodeUnavailable || !pause(ctx) {
			return code
		}
	}
}

func pause(ctx context.Context) bool {
	timer := time.NewTimer(recheckPause)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// Check the raw head before net/http folds duplicate fields or consumes
// transfer coding. Never read a body from a refused confirmation. A 503, or a
// connection that ends before a whole head, says nothing about access.
func confirmed(conn io.Reader) wire.Code {
	var head [8192]byte
	for n := 0; n < len(head); {
		count, err := conn.Read(head[n:])
		n += count
		end := bytes.Index(head[:n], []byte("\r\n\r\n"))
		if end < 0 {
			if err != nil || count == 0 {
				return wire.CodeUnavailable
			}
			continue
		}
		if bytes.HasPrefix(head[:n], []byte("HTTP/1.1 503 ")) {
			return wire.CodeUnavailable
		}
		if n != end+4 || !utf8.Valid(head[:n]) {
			return wire.CodeDenied
		}
		lines := strings.Split(string(head[:end]), "\r\n")
		if len(lines) > 33 || !strings.HasPrefix(lines[0], "HTTP/1.1 204 ") {
			return wire.CodeDenied
		}
		seen := make(map[string]bool)
		for _, line := range lines[1:] {
			field, _, ok := strings.Cut(line, ":")
			field = strings.ToLower(field)
			if !ok || field == "transfer-encoding" || seen[field] && field != "set-cookie" {
				return wire.CodeDenied
			}
			seen[field] = true
		}
		resp, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(head[:n])), nil)
		if err != nil {
			return wire.CodeDenied
		}
		resp.Body.Close()
		if resp.StatusCode != 204 {
			return wire.CodeDenied
		}
		return 0
	}
	return wire.CodeDenied
}

// ServeRead handles an admitted mounted GET. A non-nil error after headers
// requires the door to abort the response, never append an error body.
func (s *Service) ServeRead(w http.ResponseWriter, r *http.Request, extension, token string) error {
	id, err := wire.ParseUuid4(token)
	s.mu.Lock()
	p := s.permits[id]
	s.mu.Unlock()
	proof := r.Header.Values("Tmt-Object-Proof")
	if err != nil || p == nil || r.Method != "GET" || extension != p.channel.ext || len(proof) != 1 || proof[0] != p.mint.Proof.String() {
		w.WriteHeader(404)
		return nil
	}
	until := time.Now().Add(15 * time.Second)
	if p.expires.Before(until) {
		until = p.expires
	}
	ctx, cancel := context.WithDeadline(r.Context(), until)
	defer cancel()
	for {
		switch p.settle(ctx) {
		case 0:
		case wire.CodeUnavailable:
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(503)
			return nil
		default:
			w.WriteHeader(404)
			return nil
		}
		again, err := p.serve(ctx, w, r, until)
		if !again {
			return err
		}
		// A request that ended meanwhile is answered by the next settle.
		pause(ctx)
	}
}

// serve answers a settled read from the committed object. It reports again,
// with nothing sent and the store let go, when the check repeated under the
// store's lease could not finish.
func (p *permit) serve(ctx context.Context, w http.ResponseWriter, r *http.Request, until time.Time) (again bool, err error) {
	sent := false
	err = p.channel.backend.WithCommitted(ctx, p.payload, func(file io.ReaderAt, total int64) error {
		for _, key := range []string{"If-None-Match", "If-Range", "Range"} {
			if len(r.Header.Values(key)) > 1 {
				sent = true
				w.WriteHeader(400)
				return nil
			}
		}
		if code := p.standing(); code != 0 || ctx.Err() != nil {
			again = code != wire.CodeDenied
			return ErrUnavailable
		}
		if err := http.NewResponseController(w).SetWriteDeadline(until); err != nil {
			return err
		}
		sent = true
		tag := fmt.Sprintf("\"%x\"", p.payload.Digest)
		h := w.Header()
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Cache-Control", "private, no-cache")
		h.Set("Accept-Ranges", "bytes")
		h.Set("ETag", tag)
		if r.Header.Get("If-None-Match") == tag {
			w.WriteHeader(304)
			return nil
		}
		start, end, status := int64(0), total, 200
		if len(r.Header.Values("Range")) != 0 && (len(r.Header.Values("If-Range")) == 0 || r.Header.Get("If-Range") == tag) {
			var ok bool
			start, end, ok = byteRange(r.Header.Get("Range"), total)
			if !ok {
				h.Set("Content-Range", fmt.Sprintf("bytes */%d", total))
				w.WriteHeader(416)
				return nil
			}
			status = 206
			h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end-1, total))
		}
		h.Set("Content-Length", strconv.FormatInt(end-start, 10))
		w.WriteHeader(status)
		buf := make([]byte, objects.ChunkBytes)
		window := start + 256*1024
		for start < end {
			chunk := buf[:min(end-start, int64(len(buf)))]
			if start == window {
				if p.authorize(ctx) != 0 {
					return ErrUnavailable
				}
				window += 256 * 1024
			}
			if _, err := file.ReadAt(chunk, start); err != nil {
				return err
			}
			if ctx.Err() != nil || p.standing() != 0 {
				return ErrUnavailable
			}
			n, err := w.Write(chunk)
			if err != nil {
				return err
			}
			if n != len(chunk) {
				return io.ErrShortWrite
			}
			start += int64(n)
		}
		return nil
	})
	if again {
		return true, nil
	}
	if !sent {
		w.WriteHeader(404)
		return false, nil
	}
	return false, err
}

func byteRange(value string, total int64) (int64, int64, bool) {
	raw, ok := strings.CutPrefix(value, "bytes=")
	first, last, split := strings.Cut(raw, "-")
	if !ok || !split || total <= 0 {
		return 0, 0, false
	}
	end := uint64(total)
	if last != "" {
		n, err := strconv.ParseUint(last, 10, 64)
		if err != nil {
			return 0, 0, false
		}
		if first == "" {
			return total - int64(min(n, end)), total, n > 0
		}
		end = min(n, end-1) + 1
	}
	start, err := strconv.ParseUint(first, 10, 64)
	return int64(start), int64(end), err == nil && start < end
}
