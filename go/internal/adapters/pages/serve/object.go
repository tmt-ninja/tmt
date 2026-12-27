package serve

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	objects "github.com/tmt-ninja/tmt/go/internal/extobjects"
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

// Only the socket read loop changes the binding. Never carry a transfer
// across a different page, epoch, origin or object channel generation.
type mountedObjects struct {
	origin       string
	hello, bound scope
	client       *objectchannel.Client
	peer         *objectchannel.Peer
	history      *attachmentHistory
	// The one fold an object request resolved against, valid for exactly its
	// scope and revision. It ends with the request and with the peer.
	fold *pageFold
}

type pageFold struct {
	scope scope
	view  *page.View
}

func (p *peer) objectRequest(ctx context.Context, f frame) error {
	// One fold serves every selector of this request. Released checks keep
	// only their descriptor, so an idle peer retains no decoded page.
	defer func() { p.objects.fold = nil }()
	if !colabmodel.ValidGeneratedID(f.RequestID) {
		return colabstore.ErrInvalid
	}
	s := p.server
	s.hub.Lock()
	same := p.scope == f.scope && p.objects.hello == f.scope
	s.hub.Unlock()
	if !same {
		return colabstore.ErrDenied
	}
	if !s.admit() {
		return colabstore.ErrResync
	}
	defer s.admitted.Done()
	reply := func(result object) error {
		return p.send(f.scope, "object-result", object{"requestId": f.RequestID, "result": result})
	}
	fail := func(code string) error { return reply(object{"error": refusedObject(code)}) }
	m := &p.objects
	if m.origin == "" {
		return fail("no-object-channel")
	}
	origin, err := objects.ParseUuid4(m.origin)
	if err != nil {
		return fail("denied")
	}
	// A reader link's socket reads through a mounted context of its own:
	// no owner session, and the channel refuses every write it asks for.
	binding := objectchannel.Binding{Context: objects.Context{Kind: objects.ContextMounted, OriginID: origin}, Reader: true}
	principal := p.reader
	if p.reader == "" {
		device, err := objects.ParseUuid4(p.device.ID)
		if err != nil {
			return fail("denied")
		}
		binding = objectchannel.Binding{Context: objects.Context{Kind: objects.ContextOwnerSession, OriginID: origin, DeviceID: device, GrantRevision: p.device.Revision}}
		principal = p.device.ID
	}
	client, _ := s.objects.Current()
	if client == nil {
		return fail("unavailable")
	}
	if m.peer == nil || m.client != client || m.bound != f.scope {
		wait, cancel := context.WithTimeout(ctx, time.Second)
		err = client.WaitOrigin(wait, origin)
		cancel()
		if err != nil {
			return fail("unavailable")
		}
		sc := f.scope
		peer, err := client.Peer(objectchannel.PeerScope{Binding: binding, Principal: principal, Space: sc.Space, Page: sc.Page, Epoch: sc.Epoch, Authorize: p.objectAuthority(sc), Reference: p.objectReference(sc)})
		if err != nil {
			return fail("unavailable")
		}
		m.peer, m.client, m.bound, m.history = peer, client, sc, nil
	}
	var tag struct{ Method string }
	if json.Unmarshal(f.Request, &tag) == nil && (tag.Method == "history" || tag.Method == "historynext" || tag.Method == "historycancel") {
		result, err := p.historyRequest(ctx, f.scope, f.Request)
		if errors.Is(err, objectchannel.ErrFull) {
			// One history at a time, and only so much of it: no upload is in the way.
			return reply(object{"error": object{"code": "capacity", "limit": "requests"}})
		}
		if err != nil {
			return replyOutcome(reply, fail, nil, err)
		}
		return reply(object{"ok": result})
	}
	if batch, isBatch, err := mintSelectors(f.Request); isBatch {
		if err != nil || !p.mintBatch {
			return fail("invalid")
		}
		return p.mintEach(ctx, f, batch, reply)
	}
	ok, err := m.peer.UploadRequest(ctx, f.Request)
	return replyOutcome(reply, fail, ok, err)
}

// refusedObject is an error the browser reads. A capacity error names its
// limit: past the history, only a peer's unfinished uploads run into one.
func refusedObject(code string) object {
	if code == "capacity" {
		return object{"code": code, "limit": "active-intents"}
	}
	return object{"code": code}
}

// replyOutcome answers one object request's outcome or its refusal code.
func replyOutcome(reply func(object) error, fail func(string) error, ok json.RawMessage, err error) error {
	switch {
	case err == nil:
		return reply(object{"ok": ok})
	case errors.Is(err, objectchannel.ErrUnknown):
		return fail("unknown")
	case errors.Is(err, objectchannel.ErrDenied):
		return fail("denied")
	case errors.Is(err, objectchannel.ErrInvalid):
		return fail("invalid")
	case errors.Is(err, objectchannel.ErrFull):
		return fail("capacity")
	case errors.Is(err, objectchannel.ErrStale):
		return fail("conflict")
	default:
		return fail("unavailable")
	}
}

// mintSelectors reads an httpreadbatch request's selectors, one to
// mintBatch of them.
func mintSelectors(raw []byte) ([]json.RawMessage, bool, error) {
	var req struct {
		Method    string            `json:"method"`
		Selectors []json.RawMessage `json:"selectors"`
	}
	if json.Unmarshal(raw, &req) != nil || req.Method != "httpreadbatch" {
		return nil, false, nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 2 || len(req.Selectors) == 0 || len(req.Selectors) > mintBatch {
		return nil, true, colabstore.ErrInvalid
	}
	return req.Selectors, true, nil
}

// mintEach mints every selected read as one indexed result, in order, then
// ends the batch. A read the peer cannot mint ends the whole batch before
// its first result, as one that cannot mint over HTTP at all.
func (p *peer) mintEach(ctx context.Context, f frame, selectors []json.RawMessage, reply func(object) error) error {
	for i, selector := range selectors {
		request, err := json.Marshal(object{"method": "httpread", "selector": selector})
		if err != nil {
			return err
		}
		ok, err := p.objects.peer.UploadRequest(ctx, request)
		if i == 0 && err == nil && strings.Contains(string(ok), `"http-unavailable"`) {
			return reply(object{"ok": ok})
		}
		item := object{"requestId": f.RequestID, "index": i}
		if err == nil {
			item["result"] = object{"ok": ok}
		} else {
			code := "unavailable"
			switch {
			case errors.Is(err, objectchannel.ErrUnknown):
				code = "unknown"
			case errors.Is(err, objectchannel.ErrDenied):
				code = "denied"
			case errors.Is(err, objectchannel.ErrInvalid):
				code = "invalid"
			case errors.Is(err, objectchannel.ErrFull):
				code = "capacity"
			case errors.Is(err, objectchannel.ErrStale):
				code = "conflict"
			}
			item["result"] = object{"error": refusedObject(code)}
		}
		if err := p.send(f.scope, "object-result", item); err != nil {
			return err
		}
	}
	return reply(object{"ok": object{"result": "mint-end"}})
}

// admitObject is admit for a file request. Only a real refusal is denied: a
// browser gives up on that, and asks again after a check that did not finish.
func (p *peer) admitObject(ctx context.Context, sc scope) error {
	switch err := p.admit(ctx, sc); {
	case err == nil:
		return nil
	case errors.Is(err, errUnchecked) || !refused(err):
		return objectchannel.ErrUnavailable
	}
	return objectchannel.ErrDenied
}

// errUnchecked marks a reader refused because the check did not finish.
var errUnchecked = errors.New("the reader could not be checked")

// refused reports whether an admission error is an answer, rather than a
// store that could not give one.
func refused(err error) bool {
	for _, refusal := range []error{colabstore.ErrDenied, colabstore.ErrStaleEpoch, colabstore.ErrConflict, colabstore.ErrInvalid, colabmodel.ErrInvalid} {
		if errors.Is(err, refusal) {
			return true
		}
	}
	return false
}

func (p *peer) objectAuthority(sc scope) func(context.Context, objects.Method, colabmodel.AttachmentDescriptor, string) ([32]byte, error) {
	s := p.server
	epoch, _ := colabmodel.Decimal(sc.Epoch, false)
	// Reopen the authority on every callback. Decode the source only once
	// for unchanged content, including transfers resumed through status.
	var mu sync.Mutex
	var decoded, sourceDigest string
	return func(ctx context.Context, method objects.Method, d colabmodel.AttachmentDescriptor, base string) ([32]byte, error) {
		var zero [32]byte
		if err := p.admitObject(ctx, sc); err != nil {
			return zero, err
		}
		reader := p.reader != ""
		if method != objects.MethodConfig && !reader {
			// The browser seals the file again under the new key.
			if changed, err := s.freshKey(ctx, sc.Page); err != nil || changed {
				return zero, errors.Join(objectchannel.ErrStale, err)
			}
		}
		snap, err := s.owner.Store.Snapshot(ctx, s.owner.Key, sc.Page)
		if err != nil {
			return zero, err
		}
		a := snap.Authority
		if a.Policy.Epoch != epoch || !reader && (snap.Revoked[p.device.ID] || snap.Devices[p.device.ID] == nil) {
			return zero, objectchannel.ErrDenied
		}
		if method == objects.MethodConfig {
			return a.PageHead.Hash, nil
		}
		// A reader configures its channel and reads; it writes nothing.
		if reader {
			return zero, objectchannel.ErrDenied
		}
		if !a.Policy.Writable() || snap.Frozen || d.Epoch != sc.Epoch || d.MembershipRevision != number(a.PageHead.Revision) {
			return zero, objectchannel.ErrDenied
		}
		switch d.Source.Kind {
		case "document":
			if now, err := snap.ContentRevision(); err != nil || now != base {
				return zero, errors.Join(objectchannel.ErrStale, err)
			}
			mu.Lock()
			defer mu.Unlock()
			if decoded != base {
				v, err := s.attachmentView(ctx, sc.Page)
				if err != nil {
					return zero, err
				}
				source, ok := v.Content["html"].(string)
				hash := sha256.Sum256([]byte(source))
				if now, err := v.ContentRevision(); err != nil || !ok || now != base {
					return zero, errors.Join(objectchannel.ErrStale, err)
				}
				decoded, sourceDigest = base, hex.EncodeToString(hash[:])
			}
			if sourceDigest != d.Source.SourceDigest {
				return zero, objectchannel.ErrStale
			}
		case "message":
			expected, err := colabmodel.MessageAttachmentFence(sc.Space, sc.Page, sc.Epoch, d.MembershipRevision, a.PageHead.Hash, p.device.ID)
			if err != nil || d.Source.WriterID != p.device.ID || expected != base {
				return zero, objectchannel.ErrDenied
			}
		default:
			return zero, objectchannel.ErrDenied
		}
		return a.PageHead.Hash, nil
	}
}

// objectReference resolves a selected attachment in the page this peer reads.
// The returned check reopens the device's admission and the same reference.
// A revision binds the page head, epoch and every stream cut, so an
// unchanged one resolves the same descriptor without decoding the page again:
// a heavy page's images must not hold the peer's other requests.
func (p *peer) objectReference(sc scope) func(context.Context, colabmodel.AttachmentSelector) (colabmodel.AttachmentDescriptor, objectchannel.Check, error) {
	s := p.server
	current := func(ctx context.Context) (string, error) {
		if err := p.admitObject(ctx, sc); err != nil {
			return "", err
		}
		return s.owner.Store.PageRevision(ctx, s.owner.Key, sc.Page)
	}
	resolve := func(ctx context.Context, v *page.View, ref colabmodel.AttachmentSelector) (colabmodel.AttachmentDescriptor, error) {
		d, err := v.ResolveAttachment(ref)
		if errors.Is(err, page.ErrStaleAttachment) {
			return d, objectchannel.ErrStale
		}
		if errors.Is(err, page.ErrAttachmentMissing) && ref.Kind == "message" && p.reader == "" {
			live, _ := colabmodel.Decimal(sc.Epoch, false)
			return s.owner.ResolveHistoricalMessage(ctx, p.device, sc.Page, live, v.Revision, ref)
		}
		if err != nil || d.Epoch != sc.Epoch {
			return d, objectchannel.ErrDenied
		}
		return d, nil
	}
	return func(ctx context.Context, ref colabmodel.AttachmentSelector) (colabmodel.AttachmentDescriptor, objectchannel.Check, error) {
		var none colabmodel.AttachmentDescriptor
		revision, err := current(ctx)
		if err != nil {
			return none, nil, err
		}
		held := p.objects.fold
		if held == nil || held.scope != sc || held.view.Revision != revision {
			p.objects.fold = nil
			v, err := s.attachmentView(ctx, sc.Page)
			if err != nil {
				return none, nil, err
			}
			held = &pageFold{sc, v}
			p.objects.fold = held
		}
		v := held.view
		d, err := resolve(ctx, v, ref)
		if err != nil {
			return d, nil, err
		}
		resolved := v.Revision
		return d, func(ctx context.Context) error {
			revision, err := current(ctx)
			if err != nil || revision == resolved {
				return err
			}
			// A document reference names the revision it was read at.
			if ref.Kind == "document-current" {
				return objectchannel.ErrStale
			}
			v, err := s.attachmentView(ctx, sc.Page)
			if err != nil {
				return err
			}
			again, err := resolve(ctx, v, ref)
			if err == nil && again != d {
				err = objectchannel.ErrStale
			}
			return checked(err)
		}, nil
	}
}

// checked keeps a lasting answer about a reference apart from a check that
// could not finish, which is worth asking again.
func checked(err error) error {
	switch {
	case errors.Is(err, page.ErrStaleAttachment):
		return objectchannel.ErrStale
	case errors.Is(err, page.ErrAttachmentMissing), err != nil && refused(err):
		return objectchannel.ErrDenied
	}
	return err
}
