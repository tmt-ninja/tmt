// Package door is the Remote HTTP door. It owns sockets, strict
// request framing, Host admission, bounds and shutdown; a Handler owns routes,
// Origin policy and authority. Its contract is the loopback-http binding of
// remote-client-v1.
package door

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/textproto"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	// Sockets is the bound on concurrent edge connections being acquired or
	// handled.
	Sockets = 32
	// QueuedRefusals bounds capacity refusals being answered; beyond it a
	// refused socket is closed unanswered.
	QueuedRefusals = 16
	HeaderBytes    = 8 << 10
	HeaderFields   = 32
	// CoreInputBytes is the largest Core input bound the door accepts.
	CoreInputBytes = 16 << 20
	// BodyBytes is the largest body any handler may admit: the base64
	// envelope bound for the largest accepted Core input.
	BodyBytes = 4*((CoreInputBytes+2)/3) + remoteprotocol.MetadataBytes
	// InFlightBodyBytes is what all workers may hold at once before
	// authentication.
	InFlightBodyBytes = 32 << 20
	// DrainBytes is the bounded discard after a reply, so a late request
	// tail cannot reset it.
	DrainBytes  = 64 << 10
	Acquisition = 5 * time.Second
	Response    = time.Second
	bodyChunk   = 64 << 10
)

// Reply is one complete answer. The door adds framing and fills any absent
// security default; a reply's own headers are never overridden.
type Reply struct {
	Status int
	// Header holds lowercase names in write order.
	Header [][2]string
	Body   []byte
}

// Empty is a delivery-only refusal: its status reports framing, never
// authority.
func Empty(status int) *Reply {
	return &Reply{Status: status, Header: [][2]string{{"content-type", "application/json"}}, Body: []byte("{}")}
}

// SecurityDefaults fill any header a reply leaves absent.
var SecurityDefaults = [...][2]string{
	{"cache-control", "no-store"},
	{"content-security-policy", "default-src 'none'; base-uri 'none'; frame-ancestors 'none'"},
	{"referrer-policy", "no-referrer"},
	{"x-content-type-options", "nosniff"},
}

// framing are the hop-by-hop and framing headers the door writes itself.
var framing = []string{"connection", "content-length", "keep-alive", "transfer-encoding", "upgrade"}

// Handler owns routes and authority. The door admits framing and Host first.
type Handler interface {
	// ExtraAppRoute is a display-only declaration lookup for a root app
	// query; it never widens the byte grammar.
	ExtraAppRoute(path string) bool
	// Admit sees the request without its body and returns its body limit,
	// or a refusal written before any body byte is read.
	Admit(r *http.Request) (int, *Reply)
	// ServeHTTP answers a fully acquired request. The writer supports
	// Hijack and SetWriteDeadline through http.ResponseController.
	ServeHTTP(w http.ResponseWriter, r *http.Request)
	// Maintain runs on the accept loop between polls.
	Maintain(ctx context.Context) error
	// Shutdown ends anything the handler took over, once, before the door
	// joins its workers.
	Shutdown()
}

// Door is a bound listener.
type Door struct {
	listener  *net.TCPListener
	tlsConfig *tls.Config
	peers     []netip.Prefix
	preAuth   chan struct{}
	// Origin is the exact configured origin, whose authority is the
	// only admitted Host.
	Origin string
	host   string
	budget *budget
}

// bindLoopback listens on 127.0.0.1:port; port 0 picks a free port.
func bindLoopback(port int) (*Door, error) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		if sys.AddressInUse(err) {
			return nil, remoteprotocol.NewError("REMOTE_PORT_BUSY", fmt.Sprintf("Loopback port %d is busy; choose another with --port, or use --port 0 for a free port.", port))
		}
		return nil, err
	}
	host := listener.Addr().String()
	return &Door{listener: listener, Origin: "http://" + host, host: host, budget: &budget{}}, nil
}

// Addr is the bound loopback address.
func (d *Door) Addr() *net.TCPAddr { return d.listener.Addr().(*net.TCPAddr) }

// budget is the door-wide in-flight body reservation.
type budget struct{ used atomic.Int64 }

func (b *budget) reserve(n int) bool {
	for {
		used := b.used.Load()
		if used+int64(n) > InFlightBodyBytes {
			return false
		}
		if b.used.CompareAndSwap(used, used+int64(n)) {
			return true
		}
	}
}
func (b *budget) release(n int) { b.used.Add(-int64(n)) }

// Run serves until ctx ends. Shutdown closes retained sockets, including
// hijacked ones, before joining their workers, then returns the first
// accept or maintenance error.
func (d *Door) Run(ctx context.Context, handler Handler) error {
	serving, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	var (
		mu       sync.Mutex
		retained = map[*net.TCPConn]struct{}{}
		held     = map[netip.Addr]int{}
		workers  sync.WaitGroup
		slots    = make(chan struct{}, Sockets)
		refusals = make(chan struct{}, 2*QueuedRefusals)
	)
	retain := func(c *net.TCPConn) {
		mu.Lock()
		retained[c] = struct{}{}
		mu.Unlock()
	}
	forget := func(c *net.TCPConn) {
		mu.Lock()
		delete(retained, c)
		mu.Unlock()
	}
	var failure error
	for ctx.Err() == nil {
		if err := handler.Maintain(serving); err != nil {
			failure = err
			break
		}
		if err := d.listener.SetDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
			failure = err
			break
		}
		conn, err := d.listener.AcceptTCP()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				failure = err
				break
			}
			var timeout net.Error
			if errors.As(err, &timeout) && timeout.Timeout() {
				continue
			}
			failure = err
			break
		}
		if ctx.Err() != nil {
			conn.Close()
			break
		}
		peer := conn.RemoteAddr().(*net.TCPAddr).AddrPort().Addr()
		if !d.allows(peer) {
			conn.Close()
			continue
		}
		release := func() {}
		if d.tlsConfig != nil {
			// Behind a proxy or on loopback all peers have one address.
			peer = peerOf(peer)
			mu.Lock()
			full := held[peer] >= SocketsPerPeer
			if !full {
				held[peer]++
			}
			mu.Unlock()
			if full {
				conn.Close()
				continue
			}
			release = func() {
				mu.Lock()
				defer mu.Unlock()
				if held[peer]--; held[peer] == 0 {
					delete(held, peer)
				}
			}
		}
		retain(conn)
		select {
		case slots <- struct{}{}:
		default:
			release()
			if d.tlsConfig != nil {
				forget(conn)
				conn.Close()
				continue
			}
			select {
			case refusals <- struct{}{}:
				workers.Add(1)
				go func() {
					defer workers.Done()
					defer func() { <-refusals }()
					defer forget(conn)
					defer conn.Close()
					write(conn, Empty(429), time.Now().Add(Response))
				}()
			default:
				forget(conn)
				conn.Close()
			}
			continue
		}
		workers.Add(1)
		freeSlot := func() { release(); <-slots }
		go func() {
			defer workers.Done()
			defer forget(conn)
			defer conn.Close()
			var transport connection = conn
			if d.tlsConfig != nil {
				secure := tls.Server(conn, d.tlsConfig)
				if secure.SetDeadline(time.Now().Add(Acquisition)) != nil || secure.HandshakeContext(serving) != nil || secure.SetDeadline(time.Time{}) != nil {
					freeSlot()
					return
				}
				transport = secure
			}
			w := d.serve(serving, transport, handler, freeSlot)
			if !w.hijacked {
				freeSlot()
			}
		}()
	}
	d.listener.Close()
	cancel()
	handler.Shutdown()
	mu.Lock()
	for c := range retained {
		c.Close()
	}
	mu.Unlock()
	workers.Wait()
	if ctx.Err() != nil {
		return nil
	}
	return failure
}

// serve acquires one request and answers it. A hijacking handler frees its
// edge slot at once; the tunnel has its own cap.
func (d *Door) serve(ctx context.Context, conn connection, handler Handler, freeSlot func()) (w *writer) {
	w = &writer{conn: conn, header: http.Header{}, freeSlot: freeSlot}
	r, reserved, refusal := d.acquire(ctx, conn, handler)
	if refusal != nil {
		write(conn, refusal, time.Now().Add(Response))
		return w
	}
	defer d.budget.release(reserved)
	if d.preAuth != nil && (strings.HasSuffix(r.RequestURI, "/pair") || strings.HasSuffix(r.RequestURI, "/append")) {
		select {
		case d.preAuth <- struct{}{}:
			defer func() { <-d.preAuth }()
		default:
			write(conn, Empty(429), time.Now().Add(Response))
			return w
		}
	}
	defer func() {
		if p := recover(); p != nil {
			// The handler aborted after committing a response: the stream
			// stays visibly truncated. Any other panic is still a failure.
			if p != http.ErrAbortHandler {
				panic(p)
			}
			w.aborted = true
		}
	}()
	handler.ServeHTTP(w, r)
	if ctx.Err() == nil {
		w.finish()
	}
	return w
}

// acquire reads exactly one request: no pipelining, forwarded authority or
// HTTP transfer encoding. The body is read only after admission.
func (d *Door) acquire(ctx context.Context, conn connection, handler Handler) (*http.Request, int, *Reply) {
	deadline := time.Now().Add(Acquisition)
	var data []byte
	chunk := make([]byte, 1024)
	end := -1
	for end < 0 {
		if len(data) >= HeaderBytes {
			return nil, 0, Empty(413)
		}
		from := max(len(data)-3, 0)
		if refusal := read(conn, &data, chunk, deadline); refusal != nil {
			return nil, 0, refusal
		}
		if p := bytes.Index(data[from:], []byte("\r\n\r\n")); p >= 0 {
			end = from + p + 4
		}
	}
	if end > HeaderBytes {
		return nil, 0, Empty(413)
	}
	for i, b := range data[:end] {
		if b == '\n' && (i == 0 || data[i-1] != '\r') || b == '\r' && (i+1 >= len(data) || data[i+1] != '\n') {
			return nil, 0, Empty(400)
		}
	}
	head, ok := parseHead(data[:end-2])
	if !ok {
		return nil, 0, Empty(400)
	}
	header := http.Header{}
	var host, contentLength *string
	for _, field := range head.fields {
		name := strings.ToLower(field[0])
		if d.preAuth != nil && (name == "forwarded" || strings.HasPrefix(name, "x-forwarded-")) {
			continue
		}
		key := textproto.CanonicalMIMEHeaderKey(name)
		if _, seen := header[key]; seen || slices.Contains([]string{"transfer-encoding", "authorization", "forwarded", "x-forwarded-host", "x-forwarded-proto"}, name) {
			return nil, 0, Empty(400)
		}
		value := field[1]
		if !utf8.ValidString(value) {
			return nil, 0, Empty(400)
		}
		header[key] = []string{value}
		switch name {
		case "host":
			host = &value
		case "content-length":
			contentLength = &value
		}
	}
	size := 0
	if contentLength != nil {
		value := *contentLength
		if value == "" || strings.ContainsFunc(value, func(r rune) bool { return r < '0' || r > '9' }) || len(value) > 1 && value[0] == '0' {
			return nil, 0, Empty(400)
		}
		n, err := strconv.ParseUint(value, 10, 63)
		if err != nil || n > uint64(BodyBytes) {
			return nil, 0, Empty(413)
		}
		size = int(n)
	}
	// Exact numeric authority defeats DNS rebinding; no alias is admitted.
	if host == nil || *host != d.host {
		return nil, 0, d.refuseHost(host, head.method, header)
	}
	path := head.target
	if !Target(path) {
		route, query, ok := strings.Cut(path, "?")
		if !ok || !ExtraAppPath(route) || !appQuery(query) || !handler.ExtraAppRoute(route) || !targetWithApp(path, true) {
			return nil, 0, Empty(400)
		}
	}
	u, err := url.ParseRequestURI(path)
	if err != nil {
		// The grammar above already admitted the target; keep its bytes.
		route, query, _ := strings.Cut(path, "?")
		u = &url.URL{Path: route, RawQuery: query}
	}
	r := (&http.Request{
		Method:     head.method,
		URL:        u,
		Proto:      "HTTP/1.1",
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header:     header,
		Body:       http.NoBody,
		Host:       *host,
		RequestURI: path,
		RemoteAddr: conn.RemoteAddr().String(),
	}).WithContext(ctx)
	if d.preAuth != nil {
		o := Origin(r)
		if r.Method == "OPTIONS" || o != nil && *o != d.Origin || o == nil && (r.Method != "GET" || Upgrade(r)) {
			return nil, 0, Empty(403)
		}
	}
	if contentLength != nil {
		r.ContentLength = int64(size)
	}
	limit, refusal := handler.Admit(r)
	if refusal != nil {
		return nil, 0, refusal
	}
	// A handler can narrow, never widen, the door-owned body bound.
	if size > min(limit, BodyBytes) {
		return nil, 0, Empty(413)
	}
	// Reserve before reading so concurrent unauthenticated bodies stay
	// bounded.
	if !d.budget.reserve(size) {
		return nil, 0, Empty(429)
	}
	if len(data) > end+size {
		d.budget.release(size)
		return nil, 0, Empty(400)
	}
	body := make([]byte, 0, size)
	body = append(body, data[end:]...)
	data = nil
	chunk = make([]byte, min(max(size-len(body), 0), bodyChunk-1)+1)
	for len(body) < size {
		want := min(size-len(body)+1, len(chunk))
		if refusal := read(conn, &body, chunk[:want], deadline); refusal != nil {
			d.budget.release(size)
			return nil, 0, refusal
		}
	}
	if len(body) != size {
		d.budget.release(size)
		return nil, 0, Empty(400)
	}
	if size > 0 {
		r.Body = &acquiredBody{Reader: bytes.NewReader(body), data: body}
	}
	return r, size, nil
}

// Keep one allocation under the door's reservation while supporting the
// standard streaming Body interface for mounted handlers.
type acquiredBody struct {
	*bytes.Reader
	data []byte
}

func (*acquiredBody) Close() error { return nil }
func payload(r *http.Request) ([]byte, error) {
	if b, ok := r.Body.(*acquiredBody); ok {
		return b.data, nil
	}
	return io.ReadAll(io.LimitReader(r.Body, BodyBytes+1))
}

func read(conn connection, data *[]byte, chunk []byte, deadline time.Time) *Reply {
	if !time.Now().Before(deadline) {
		return Empty(408)
	}
	if conn.SetReadDeadline(deadline) != nil {
		return Empty(400)
	}
	n, err := conn.Read(chunk)
	*data = append(*data, chunk[:n]...)
	if n > 0 {
		return nil
	}
	if err == io.EOF {
		return Empty(400)
	}
	return Empty(408)
}

type head struct {
	method, target string
	fields         [][2]string
}

// parseHead is the request line and fields, CRLF-separated, without the
// final empty line. It admits HTTP/1.1 only, single-space separators, token
// methods and names, and at most HeaderFields fields.
func parseHead(text []byte) (head, bool) {
	var h head
	lines := strings.Split(string(text), "\r\n")
	if len(lines) < 1 || lines[len(lines)-1] != "" {
		return h, false
	}
	lines = lines[:len(lines)-1]
	method, rest, ok := strings.Cut(lines[0], " ")
	if !ok || !token(method) {
		return h, false
	}
	target, version, ok := strings.Cut(rest, " ")
	if !ok || version != "HTTP/1.1" || target == "" || strings.ContainsFunc(target, func(r rune) bool { return r <= ' ' || r >= 0x7f }) {
		return h, false
	}
	h.method, h.target = method, target
	if len(lines)-1 > HeaderFields {
		return h, false
	}
	for _, line := range lines[1:] {
		name, value, ok := strings.Cut(line, ":")
		if !ok || !token(name) {
			return h, false
		}
		value = strings.Trim(value, " \t")
		for _, c := range []byte(value) {
			if c < ' ' && c != '\t' || c == 0x7f {
				return h, false
			}
		}
		h.fields = append(h.fields, [2]string{name, value})
	}
	return h, true
}

func token(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range []byte(s) {
		if c <= ' ' || c >= 0x7f || strings.IndexByte("\"(),/:;<=>?@[\\]{}", c) >= 0 {
			return false
		}
	}
	return true
}

// Head serializes a response head with door-owned framing and absent
// security defaults. length < 0 is an upgrade.
func Head(status int, header [][2]string, length int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "HTTP/1.1 %d Response\r\n", status)
	for _, field := range header {
		if !slices.Contains(framing, field[0]) {
			fmt.Fprintf(&b, "%s: %s\r\n", field[0], field[1])
		}
	}
	for _, field := range SecurityDefaults {
		if !slices.ContainsFunc(header, func(f [2]string) bool { return f[0] == field[0] }) {
			fmt.Fprintf(&b, "%s: %s\r\n", field[0], field[1])
		}
	}
	switch {
	case length >= 0 && status == 304:
		b.WriteString("connection: close\r\n\r\n")
	case length >= 0:
		fmt.Fprintf(&b, "content-length: %d\r\nconnection: close\r\n\r\n", length)
	default:
		b.WriteString("connection: upgrade\r\nupgrade: websocket\r\n\r\n")
	}
	return b.String()
}

// write sends one complete reply, then waits for the peer's EOF.
func write(conn connection, reply *Reply, deadline time.Time) {
	if conn.SetWriteDeadline(deadline) != nil {
		return
	}
	if _, err := conn.Write(append([]byte(Head(reply.Status, reply.Header, len(reply.Body))), reply.Body...)); err != nil {
		return
	}
	finish(conn, deadline)
}

// finish half-closes and waits, within the reply deadline and the drain
// budget, for the peer's EOF: a close with unread input can reset a fully
// written reply.
func finish(conn connection, deadline time.Time) {
	if conn.CloseWrite() != nil || conn.SetReadDeadline(deadline) != nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(conn, DrainBytes))
}

// writer is the handler's ResponseWriter. A reply with a declared length is
// written as it goes; any other is buffered and framed when the handler
// returns.
type writer struct {
	conn              connection
	header            http.Header
	status            int
	buffered          bytes.Buffer
	streaming         bool
	declared, written int64
	deadline          time.Time
	hijacked, aborted bool
	freeSlot          func()
}

func (w *writer) Header() http.Header { return w.header }

func (w *writer) WriteHeader(status int) {
	if w.status != 0 || w.hijacked {
		return
	}
	w.status = status
	if length := w.header.Get("Content-Length"); length != "" || status == 304 {
		n, err := strconv.ParseInt(length, 10, 64)
		if status == 304 {
			n, err = 0, nil
		}
		if err == nil && n >= 0 {
			w.streaming, w.declared = true, n
			w.send([]byte(Head(status, w.fields(), int(n))))
		}
	}
}

func (w *writer) Write(p []byte) (int, error) {
	if w.hijacked {
		return 0, http.ErrHijacked
	}
	if w.status == 0 {
		w.WriteHeader(200)
	}
	if !w.streaming {
		return w.buffered.Write(p)
	}
	if w.written+int64(len(p)) > w.declared {
		return 0, http.ErrContentLength
	}
	if err := w.send(p); err != nil {
		return 0, err
	}
	w.written += int64(len(p))
	return len(p), nil
}

func (w *writer) send(p []byte) error {
	if w.deadline.IsZero() {
		w.deadline = time.Now().Add(Response)
		if err := w.conn.SetWriteDeadline(w.deadline); err != nil {
			return err
		}
	}
	_, err := w.conn.Write(p)
	return err
}

// SetWriteDeadline replaces the default reply deadline for a stream.
func (w *writer) SetWriteDeadline(deadline time.Time) error {
	w.deadline = deadline
	return w.conn.SetWriteDeadline(deadline)
}

// Hijack hands the socket to the handler. The worker keeps it retained so
// shutdown still closes it, but frees its edge slot.
func (w *writer) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if w.hijacked || w.status != 0 {
		return nil, nil, http.ErrHijacked
	}
	w.hijacked = true
	w.freeSlot()
	if err := w.conn.SetDeadline(time.Time{}); err != nil {
		return nil, nil, err
	}
	return w.conn, bufio.NewReadWriter(bufio.NewReader(w.conn), bufio.NewWriter(w.conn)), nil
}

// fields are the handler's headers, lowercase and in name order.
func (w *writer) fields() [][2]string {
	names := make([]string, 0, len(w.header))
	for name := range w.header {
		names = append(names, name)
	}
	sort.Strings(names)
	var out [][2]string
	for _, name := range names {
		for _, value := range w.header[name] {
			out = append(out, [2]string{strings.ToLower(name), value})
		}
	}
	return out
}

func (w *writer) finish() {
	if w.hijacked || w.aborted {
		return
	}
	if w.status == 0 {
		w.WriteHeader(200)
	}
	if w.streaming {
		if w.written == w.declared {
			finish(w.conn, w.deadline)
		}
		return
	}
	w.send(append([]byte(Head(w.status, w.fields(), w.buffered.Len())), w.buffered.Bytes()...))
	finish(w.conn, w.deadline)
}

// Upgrade reports an Upgrade field or an upgrade Connection token.
func Upgrade(r *http.Request) bool {
	if len(r.Header.Values("Upgrade")) != 0 {
		return true
	}
	for token := range strings.SplitSeq(r.Header.Get("Connection"), ",") {
		if strings.EqualFold(strings.TrimSpace(token), "upgrade") {
			return true
		}
	}
	return false
}

// Origin is the request's single Origin field, if any.
func Origin(r *http.Request) *string {
	if values := r.Header.Values("Origin"); len(values) == 1 {
		return &values[0]
	}
	return nil
}
