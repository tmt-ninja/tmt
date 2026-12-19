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

func (p *permit) current() bool {
	c, code := p.channel.standing(wire.Origin{Mounted: true, ID: p.principal.OriginID})
	return code == 0 && c == p.principal && time.Now().Before(p.expires)
}

func (s *Service) insert(e *exchange, m wire.MintedRead) bool {
	p := &permit{e.channel, e.principal, m, *e.payload, time.Now().Add(30 * time.Second)}
	if !p.current() {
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

func (p *permit) authorize(ctx context.Context) bool {
	if ctx.Err() != nil || !p.current() {
		return false
	}
	s, ext := p.channel.service, p.channel.ext
	conn, err := s.connect(ctx, ext)
	if err != nil {
		return false
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if conn.SetDeadline(deadline) != nil {
		return false
	}
	_, err = fmt.Fprintf(conn, "GET /.tmt/objects/confirm/%s/%s HTTP/1.1\r\nHost: %s\r\ntmt-mount: %s\r\nConnection: close\r\n\r\n", p.mint.ID.String(), p.mint.Proof.String(), s.host, s.mount(ext))
	if err != nil {
		return false
	}
	return confirmed(conn) && ctx.Err() == nil && p.current()
}

// Check the raw head before net/http folds duplicate fields or consumes
// transfer coding. Never read a body from a refused confirmation.
func confirmed(conn io.Reader) bool {
	var head [8192]byte
	for n := 0; n < len(head); {
		count, err := conn.Read(head[n:])
		n += count
		end := bytes.Index(head[:n], []byte("\r\n\r\n"))
		if end < 0 {
			if err != nil || count == 0 {
				return false
			}
			continue
		}
		if n != end+4 || !utf8.Valid(head[:n]) {
			return false
		}
		lines := strings.Split(string(head[:end]), "\r\n")
		if len(lines) > 33 || !strings.HasPrefix(lines[0], "HTTP/1.1 204 ") {
			return false
		}
		seen := make(map[string]bool)
		for _, line := range lines[1:] {
			field, _, ok := strings.Cut(line, ":")
			field = strings.ToLower(field)
			if !ok || field == "transfer-encoding" || seen[field] && field != "set-cookie" {
				return false
			}
			seen[field] = true
		}
		resp, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(head[:n])), nil)
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == 204
	}
	return false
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
	if !p.authorize(ctx) {
		w.WriteHeader(404)
		return nil
	}
	sent := false
	err = p.channel.backend.WithCommitted(ctx, p.payload, func(file io.ReaderAt, total int64) error {
		for _, key := range []string{"If-None-Match", "If-Range", "Range"} {
			if len(r.Header.Values(key)) > 1 {
				sent = true
				w.WriteHeader(400)
				return nil
			}
		}
		if ctx.Err() != nil || !p.current() {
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
				if !p.authorize(ctx) {
					return ErrUnavailable
				}
				window += 256 * 1024
			}
			if _, err := file.ReadAt(chunk, start); err != nil {
				return err
			}
			if ctx.Err() != nil || !p.current() {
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
	if !sent {
		w.WriteHeader(404)
		return nil
	}
	return err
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
