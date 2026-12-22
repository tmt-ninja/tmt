package objecthub

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
)

type response struct{ *httptest.ResponseRecorder }

func (response) SetWriteDeadline(time.Time) error { return nil }

func (p *peer) fetch(m wire.MintedRead, h http.Header, confirmations int, refuseLast bool) (*httptest.ResponseRecorder, error) {
	t := p.t
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, "GET", "/", nil)
	req.Header = h.Clone()
	rec := httptest.NewRecorder()
	done := make(chan error, 1)
	go func() { done <- p.ServeRead(response{rec}, req, "alpha", m.ID.String()) }()
	for i := range confirmations {
		select {
		case conn := <-p.incoming:
			head, err := http.ReadRequest(bufio.NewReader(conn))
			check(t, err)
			want(t, head.Method, "GET")
			want(t, head.URL.Path, "/.tmt/objects/confirm/"+m.ID.String()+"/"+m.Proof.String())
			want(t, head.Host, host)
			want(t, head.Header.Get("tmt-mount"), "/base/x/alpha/")
			want(t, head.Header.Get("Cookie"), "")
			if i > 0 {
				idle, err := p.WhileIdle(ctx, func() { t.Fatal("restart during committed read") })
				check(t, err)
				want(t, idle, false)
			}
			status := 204
			if i+1 == confirmations && refuseLast {
				status = 403
			}
			_, err = fmt.Fprintf(conn, "HTTP/1.1 %d Status\r\n\r\n", status)
			check(t, err)
			conn.Close()
		case err := <-done:
			t.Fatalf("only %d confirmations, got %d (%v)", i, rec.Code, err)
		case <-ctx.Done():
			t.Fatal("missing confirmation")
		}
	}
	select {
	case err := <-done:
		return rec, err
	case conn := <-p.incoming:
		conn.Close()
		t.Fatal("unexpected confirmation")
	case <-ctx.Done():
		t.Fatal("read did not finish")
	}
	return nil, nil
}

// minted publishes a small object and grants the current tab one read of it.
func (p *peer) minted() (wire.MintedRead, []byte) {
	p.t.Helper()
	data := []byte("picture")
	b := begin(5, data)
	p.upload(b, data)
	return p.ok(wire.MintReadInput{Object: wire.Retained{Namespace: b.Namespace, OpaqueKey: b.OpaqueKey, PayloadSHA256: b.PayloadSHA256, PayloadBytes: b.PayloadBytes, Policy: b.Policy}}).(wire.MintedRead), data
}

func TestHTTPReadsReauthorizeRangesAndHoldRestartFence(t *testing.T) {
	p := running(t)
	data := bytes.Repeat([]byte("0123456789"), 27000)
	b := begin(5, data)
	p.upload(b, data)
	mint := wire.MintReadInput{Object: wire.Retained{Namespace: b.Namespace, OpaqueKey: b.OpaqueKey, PayloadSHA256: b.PayloadSHA256, PayloadBytes: b.PayloadBytes, Policy: b.Policy}}
	p.fails(mint, wire.CodeInvalid)
	tab := p.tab(nil)
	m := p.ok(mint).(wire.MintedRead)
	h := http.Header{"Tmt-Object-Proof": {m.Proof.String()}, "Cookie": {"private"}}
	r, err := p.fetch(m, h, 2, false)
	check(t, err)
	want(t, r.Code, 200)
	want(t, bytes.Equal(r.Body.Bytes(), data), true)
	want(t, r.Header().Get("ETag"), "\""+b.PayloadSHA256.String()+"\"")
	want(t, r.Header().Get("Cache-Control"), "private, no-cache")
	tag := r.Header().Get("ETag")
	r, err = p.fetch(m, h, 2, true)
	want(t, errors.Is(err, ErrUnavailable), true)
	want(t, bytes.Equal(r.Body.Bytes(), data[:256*1024]), true)
	r, err = p.fetch(m, h, 1, true)
	check(t, err)
	want(t, r.Code, 404)
	want(t, len(r.Header()), 0)
	for _, tc := range []struct {
		value, validator   string
		status, start, end int
		content            string
	}{
		{"bytes=1-3", tag, 206, 1, 4, "bytes 1-3/270000"},
		{"bytes=-4", "", 206, 269996, 270000, "bytes 269996-269999/270000"},
		{"bytes=269999-", "", 206, 269999, 270000, "bytes 269999-269999/270000"},
		{"bytes=269998-999999", "", 206, 269998, 270000, "bytes 269998-269999/270000"},
		{"bytes=1-3", "stale", 200, 0, len(data), ""},
		{"bytes=1-3,5-6", "", 416, 0, 0, "bytes */270000"},
		{"bytes=3-1", "", 416, 0, 0, "bytes */270000"},
		{"bytes=-0", "", 416, 0, 0, "bytes */270000"},
	} {
		headers := h.Clone()
		headers.Set("Range", tc.value)
		if tc.validator != "" {
			headers.Set("If-Range", tc.validator)
		}
		r, err = p.fetch(m, headers, 1+(tc.end-tc.start)/(256*1024), false)
		check(t, err)
		want(t, r.Code, tc.status)
		want(t, r.Header().Get("Content-Range"), tc.content)
		want(t, bytes.Equal(r.Body.Bytes(), data[tc.start:tc.end]), true)
	}
	h.Set("If-None-Match", tag)
	r, err = p.fetch(m, h, 1, false)
	check(t, err)
	want(t, r.Code, 304)
	want(t, r.Body.Len(), 0)
	for _, k := range []string{"Range", "If-None-Match", "If-Range", "Tmt-Object-Proof"} {
		headers := h.Clone()
		headers[k] = []string{"one", "two"}
		n, status := 1, 400
		if k == "Tmt-Object-Proof" {
			n, status = 0, 404
		}
		r, err = p.fetch(m, headers, n, false)
		check(t, err)
		want(t, r.Code, status)
	}
	tab.Close()
	p.notice(tab, wire.OriginClosed)
	r, err = p.fetch(m, h, 0, false)
	check(t, err)
	want(t, r.Code, 404)
}

func TestReadConfirmationValidatesResponseHead(t *testing.T) {
	for _, head := range []string{"HTTP/1.0 204 OK", "HTTP/1.1 200 OK", "HTTP/1.1 204 OK\r\nTransfer-Encoding: chunked", "HTTP/1.1 204 OK\r\nX: 1\r\nx: 2", "HTTP/1.1 204 OK\r\n\r\nbody", "HTTP/1.1 204 OK" + strings.Repeat("\r\nSet-Cookie: a", 33), "HTTP/1.1 204 OK\r\nx: " + strings.Repeat("x", 8192)} {
		want(t, confirmed(strings.NewReader(head+"\r\n\r\n")), wire.CodeDenied)
	}
	want(t, confirmed(io.MultiReader(strings.NewReader("HTTP/1.1 20"), strings.NewReader("4 No Content\r\n\r\n"))), wire.Code(0))
	for _, unfinished := range []string{"", "HTTP/1.1 204 OK", "HTTP/1.1 503 Service Unavailable\r\nContent-Length: 2\r\n\r\n{}"} {
		want(t, confirmed(strings.NewReader(unfinished)), wire.CodeUnavailable)
	}
}

// Both devices request the same newly published preview. Hold the author's
// disclosure to force overlap, then reload only the viewer.
func TestPairedViewerReadsPreviewWhileAuthorDisclosureIsPending(t *testing.T) {
	p := running(t)
	owner := func() *OwnerBinding {
		return &OwnerBinding{DeviceID: uuid(), GrantRevision: 1, Current: func() (bool, error) { return true, nil }}
	}
	author, viewer := owner(), owner()
	first := p.tab(author)
	data := bytes.Repeat([]byte("png"), 157)
	b := begin(5, data)
	p.upload(b, data)
	mint := wire.MintReadInput{Object: wire.Retained{Namespace: b.Namespace, OpaqueKey: b.OpaqueKey, PayloadSHA256: b.PayloadSHA256, PayloadBytes: b.PayloadBytes, Policy: b.Policy}}
	p.send(mint)
	id := p.id
	acquire := p.next().(*wire.Admit)
	want(t, acquire.Boundary, wire.CheckpointAcquire)
	p.answer(acquire, wire.DecisionAllow)
	held := p.next().(*wire.Admit)
	want(t, held.Boundary, wire.CheckpointDisclose)
	want(t, held.Context.DeviceID, author.DeviceID)
	want(t, held.Context.OriginID, first.ID())

	readPreview := func(tab *Ticket) wire.MintedRead {
		t.Helper()
		r := p.request(mint, func(a *wire.Admit) wire.Decision {
			want(t, a.Context.DeviceID, viewer.DeviceID)
			want(t, a.Context.OriginID, tab.ID())
			return wire.DecisionAllow
		})
		if r.Failure != nil {
			t.Fatalf("viewer mint: %+v", r.Failure)
		}
		m := r.Success.(wire.MintedRead)
		rec, err := p.fetch(m, http.Header{"Tmt-Object-Proof": {m.Proof.String()}}, 1, false)
		check(t, err)
		want(t, rec.Code, 200)
		want(t, rec.Header().Get("Content-Length"), "471")
		want(t, rec.Header().Get("ETag"), "\""+b.PayloadSHA256.String()+"\"")
		want(t, bytes.Equal(rec.Body.Bytes(), data), true)
		return m
	}
	second := p.tab(viewer)
	preview := readPreview(second)
	p.answer(held, wire.DecisionAllow)
	result := p.next().(*wire.ResultFrame)
	want(t, result.RequestID, id)
	original := result.Success.(wire.MintedRead)
	want(t, original.ID != preview.ID, true)
	second.Close()
	p.notice(second, wire.OriginClosed)
	stale, err := p.fetch(preview, http.Header{"Tmt-Object-Proof": {preview.Proof.String()}}, 0, false)
	check(t, err)
	want(t, stale.Code, 404)
	reloaded := p.tab(viewer)
	fresh := readPreview(reloaded)
	want(t, fresh.ID != preview.ID, true)
}
