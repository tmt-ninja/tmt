// Package mount admits the static Remote extension mount, reader entries
// and private callbacks. The HTTP door owns request framing and acquisition.
package mount

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

const (
	extension    = "colab"
	maxBody      = 64 << 10
	maxReply     = 16 << 20
	maxTunnels   = 16
	tunnelIdle   = 120 * time.Second
	responseWait = 15 * time.Second
	callbackWait = time.Second
	maxDescribe  = 16 << 10
	shellWait    = 300 * time.Millisecond
	retryAfter   = "5"
)

type Sessions interface {
	ContextFor(context.Context, *string, *string) (session.Admitted, bool)
}

// Ticket is a pending object origin. It can be established only after the
// browser's 101 and closes on every rollback or transport exit.
type Ticket interface {
	BindTransport(func())
	Establish()
	Close()
}

// Trace receives borrowed WebSocket bytes for metadata-only diagnostics.
type Trace interface {
	Observe(browser bool, p []byte)
	Close(reason string)
}
type Config struct {
	Trace                func(auth, upgrade time.Duration) Trace
	PublicRefusal        func(http.ResponseWriter, string, int)
	Root, Origin, Prefix string
	Sessions             Sessions
	Shell                func(context.Context, session.Admitted) ([]byte, error)
	// Prepare coalesces activation and returns an optional pending origin.
	// No object channel is a valid downgrade to an ordinary WebSocket.
	Prepare    func(context.Context, string, *session.OwnerBinding) (string, Ticket)
	ObjectRead func(http.ResponseWriter, *http.Request, string, string) error
	// OwnerOnly is the mount of a network entry: every request, assets and file
	// reads included, needs a live session of the owner's confirmed browser.
	// Everyone else gets the same 404, before the extension hears of them.
	OwnerOnly bool
	// Guests is set on a hub, whose network entry also lets other people's
	// browsers through while it answers true. What they get there is Colab's to say.
	Guests func(context.Context) bool
	// SignIn is where a hub sends a page load that has no live session.
	SignIn string
}

type Mounts struct {
	cfg        Config
	host, base string
	idle       time.Duration
	slots      chan struct{}
	mu         sync.Mutex
	stopped    bool
	active     map[net.Conn]struct{}
	workers    sync.WaitGroup
}

func New(cfg Config) *Mounts {
	return &Mounts{cfg: cfg, host: originHost(cfg.Origin), base: cfg.Prefix + "/x/", idle: tunnelIdle, slots: make(chan struct{}, maxTunnels), active: make(map[net.Conn]struct{})}
}
func originHost(origin string) string {
	_, host, _ := strings.Cut(origin, "://")
	return host
}
func (m *Mounts) Base() string { return m.base }
func (m *Mounts) path() string { return m.base + extension + "/" }

func (m *Mounts) begin() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return false
	}
	m.workers.Add(1)
	return true
}
func (m *Mounts) retain(c net.Conn) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		c.Close()
		return false
	}
	m.active[c] = struct{}{}
	return true
}
func (m *Mounts) release(c net.Conn) {
	c.Close()
	m.mu.Lock()
	delete(m.active, c)
	m.mu.Unlock()
}

// Shutdown interrupts outstanding extension requests and both halves of
// every adopted tunnel, then joins their owners before returning.
func (m *Mounts) Shutdown() {
	m.mu.Lock()
	m.stopped = true
	var conns []net.Conn
	for c := range m.active {
		conns = append(conns, c)
	}
	m.mu.Unlock()
	for _, c := range conns {
		c.Close()
	}
	m.workers.Wait()
}

// PublicEntry is an exact short reader entry, /read/<id>.
func PublicEntry(path string) bool {
	id, ok := strings.CutPrefix(path, "/read/")
	if !ok || len(id) < 4 || len(id) > 64 {
		return false
	}
	return identifier(id)
}

func identifier(id string) bool {
	if id == "" {
		return false
	}
	for _, c := range []byte(id) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// AppFamily confines a root to the same short ASCII segments as the door.
func AppFamily(path, family string) bool {
	if path == family || path == family+"/" {
		return true
	}
	rest, ok := strings.CutPrefix(path, family+"/")
	if !ok || len(rest) > 160 {
		return false
	}
	for part := range strings.SplitSeq(rest, "/") {
		if !identifier(part) {
			return false
		}
	}
	return true
}

func (m *Mounts) ExtensionOf(target string) (name, path string, ok bool) {
	bare, _, _ := strings.Cut(target, "?")
	bare, _, _ = strings.Cut(bare, "#")
	if strings.HasPrefix(bare, m.path()) || PublicEntry(target) || AppFamily(bare, "/colab") {
		return extension, m.path(), true
	}
	return "", "", false
}

func safeTarget(path string) bool {
	if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "%?#\\") || strings.Contains(path, "//") {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	for _, c := range path {
		if c <= 32 || c == 127 {
			return false
		}
	}
	return true
}

type route struct {
	rest                   string
	public, upgrade, shell bool
	requested              *string
	object                 string
}

func hasUpgrade(h http.Header) bool {
	for _, field := range h.Values("Connection") {
		for token := range strings.SplitSeq(field, ",") {
			if strings.EqualFold(strings.TrimSpace(token), "upgrade") {
				return true
			}
		}
	}
	return false
}

func (m *Mounts) admit(r *http.Request) (route, int) {
	var target route
	if r.Host != m.host || len(r.Header.Values("Origin")) > 1 || len(r.Header.Values("Upgrade")) > 1 {
		return target, 400
	}
	path, query, hasQuery := strings.Cut(r.RequestURI, "?")
	if !safeTarget(path) {
		return target, 404
	}
	upgrade := r.Header.Get("Upgrade") != ""
	target.upgrade = upgrade
	switch {
	case PublicEntry(r.RequestURI) && !m.cfg.OwnerOnly:
		target.rest = path
		target.public = true
	case path == m.base+"-/shell" && !hasQuery && m.cfg.Shell != nil:
		target.shell = true
	case strings.HasPrefix(path, m.path()):
		target.rest = path[len(m.path())-1:]
		if target.rest == "/.tmt" || strings.HasPrefix(target.rest, "/.tmt/") {
			return target, 404
		}
		if token, ok := strings.CutPrefix(target.rest, "/objects/read/"); ok {
			if m.cfg.ObjectRead == nil || token == "" || hasQuery {
				return target, 404
			}
			target.object = token
		}
		if hasQuery {
			id, ok := strings.CutPrefix(query, "tmt-session=")
			if !upgrade || !ok || !remoteprotocol.CoreID(id) || id[14] != '4' || !strings.ContainsRune("89ab", rune(id[19])) {
				return target, 404
			}
			target.requested = &id
		}
	default:
		return target, 404
	}
	if target.public || target.shell || target.object != "" {
		if r.Method != "GET" || upgrade || r.ContentLength != 0 {
			return target, 404
		}
	} else {
		switch r.Method {
		case "GET", "POST", "PUT", "PATCH", "DELETE":
		default:
			return target, 404
		}
		if upgrade && r.Method != "GET" {
			return target, 404
		}
	}
	site := r.Header.Values("Origin")
	if len(site) == 0 && (upgrade || r.Method != "GET") || len(site) == 1 && site[0] != m.cfg.Origin || r.Header.Get("Sec-Fetch-Site") == "cross-site" ||
		!target.public && !SameOriginFetch(r) {
		return target, 403
	}
	if upgrade && (!strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || !hasUpgrade(r.Header)) {
		return target, 400
	}
	if r.ContentLength < 0 || len(r.TransferEncoding) > 0 {
		return target, 400
	}
	if r.ContentLength > maxBody {
		return target, 413
	}
	return target, 0
}

// Admit returns the acquisition bound or a refusal status before any body read.
func (m *Mounts) Admit(r *http.Request) (limit, status int) {
	target, status := m.admit(r)
	if status != 0 || target.public || target.shell || target.object != "" {
		return 0, status
	}
	return maxBody, 0
}

// SameOriginFetch reports whether a request may use the door cookie. A browser
// attaches that cookie to requests from any page on this host, another port
// included (same-site), so an authenticated route admits only the door's own
// pages, a top-level GET navigation the person started ("none"), or a client
// that sends no fetch metadata.
func SameOriginFetch(r *http.Request) bool {
	site := r.Header.Values("Sec-Fetch-Site")
	switch {
	case len(site) == 0:
		return true
	case len(site) > 1:
		return false
	case site[0] == "same-origin":
		return true
	default:
		return site[0] == "none" && r.Method == "GET" && r.Header.Get("Upgrade") == ""
	}
}

func (m *Mounts) owner(r *http.Request, id *string) (session.Admitted, bool) {
	cookies := r.Header.Values("Cookie")
	if m.cfg.Sessions == nil || len(cookies) != 1 {
		return session.Admitted{}, false
	}
	return m.cfg.Sessions.ContextFor(r.Context(), &cookies[0], id)
}

// Passes reports whether this device gets through the mount of a network entry.
func (m *Mounts) Passes(ctx context.Context, d session.DeviceContext) bool {
	return d.RemoteOwner() || m.cfg.Guests != nil && d.OtherPerson() && m.cfg.Guests(ctx)
}

type publicWriter struct {
	http.ResponseWriter
	render func(http.ResponseWriter, string, int)
	path   string
}

func (w publicWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func refuse(w http.ResponseWriter, status int) {
	if public, ok := w.(publicWriter); ok {
		public.render(public.ResponseWriter, public.path, status)
		return
	}
	defaults(w.Header())
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	io.WriteString(w, "{}")
}

func (m *Mounts) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	target, status := m.admit(r)
	if target.public && m.cfg.PublicRefusal != nil {
		w = publicWriter{ResponseWriter: w, render: m.cfg.PublicRefusal, path: r.RequestURI}
	}
	if status != 0 {
		refuse(w, status)
		return
	}
	// Acquisition is bounded by the door. Resolve authority only once the
	// entire request is present, before reserving any extension resources.
	var body []byte
	if r.Body != nil && r.Body != http.NoBody {
		var err error
		body, err = io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		if err != nil || int64(len(body)) != r.ContentLength {
			refuse(w, 400)
			return
		}
	}
	if !m.begin() {
		refuse(w, 503)
		return
	}
	defer m.workers.Done()
	if m.cfg.OwnerOnly {
		a, ok := m.owner(r, target.requested)
		if !ok && m.cfg.SignIn != "" && target.rest == "/" && r.Header.Get("Sec-Fetch-Mode") == "navigate" {
			defaults(w.Header())
			w.Header().Set("Location", m.cfg.SignIn)
			w.WriteHeader(http.StatusSeeOther)
			return
		}
		if !ok || !m.Passes(r.Context(), a.Context) {
			refuse(w, 404)
			return
		}
	}
	if target.object != "" {
		// ObjectRead owns every status. Errors after commitment must truncate the stream.
		if err := m.cfg.ObjectRead(w, r, extension, target.object); err != nil {
			panic(http.ErrAbortHandler)
		}
		return
	}
	started := time.Now()
	var owner *session.Admitted
	if !target.public {
		if a, ok := m.owner(r, target.requested); ok {
			owner = &a
		}
		if target.requested != nil && owner == nil {
			refuse(w, 404)
			return
		}
	}
	if target.shell {
		ctx, cancel := context.WithTimeout(r.Context(), shellWait)
		defer cancel()
		m.renderOwner(w, r, owner, func(a session.Admitted) ([]byte, error) {
			b, err := m.cfg.Shell(ctx, a)
			if err == nil {
				err = ctx.Err()
			}
			return b, err
		})
		return
	}
	authenticated := time.Now()
	socket, err := m.socket()
	if err != nil {
		refuse(w, 404)
		return
	}
	if target.upgrade {
		select {
		case m.slots <- struct{}{}:
			defer func() { <-m.slots }()
		default:
			w.Header().Set("Retry-After", retryAfter)
			refuse(w, 503)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), responseWait)
	defer cancel()
	var id string
	var ticket Ticket
	if target.upgrade && m.cfg.Prepare != nil {
		var binding *session.OwnerBinding
		if owner != nil {
			binding = &session.OwnerBinding{Session: owner.Session, DeviceID: owner.Context.DeviceID, GrantRevision: owner.Context.GrantRevision}
		}
		id, ticket = m.cfg.Prepare(ctx, extension, binding)
		if ticket != nil {
			defer ticket.Close()
		}
		if ticket == nil || !remoteprotocol.CoreID(id) || id[14] != '4' || !strings.ContainsRune("89ab", rune(id[19])) {
			id = ""
			ticket = nil
		}
	}
	conn, err := m.connect(ctx, socket)
	if err != nil {
		refuse(w, 503)
		return
	}
	defer m.release(conn)
	reply, err := m.forward(conn, r, target, body, owner, id)
	if err != nil {
		refuse(w, 502)
		return
	}
	if reply.status == 101 && target.upgrade {
		m.upgrade(ctx, w, conn, reply, owner, ticket, started, authenticated)
		return
	}
	relayHTTP(ctx, w, reply, target.public)
}

// ReadOwner checks a browser session on both sides of potentially cached or slow work.
func (m *Mounts) ReadOwner(w http.ResponseWriter, r *http.Request, render func(session.Admitted) ([]byte, error)) {
	a, ok := m.owner(r, nil)
	if !ok {
		refuse(w, 404)
		return
	}
	m.renderOwner(w, r, &a, render)
}
func (m *Mounts) renderOwner(w http.ResponseWriter, r *http.Request, owner *session.Admitted, render func(session.Admitted) ([]byte, error)) {
	if owner == nil || owner.Session.Ended() {
		refuse(w, 404)
		return
	}
	body, err := render(*owner)
	current, ok := m.owner(r, nil)
	if err != nil || r.Context().Err() != nil || !ok || owner.Session.Ended() || current.Session.Ended() || current.Context.DeviceID != owner.Context.DeviceID || current.Context.GrantRevision != owner.Context.GrantRevision {
		refuse(w, 404)
		return
	}
	defaults(w.Header())
	w.Header().Set("Content-Type", "application/json")
	w.Write(body)
}

// Registrations describes the static mounted extensions for restart
// comparison. The values come from the same limits enforced by the mount.
func Registrations() []map[string]any {
	return []map[string]any{{
		"name": extension, "tunnels": maxTunnels, "bodyBytes": maxBody,
		"replyBytes": maxReply, "tunnelIdleMs": tunnelIdle.Milliseconds(), "objects": "local",
	}}
}
