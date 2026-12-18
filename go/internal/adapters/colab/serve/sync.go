package serve

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

const frameLimit = 64 << 10
const chunkSize = 32 << 10

type scope struct {
	Space string `json:"space"`
	Page  string `json:"page"`
	Epoch string `json:"epoch"`
}
type wireCursor struct {
	Stream    string               `json:"streamId"`
	Namespace colabstore.Namespace `json:"namespace"`
	Seq       string               `json:"seq"`
	Hash      string               `json:"envelopeHash"`
}
type saveHunk struct {
	OldStart uint32  `json:"oldStart"`
	Old      string  `json:"old"`
	New      *string `json:"new"`
}

type frame struct {
	RequestID   string          `json:"requestId"`
	Request     json.RawMessage `json:"request"`
	Attachments json.RawMessage `json:"attachments"`
	Hunks       []saveHunk      `json:"hunks"`
	scope
	Version    int             `json:"version"`
	Type       string          `json:"type"`
	Device     string          `json:"device"`
	Membership string          `json:"membershipRevision"`
	Cursors    []wireCursor    `json:"cursors"`
	Stream     string          `json:"streamId"`
	Seq        string          `json:"seq"`
	Hash       string          `json:"envelopeHash"`
	Envelope   json.RawMessage `json:"envelope"`
	Operation  string          `json:"operationId"`
	Source     json.RawMessage `json:"source"`
	BaseHash   string          `json:"baseSha256"`
	SourceHash string          `json:"sourceSha256"`
	ObjectID   string          `json:"objectId"`
	Index      int             `json:"index"`
	Count      int             `json:"count"`
	Bytes      string          `json:"bytes"`
	Action     string          `json:"action"`
	Body       json.RawMessage `json:"body"`
	Ops        json.RawMessage `json:"ops"`
	Expected   string          `json:"expectedRevision"`
	Data       string          `json:"data"`
}

var required = map[string]string{
	"object": "requestId request", "usage": "", "compact": "",
	"metadata": "operationId expectedRevision action body",
	"blocks":   "operationId ops",
	"work":     "operationId action body",
	"hello":    "device membershipRevision cursors", "subscribe": "cursors", "ack": "cursors",
	"append": "streamId seq envelopeHash envelope", "chunk": "objectId envelopeHash index count bytes",
	"save": "operationId baseSha256 sourceSha256 source", "savestatus": "operationId", "awareness": "device data",
}

func parseFrame(raw []byte) (frame, error) {
	var f frame
	var fields map[string]json.RawMessage
	if len(raw) > frameLimit || strict(raw, &f) != nil || json.Unmarshal(raw, &fields) != nil || f.Version != 1 || !colabmodel.ValidGeneratedID(f.Page) || f.Page == colabmodel.SpaceScopePage || !colabmodel.ValidSpaceID(f.Space) {
		return f, colabstore.ErrInvalid
	}
	names, ok := required[f.Type]
	if !ok {
		return f, colabstore.ErrInvalid
	}
	keys := strings.Fields(names)
	if _, present := fields["hunks"]; present {
		if f.Type != "save" || len(f.Hunks) == 0 || len(f.Hunks) > 64 {
			return f, colabstore.ErrInvalid
		}
		for _, h := range f.Hunks {
			if h.OldStart == 0 || h.Old == "" || h.New == nil {
				return f, colabstore.ErrInvalid
			}
		}
		keys = append(keys, "hunks")
	}
	if f.Attachments != nil {
		if (f.Type != "save" && f.Type != "blocks") || len(f.Hunks) != 0 {
			return f, colabstore.ErrInvalid
		}
		keys = append(keys, "attachments")
	}
	if len(fields) != len(keys)+5 {
		return f, colabstore.ErrInvalid
	}
	for _, name := range keys {
		if v := fields[name]; len(v) == 0 || string(v) == "null" {
			return f, colabstore.ErrInvalid
		}
	}
	if _, ok := colabmodel.Decimal(f.Epoch, false); !ok {
		return f, colabstore.ErrInvalid
	}
	return f, nil
}

type transfer struct {
	start        frame
	id, hash     string
	count, index int
	data         []byte
	deadline     time.Time
}

// The browser acknowledges each wire frame after ordered admission, including
// partial chunks. A live publication can span many more frames than the
// admission window. Never wait for an ACK while holding the shared hub.
const frameWindow = 8

type deliveryWindow struct {
	sync.Mutex
	active      bool
	outstanding int
	pending     [][]byte
	bytes       int
}

type peer struct {
	output         deliveryWindow
	objects        mountedObjects
	mintBatch      bool
	server         *Server
	conn           *websocket.Conn
	device         colabstore.DeviceContext
	scope          scope
	subscribed     bool
	waitingForAck  bool // under hub, cleared on a concurrent publication
	batchReply     bool // under hub, keep the batch receipt ahead of a required resync
	partial        *transfer
	commitPosition bool
	reader         string // a reader session's principal; such a peer only reads
}

// admit checks the peer's current authority for one page scope: an owner
// device's grant, or a reader session against the live owner log.
func (p *peer) admit(ctx context.Context, sc scope) error {
	if p.reader != "" {
		_, err := p.server.checkReader(ctx, p.reader, sc)
		return err
	}
	epoch, _ := colabmodel.Decimal(sc.Epoch, false)
	return p.server.owner.Store.AdmitDevice(ctx, p.server.owner.Key, p.device, sc.Page, epoch)
}

func (s *Server) upgrade(w http.ResponseWriter, r *http.Request, device colabstore.DeviceContext) {
	if r.Method != "GET" || !slices.ContainsFunc(strings.Split(r.Header.Get("Sec-WebSocket-Protocol"), ","), func(v string) bool { return strings.TrimSpace(v) == protocol }) {
		deny(w, 400)
		return
	}
	token, isReader, err := readerToken(r.Header.Get("Sec-WebSocket-Protocol"))
	if err != nil {
		deny(w, 400)
		return
	}
	var reader string
	if isReader {
		if reader, err = s.upgradeReader(token); err != nil {
			deny(w, 403)
			return
		}
		defer s.releaseReader(reader)
	} else if !device.Owner || s.owner.Store.AdmitDevice(r.Context(), s.owner.Key, device, colabmodel.SpaceScopePage, 0) != nil {
		deny(w, 403)
		return
	}
	s.hub.Lock()
	if s.shutdown || len(s.peers) >= 16 {
		s.hub.Unlock()
		deny(w, 503)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{mintBatchProtocol, protocol}})
	if err != nil {
		s.hub.Unlock()
		return
	}
	p := &peer{server: s, conn: conn, device: device, reader: reader, objects: mountedObjects{origin: r.Header.Get("Tmt-Origin")}, mintBatch: conn.Subprotocol() == mintBatchProtocol}
	for _, offered := range strings.Split(r.Header.Get("Sec-WebSocket-Protocol"), ",") {
		if strings.TrimSpace(offered) == "colab-commit-position-v1" {
			p.commitPosition = true
		}
	}
	s.peers[p] = true
	s.tunnels.Add(1)
	s.hub.Unlock()
	defer func() {
		conn.CloseNow()
		s.hub.Lock()
		p.objects.fold = nil
		delete(s.peers, p)
		s.hub.Unlock()
		s.tunnels.Done()
	}()
	conn.SetReadLimit(frameLimit)
	var active atomic.Int64
	active.Store(time.Now().UnixNano())
	alive, stop := context.WithCancel(context.Background())
	defer stop()
	// Started like the package's other tickers (agents.go, release.go).
	time.AfterFunc(0, func() { p.keepalive(alive, &active) })
	needsHello := false
	for {
		ctx, cancel := alive, context.CancelFunc(func() {})
		if p.partial != nil {
			ctx, cancel = context.WithDeadline(alive, p.partial.deadline)
		}
		kind, raw, err := conn.Read(ctx)
		cancel()
		if err != nil || kind != websocket.MessageText {
			return
		}
		active.Store(time.Now().UnixNano())
		f, err := parseFrame(raw)
		if err != nil || f.Space != s.Space() {
			return
		}
		// A request already in flight can cross RESYNC_REQUIRED. It must
		// not mutate the page while the client catches up on a new socket.
		if needsHello && f.Type != "hello" && f.Type != "ack" {
			err = colabstore.ErrResync
		} else {
			ctx, cancel = context.WithTimeout(context.Background(), 60*time.Second)
			err = p.handle(ctx, f)
			cancel()
			if err == nil && f.Type == "hello" {
				needsHello = false
			}
		}
		if err != nil {
			p.partial = nil
			code := "INVALID"
			switch {
			case errors.Is(err, colabstore.ErrDenied):
				code = "DENIED"
			case errors.Is(err, colabstore.ErrResync):
				needsHello = true
				code = "RESYNC_REQUIRED"
			case errors.Is(err, colabstore.ErrStaleEpoch):
				code = "STALE_EPOCH"
			case errors.Is(err, colabstore.ErrConflict):
				code = "CONFLICT"
			case errors.Is(err, colabstore.ErrGap):
				code = "GAP"
			case errors.Is(err, colabstore.ErrCapacity):
				code = "CAPACITY"
			}
			if p.send(f.scope, "error", object{"code": code}) != nil || code == "DENIED" {
				return
			}
		}
	}
}

// The remote door and this server end a tunnel that moves nothing for
// syncIdle, and a browser cannot send WebSocket pings. A Ping every
// syncKeepalive moves bytes both ways, since the browser answers with a Pong,
// so a quiet tab keeps its connection (native sync.rs KEEPALIVE). A peer that
// sends no frame and answers no Ping for syncIdle is closed.
var syncKeepalive, syncIdle = 30 * time.Second, 120 * time.Second

func (p *peer) keepalive(ctx context.Context, active *atomic.Int64) {
	tick := time.NewTicker(syncKeepalive)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if time.Since(time.Unix(0, active.Load())) >= syncIdle {
			p.conn.CloseNow()
			return
		}
		ping, cancel := context.WithTimeout(ctx, syncKeepalive)
		if p.conn.Ping(ping) == nil {
			active.Store(time.Now().UnixNano())
		}
		cancel()
	}
}

func encodeFrame(sc scope, kind string, fields object) ([]byte, error) {
	fields["version"], fields["type"], fields["space"], fields["page"], fields["epoch"] = 1, kind, sc.Space, sc.Page, sc.Epoch
	return json.Marshal(fields)
}

func (p *peer) send(sc scope, kind string, fields object) error {
	raw, err := encodeFrame(sc, kind, fields)
	if err != nil || len(raw) > frameLimit {
		return colabstore.ErrCapacity
	}
	w := &p.output
	w.Lock()
	defer w.Unlock()
	if w.active {
		if w.outstanding == frameWindow {
			// One signed publication can carry 200 envelopes and 4 MiB of
			// updates, with two layers of base64 and per-entry proofs.
			if len(w.pending) >= 1024 || w.bytes+len(raw) > 12<<20 {
				p.conn.CloseNow()
				return colabstore.ErrCapacity
			}
			w.pending = append(w.pending, raw)
			w.bytes += len(raw)
			return nil
		}
		w.outstanding++
	}
	return p.writeFrame(raw)
}

func (p *peer) writeFrame(raw []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return p.conn.Write(ctx, websocket.MessageText, raw)
}

// Called only after authority, scope and cursor validation.
func (p *peer) acknowledge() error {
	w := &p.output
	w.Lock()
	defer w.Unlock()
	if !w.active || w.outstanding == 0 {
		return colabstore.ErrInvalid
	}
	if len(w.pending) == 0 {
		w.outstanding--
		return nil
	}
	raw := w.pending[0]
	w.pending[0] = nil
	w.pending = w.pending[1:]
	w.bytes -= len(raw)
	return p.writeFrame(raw)
}

func (p *peer) handle(ctx context.Context, f frame) error {
	s := p.server
	epoch, _ := colabmodel.Decimal(f.Epoch, false)
	if p.reader != "" {
		session, err := s.checkReader(ctx, p.reader, f.scope)
		if err != nil {
			return err
		}
		// Public readers never append, regardless of the envelope encoding.
		if f.Type == "append" && session.chain == nil {
			return colabstore.ErrDenied
		}
		// Object requests bind a reader context the channel refuses writes for.
		if f.Type == "object" {
			return p.objectRequest(ctx, f)
		}
		// A link session's only write: its own-stream original, which the
		// owner log admits by the link's role (an editor's edit request, a
		// commenter's comment).
		if f.Type == "append" {
			var value string
			if json.Unmarshal(f.Envelope, &value) != nil {
				return colabstore.ErrInvalid
			}
			raw, ok := colabmodel.Binary(value, chunkSize)
			if !ok {
				return colabstore.ErrInvalid
			}
			return p.apply(ctx, f, raw)
		}
		switch f.Type {
		case "hello", "subscribe", "ack":
			if f.Type == "hello" && f.Device != p.reader {
				return colabstore.ErrDenied
			}
			s.hub.Lock()
			defer s.hub.Unlock()
			err := p.catchup(ctx, f, epoch)
			if err == nil && f.Type == "hello" {
				p.objects.hello = f.scope
			}
			return err
		}
		return colabstore.ErrDenied
	}
	if err := p.admit(ctx, f.scope); err != nil {
		return err
	}
	if (p.partial != nil && f.Type != "ack") || f.Type == "chunk" {
		return p.chunk(ctx, f)
	}
	switch f.Type {
	case "object":
		return p.objectRequest(ctx, f)
	case "usage", "compact":
		if !s.admit() {
			return colabstore.ErrDenied
		}
		defer s.admitted.Done()
		s.writer.Lock()
		defer s.writer.Unlock()
		if err := s.owner.Store.AdmitDevice(ctx, s.owner.Key, p.device, f.Page, epoch); err != nil {
			return err
		}
		v, err := s.owner.Read(ctx, f.Page)
		var fields object
		if err == nil {
			fields = object{}
			if f.Type == "usage" {
				fields["usage"], err = v.Usage(s.local.ID)
			} else {
				s.hub.Lock()
				fields["report"], err = s.owner.CompactPage(ctx, v, s.local, s.notifyCheckpoint)
				s.hub.Unlock()
			}
		}
		if err != nil {
			fields = object{"error": object{"code": "COLAB_UNAVAILABLE", "message": "Page measurement or compaction failed"}}
		}
		return p.send(f.scope, f.Type+"result", fields)
	case "hello", "subscribe", "ack":
		if f.Type == "hello" && f.Device != p.device.ID {
			return colabstore.ErrDenied
		}
		s.hub.Lock()
		defer s.hub.Unlock()
		err := p.catchup(ctx, f, epoch)
		if err == nil && f.Type == "hello" {
			p.objects.hello = f.scope
		}
		return err
	case "append", "save":
		payload, hash := f.Envelope, f.Hash
		if f.Type == "save" {
			payload, hash = f.Source, f.SourceHash
		}
		var value string
		if json.Unmarshal(payload, &value) == nil {
			raw, ok := colabmodel.Binary(value, chunkSize)
			if !ok {
				return colabstore.ErrInvalid
			}
			return p.apply(ctx, f, raw)
		}
		var ref struct {
			ID string `json:"objectId"`
		}
		if strict(payload, &ref) != nil || !colabmodel.ValidObjectID(ref.ID) {
			return colabstore.ErrInvalid
		}
		p.partial = &transfer{start: f, id: ref.ID, hash: hash, deadline: time.Now().Add(30 * time.Second)}
		return nil
	case "metadata", "blocks", "work":
		edit, err := structuredEdit(f)
		if err != nil {
			return err
		}
		return p.publish(ctx, f, edit)
	case "savestatus":
		return p.saveStatus(ctx, f)
	case "awareness":
		if f.Device != p.device.ID || len(f.Data) > 4096 {
			return colabstore.ErrInvalid
		}
		s.hub.Lock()
		defer s.hub.Unlock()
		if !p.subscribed || p.scope != f.scope {
			return colabstore.ErrDenied
		}
		for q := range s.peers {
			if q != p && q.subscribed && q.scope == f.scope && q.admit(ctx, f.scope) == nil {
				if q.send(f.scope, "awareness", object{"device": f.Device, "data": f.Data}) != nil {
					q.conn.CloseNow()
				}
			}
		}
		return nil
	}
	return colabstore.ErrInvalid
}

func (p *peer) chunk(ctx context.Context, f frame) error {
	t := p.partial
	if t == nil || f.Type != "chunk" || t.start.scope != f.scope || t.id != f.ObjectID || t.hash != f.Hash || t.index != f.Index || f.Count <= 0 || f.Index >= f.Count || t.index > 0 && t.count != f.Count || time.Now().After(t.deadline) {
		return colabstore.ErrInvalid
	}
	limit := colabmodel.MaxEnvelopeBytes
	if t.start.Type == "save" {
		limit = 2 << 20
	}
	raw, ok := colabmodel.Binary(f.Bytes, chunkSize)
	if !ok || len(raw) == 0 || f.Count > (limit+chunkSize-1)/chunkSize || len(t.data)+len(raw) > limit || f.Index+1 < f.Count && len(raw) != chunkSize {
		return colabstore.ErrInvalid
	}
	t.data = append(t.data, raw...)
	t.index++
	t.count = f.Count
	if t.index < t.count {
		return nil
	}
	p.partial = nil
	if t.start.Type == "save" {
		sum := sha256.Sum256(t.data)
		if hex.EncodeToString(sum[:]) != t.id {
			return colabstore.ErrInvalid
		}
	} else {
		obj, err := colabmodel.ParseObjectBytes(t.data)
		if err != nil {
			return err
		}
		h, err := obj.Header()
		if err != nil || h.ObjectID != t.id {
			return colabstore.ErrInvalid
		}
	}
	return p.apply(ctx, t.start, t.data)
}

func (p *peer) apply(ctx context.Context, f frame, raw []byte) error {
	if f.Type == "save" {
		return p.save(ctx, f, raw)
	}
	writer := p.device.ID
	var session *readerSession
	if p.reader != "" {
		// A link session writes as its link device, never as the session.
		var err error
		if session, err = p.server.checkReader(ctx, p.reader, f.scope); err != nil || session.chain == nil {
			return colabstore.ErrDenied
		}
		cert, err := session.chain.Certificate()
		if err != nil {
			return colabstore.ErrDenied
		}
		writer = cert.DeviceID
	}
	if f.Stream != writer {
		return colabstore.ErrDenied
	}
	seq, ok := colabmodel.Decimal(f.Seq, false)
	if !ok {
		return colabstore.ErrInvalid
	}
	obj, err := colabmodel.ParseObjectBytes(raw)
	if err != nil {
		return err
	}
	h, err := obj.Header()
	if err != nil {
		return err
	}
	hash, err := obj.Hash()
	if err != nil || encode(hash[:]) != f.Hash {
		return colabstore.ErrInvalid
	}
	epoch, _ := colabmodel.Decimal(f.Epoch, false)
	e := colabstore.Envelope{Stream: colabstore.Stream{Page: f.Page, ID: f.Stream, Epoch: epoch}, Namespace: colabstore.Namespace(h.Context.Namespace), Sequence: seq, Hash: hash, Previous: h.Context.PrevHash, Bytes: raw}
	s := p.server
	if !s.admit() {
		return colabstore.ErrDenied
	}
	defer s.admitted.Done()
	checkpoint := h.Context.Kind == "checkpoint"
	if session != nil && checkpoint {
		return colabstore.ErrDenied
	}
	settle := false
	// The owner settles a link's edit requests after the write lock is
	// released: the settlement takes it for each save.
	defer func() {
		if settle {
			s.applyEditRequests(ctx, f.scope)
		}
	}()
	// Keep Work graph edits and the first observation of an answer
	// serialized with changes to the page's question forms.
	s.writer.Lock()
	defer s.writer.Unlock()
	s.hub.Lock()
	var accepted colabstore.Accepted
	var chain *colabmodel.CertificateChain
	if session != nil {
		chain = session.chain
		accepted, err = s.owner.Store.AppendLink(ctx, s.owner.Key, session.chain, e, readerNow())
	} else {
		accepted, chain, err = s.owner.Store.AppendDevice(ctx, s.owner.Key, p.device, e, checkpoint)
	}
	if err != nil {
		s.hub.Unlock()
		return err
	}
	settle = session != nil && accepted == colabstore.New
	err = p.send(f.scope, "receipt", object{"streamId": f.Stream, "seq": f.Seq, "envelopeHash": f.Hash})
	if accepted == colabstore.New && !checkpoint {
		// A subscriber can predate this writer's registration. Include the
		// issuer proof admitted with the append, as for CLI publications.
		rawChain, encodeErr := chain.JSON()
		if encodeErr != nil {
			s.disconnect(f.Page)
		} else {
			s.broadcast(ctx, f.scope, e, []object{{"deviceId": writer, "chain": encode(rawChain)}})
		}
	}
	// A stored checkpoint is announced to every page socket, never broadcast:
	// peers hold the updates it covers and only learn its cut.
	if accepted == colabstore.New && checkpoint {
		s.announceCheckpoint(ctx, f.scope, f.Stream, e.Namespace, seq)
	}
	s.hub.Unlock()
	// A projection failure cannot undo the durable append. The list
	// retries missed bindings on its next verified fold.
	if e.Namespace == colabstore.Own && accepted == colabstore.New && !checkpoint {
		if view, readErr := s.owner.Read(ctx, f.Page); readErr == nil {
			_, _ = s.owner.QuestionStates(ctx, view, true)
		}
	}
	return err
}

func (s *Server) broadcast(ctx context.Context, sc scope, e colabstore.Envelope, chains []object) {
	for q := range s.peers {
		if q.scope != sc {
			continue
		}
		if !q.subscribed {
			q.waitingForAck = false
			continue
		}
		if q.admit(ctx, sc) != nil {
			q.conn.CloseNow()
			continue
		}
		if q.batchReply {
			// A child creation signs a new share. This subscriber needs
			// the new membership log before it can admit the parent update.
			q.subscribed = false
			continue
		}
		data := object{"streamId": e.Stream.ID, "seq": number(e.Sequence), "envelopeHash": encode(e.Hash[:])}
		if len(chains) > 0 {
			data["chains"] = chains
		}
		if deliver(q.send, sc, "broadcast", data, data, "envelope", e.Bytes, e.Hash) != nil {
			q.conn.CloseNow()
		}
	}
}

type sendFrame func(scope, string, object) error

func deliver(send sendFrame, sc scope, kind string, data, entry object, key string, raw []byte, hash [32]byte) error {
	if len(raw) <= chunkSize {
		entry[key] = encode(raw)
		return send(sc, kind, data)
	}
	obj, err := colabmodel.ParseObjectBytes(raw)
	if err != nil {
		return err
	}
	h, err := obj.Header()
	if err != nil {
		return err
	}
	entry[key] = object{"objectId": h.ObjectID}
	if err = send(sc, kind, data); err != nil {
		return err
	}
	count := (len(raw) + chunkSize - 1) / chunkSize
	for i := 0; i < count; i++ {
		part := raw[i*chunkSize : min(len(raw), (i+1)*chunkSize)]
		if err = send(sc, "chunk", object{"objectId": h.ObjectID, "envelopeHash": encode(hash[:]), "index": i, "count": count, "bytes": encode(part)}); err != nil {
			return err
		}
	}
	return nil
}
