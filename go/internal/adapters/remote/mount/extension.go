package mount

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

var invalid = errors.New("invalid extension response")

type endpoint struct {
	path     string
	identity os.FileInfo
}

func (m *Mounts) socket() (endpoint, error) {
	dir := filepath.Join(m.cfg.Root, extension)
	path := filepath.Join(dir, "door.sock")
	var ep endpoint
	for _, item := range []struct {
		path string
		kind os.FileMode
	}{{dir, os.ModeDir}, {path, os.ModeSocket}} {
		info, err := os.Lstat(item.path)
		if err != nil {
			return ep, err
		}
		if info.Mode().Type() != item.kind || info.Mode().Perm()&0077 != 0 || !sys.FileOwnedByEffectiveUser(info) {
			return ep, os.ErrPermission
		}
		ep = endpoint{path, info}
	}
	return ep, nil
}

func (m *Mounts) connect(ctx context.Context, ep endpoint) (net.Conn, error) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return nil, context.DeadlineExceeded
	}
	c, err := (&net.Dialer{}).DialContext(ctx, "unix", ep.path)
	if err != nil {
		return nil, err
	}
	current, err := m.socket()
	if err != nil || !os.SameFile(ep.identity, current.identity) {
		c.Close()
		return nil, os.ErrPermission
	}
	if err := c.SetDeadline(deadline); err != nil {
		c.Close()
		return nil, err
	}
	if !m.retain(c) {
		return nil, net.ErrClosed
	}
	return c, nil
}

// Only these fields cross the browser boundary. The host, mount, context,
// connection, content length and optional object origin are reconstructed.
var forwarded = []string{"Accept", "Accept-Language", "Content-Type", "If-Modified-Since", "If-None-Match", "Sec-WebSocket-Extensions", "Sec-WebSocket-Key", "Sec-WebSocket-Protocol", "Sec-WebSocket-Version"}

func (m *Mounts) forward(c net.Conn, r *http.Request, target route, body []byte, owner *session.Admitted, id string) (response, error) {
	var head bytes.Buffer
	fmt.Fprintf(&head, "%s %s HTTP/1.1\r\nhost: %s\r\ntmt-mount: %s\r\n", r.Method, target.rest, m.host, m.path())
	if site := r.Header.Get("Origin"); site != "" {
		fmt.Fprintf(&head, "origin: %s\r\n", site)
	}
	for _, key := range forwarded {
		for _, value := range r.Header.Values(key) {
			if strings.ContainsAny(value, "\r\n") {
				return response{}, invalid
			}
			fmt.Fprintf(&head, "%s: %s\r\n", strings.ToLower(key), value)
		}
	}
	if id != "" {
		fmt.Fprintf(&head, "tmt-origin: %s\r\n", id)
	}
	if owner != nil {
		fmt.Fprintf(&head, "tmt-device-context: %s\r\n", owner.Context.HeaderValue())
	}
	if target.upgrade {
		head.WriteString("connection: upgrade\r\nupgrade: websocket\r\n")
	} else {
		head.WriteString("connection: close\r\n")
	}
	fmt.Fprintf(&head, "content-length: %d\r\n\r\n", len(body))
	request := net.Buffers{head.Bytes(), body}
	n, err := request.WriteTo(c)
	if err != nil && n < int64(head.Len()) {
		return response{}, err
	}
	// An extension can refuse on the head alone and close during the body
	// write. Read its reply under the original deadline without retrying.
	return readHead(c)
}

type response struct {
	status int
	header http.Header
	reader *bufio.Reader
}

const headerBytes = 8 << 10
const headerFields = 32

// Read the raw head before any HTTP library can merge duplicate framing
// fields, unfold continuation lines or decode a transfer encoding.
func readHead(c net.Conn) (response, error) {
	result := response{reader: bufio.NewReaderSize(c, headerBytes), header: make(http.Header)}
	remaining := headerBytes
	for lineNo := 0; ; lineNo++ {
		line, err := result.reader.ReadSlice('\n')
		remaining -= len(line)
		if err != nil || remaining < 0 || !bytes.HasSuffix(line, []byte("\r\n")) || !utf8.Valid(line) {
			return result, invalid
		}
		text := string(line[:len(line)-2])
		if strings.IndexFunc(text, func(r rune) bool { return r < 32 && r != '\t' || r == 127 }) >= 0 {
			return result, invalid
		}
		if lineNo == 0 {
			status, ok := strings.CutPrefix(text, "HTTP/1.1 ")
			if !ok || len(status) < 3 || len(status) > 3 && status[3] != ' ' {
				return result, invalid
			}
			result.status, err = strconv.Atoi(status[:3])
			if err != nil || result.status < 100 {
				return result, invalid
			}
			continue
		}
		if text == "" {
			return result, nil
		}
		name, value, ok := strings.Cut(text, ":")
		if !ok || lineNo > headerFields || name == "" {
			return result, invalid
		}
		for _, r := range name {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", r)) {
				return result, invalid
			}
		}
		name = http.CanonicalHeaderKey(name)
		if name == "Transfer-Encoding" || name != "Set-Cookie" && result.header[name] != nil {
			return result, invalid
		}
		result.header.Add(name, strings.Trim(value, " \t"))
	}
}

func (r response) length(limit int) (int64, error) {
	value := r.header.Get("Content-Length")
	if r.header["Content-Length"] == nil && (r.status == 204 || r.status == 304) {
		value = "0"
	}
	n, err := strconv.ParseUint(value, 10, 63)
	if err != nil || n > uint64(limit) || uint64(r.reader.Buffered()) > n {
		return 0, invalid
	}
	return int64(n), nil
}
func defaults(h http.Header) {
	for name, value := range map[string]string{"Cache-Control": "no-store", "Content-Security-Policy": "default-src 'none'; base-uri 'none'; frame-ancestors 'none'", "Referrer-Policy": "no-referrer", "X-Content-Type-Options": "nosniff"} {
		if h.Get(name) == "" {
			h.Set(name, value)
		}
	}
}
func (r response) project(h http.Header, public bool) {
	for name, values := range r.header {
		switch name {
		case "Connection", "Content-Length", "Keep-Alive", "Transfer-Encoding", "Upgrade", "Set-Cookie":
			continue
		case "Cache-Control":
			if public {
				continue
			}
		case "Referrer-Policy":
			if values[0] != "no-referrer" && values[0] != "same-origin" {
				continue
			}
		}
		h[name] = values
	}
	defaults(h)
}
func relayHTTP(ctx context.Context, w http.ResponseWriter, r response, public bool) {
	length, err := r.length(maxReply)
	if r.status < 200 || r.status > 599 || err != nil {
		refuse(w, 502)
		return
	}
	deadline, _ := ctx.Deadline()
	_ = http.NewResponseController(w).SetWriteDeadline(deadline)
	r.project(w.Header(), public)
	if r.status != 304 {
		w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	}
	w.Header().Set("Connection", "close")
	w.WriteHeader(r.status)
	// A short extension body after publication remains visibly truncated.
	_, _ = io.CopyN(w, r.reader, length)
}

func (m *Mounts) callback(ctx context.Context, method, path, headers string, body []byte, check func(response) error) error {
	if !m.begin() {
		return net.ErrClosed
	}
	defer m.workers.Done()
	ctx, cancel := context.WithTimeout(ctx, callbackWait)
	defer cancel()
	socket, err := m.socket()
	if err != nil {
		return err
	}
	conn, err := m.connect(ctx, socket)
	if err != nil {
		return err
	}
	defer m.release(conn)
	if _, err := fmt.Fprintf(conn, "%s %s HTTP/1.1\r\nHost: %s\r\n%sTmt-Mount: %s\r\nConnection: close\r\n\r\n", method, path, m.host, headers, m.path()); err != nil {
		return err
	}
	if len(body) != 0 {
		if _, err := conn.Write(body); err != nil {
			return err
		}
	}
	reply, err := readHead(conn)
	if err != nil {
		return err
	}
	if err := check(reply); err != nil {
		return err
	}
	current, err := m.socket()
	if err != nil || !os.SameFile(socket.identity, current.identity) {
		return os.ErrPermission
	}
	return nil
}
func (m *Mounts) DeviceEvent(ctx context.Context, event map[string]any) bool {
	body, err := json.Marshal(event)
	if err != nil || len(body) > maxBody {
		return false
	}
	headers := fmt.Sprintf("tmt-device-event: 1\r\nContent-Type: application/json\r\nContent-Length: %d\r\n", len(body))
	return m.callback(ctx, "POST", "/.tmt/remote/device-events", headers, body, func(r response) error {
		if r.status < 200 || r.status >= 300 {
			return invalid
		}
		return nil
	}) == nil
}

// Describe admits transport and JSON. R6a's shell owner validates the
// module schema, applies feature compatibility and owns display caching.
func (m *Mounts) Describe(ctx context.Context, name string) ([]byte, error) {
	if name != extension {
		return nil, os.ErrNotExist
	}
	var body jsontext.Value
	features := "modules, home"
	if m.cfg.Guests != nil {
		features += ", hub"
	}
	err := m.callback(ctx, "GET", "/.tmt/remote/describe", "tmt-describe: 1\r\ntmt-describe-features: "+features+"\r\n", nil, func(r response) error {
		if r.status != 200 || r.header.Get("Content-Type") != "application/json" {
			return invalid
		}
		n, err := r.length(maxDescribe)
		if err != nil {
			return err
		}
		body = make([]byte, n)
		if _, err := io.ReadFull(r.reader, body); err != nil {
			return err
		}
		if body.Kind() != '{' || !body.IsValid() {
			return invalid
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return body, nil
}

// SocketIdentity fences cached display data to this registration's live socket.
func (m *Mounts) SocketIdentity(name string) os.FileInfo {
	if name != extension {
		return nil
	}
	ep, err := m.socket()
	if err != nil {
		return nil
	}
	return ep.identity
}
