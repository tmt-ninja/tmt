package serve

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	Writer     string          `json:"writer"`
	Fresh      bool            `json:"fresh"`
	From       string          `json:"from"`
	Change     json.RawMessage `json:"change"`
	Number     string          `json:"number"`
	Block      string          `json:"block"`
	Board      string          `json:"board"`
	Live       json.RawMessage `json:"live"`
	Title      string          `json:"title"`
	File       string          `json:"file"`
	// batch is the admitted request of a subpage.createBatch, never read from a frame.
	batch *colabstore.Batch
}

var required = map[string]string{
	"object": "requestId request", "usage": "", "compact": "",
	"metadata": "operationId expectedRevision action body",
	"blocks":   "operationId ops",
	"work":     "operationId action body",
	"hello":    "device membershipRevision cursors", "subscribe": "cursors", "ack": "cursors",
	"append": "streamId seq envelopeHash envelope", "chunk": "objectId envelopeHash index count bytes",
	"save": "operationId baseSha256 sourceSha256 source", "savestatus": "operationId", "awareness": "device data",
	"page-join": "writer fresh from", "page-change": "change", "page-earlier": "number block",
	"board-join": "board writer fresh from", "board-change": "board change", "board-live": "board live", "board-leave": "", "board-keep": "board title",
	"board-file-read": "board file index", "board-file-add": "board file index count bytes",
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
	if _, part := fields["index"]; part && f.Type == "page-change" {
		names = "index count bytes"
	} else if part && f.Type == "board-change" {
		names = "board index count bytes"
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
	series         sync.Mutex // keeps an object's chunks behind its reference
	lanes          lanes
	objects        mountedObjects
	mintBatch      bool
	server         *Server
	conn           *websocket.Conn
	device         colabstore.DeviceContext
	pageRole       colabstore.PageRole
	scope          scope
	subscribed     bool
	catching       bool // under hub, acks belong to the running catchup
	late           late // under hub, while catching
	acks           chan frame
	gone           <-chan struct{} // the read loop ended
	partial        *transfer
	parts          changeParts // of the document lane
	commitPosition bool
	pageStore      bool       // it can join a page of the page store
	reader         string     // a reader session's principal; such a peer only reads
	joined         joinedPage // of the document lane
	boards         bool       // it knows whiteboards
	joinedBoard    joinedBoard
	boardParts     changeParts
	boardAdd       boardFile
	boardRead      boardFile // all of the document lane
}

// admit rechecks the current grant before a read or a live delivery.
func (p *peer) admit(ctx context.Context, sc scope) error {
	if p.reader != "" {
		_, err := p.server.checkReader(ctx, p.reader, sc)
		return err
	}
	if p.pageMember() {
		return p.admitMember(ctx, sc, colabstore.MemberRead)
	}
	epoch, _ := colabmodel.Decimal(sc.Epoch, false)
	return p.server.owner.Store.AdmitDevice(ctx, p.server.owner.Key, p.device, sc.Page, epoch)
}

func (p *peer) admitMember(ctx context.Context, sc scope, op colabstore.MemberOperation) error {
	s := p.server
	epoch, ok := colabmodel.Decimal(sc.Epoch, false)
	if !ok || sc.Space != s.Space() || p.lanes.closed.Load() {
		return colabstore.ErrDenied
	}
	return s.owner.Store.AdmitMember(ctx, s.owner.Key, p.device, sc.Page, epoch, op, p.pageRole)
}

// endMemberPeers runs under the writer and hub locks when a page grant
// changes. Include idle and catching-up sockets even if read access remains.
func (s *Server) endMemberPeers(memberID, pageID string) {
	for p := range s.peers {
		if memberID != "" && p.reader == "" && p.device.MemberID == memberID && p.scope.Page == pageID {
			p.end()
		}
	}
}

// Neither the socket's opening role nor a previous frame grants access.
// Only single-page edits are eligible. Management and cross-page actions
// stay on the owner path. An append's actual namespace is checked at commit.
func (p *peer) admitFrame(ctx context.Context, f frame) error {
	if p.device.RemoteOwner() && !remoteOwnerFrame(f) {
		return colabstore.ErrDenied
	}
	if !p.pageMember() {
		return p.admit(ctx, f.scope)
	}
	switch f.Type {
	case "hello", "subscribe", "ack", "awareness":
		return p.admit(ctx, f.scope)
	case "chunk":
		if p.partial == nil || p.partial.start.scope != f.scope {
			return colabstore.ErrDenied
		}
		f = p.partial.start
	}
	if f.Type == "append" {
		if p.device.Kind == "cli" {
			return p.admitMember(ctx, f.scope, colabstore.MemberEdit)
		}
		return p.admitMember(ctx, f.scope, colabstore.MemberDiscuss)
	}
	if f.Type == "savestatus" || concernsOnePage(f) {
		return p.admitMember(ctx, f.scope, colabstore.MemberEdit)
	}
	return colabstore.ErrDenied
}

// The signed envelope, not an upload's first frame, identifies the stream.
func (p *peer) admitAppend(ctx context.Context, sc scope, ns colabstore.Namespace) error {
	if p.device.RemoteOwner() {
		// Content that this browser signed itself could hold what the closed
		// list refuses, so the serve writes all of it.
		if ns != colabstore.Own {
			return colabstore.ErrDenied
		}
		return nil
	}
	switch ns {
	case colabstore.Content:
		return p.admitMember(ctx, sc, colabstore.MemberEdit)
	case colabstore.Own:
		return p.admitMember(ctx, sc, colabstore.MemberDiscuss)
	default:
		return colabstore.ErrDenied
	}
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
	p := &peer{server: s, conn: conn, device: device, reader: reader, acks: make(chan frame, frameWindow), objects: mountedObjects{origin: r.Header.Get("Tmt-Origin")}, mintBatch: conn.Subprotocol() == mintBatchProtocol}
	for _, offered := range strings.Split(r.Header.Get("Sec-WebSocket-Protocol"), ",") {
		switch strings.TrimSpace(offered) {
		case "colab-commit-position-v1":
			p.commitPosition = true
		case pageStoreProtocol:
			p.pageStore = true
		case boardProtocol:
			p.boards = true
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
	// Started like the package's other tickers (agents.go, release.go).
	time.AfterFunc(0, func() { p.keepalive(alive, &active) })
	p.gone = alive.Done()
	p.startLanes()
	defer func() {
		stop()
		p.lanes.finish()
		p.leavePage()
		p.leaveBoard()
	}()
	for !p.lanes.closed.Load() {
		kind, raw, err := conn.Read(alive)
		if err != nil || kind != websocket.MessageText {
			return
		}
		active.Store(time.Now().UnixNano())
		f, err := parseFrame(raw)
		if err != nil || f.Space != s.Space() {
			return
		}
		p.dispatch(f)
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
	p.series.Lock()
	defer p.series.Unlock()
	return p.sendFrame(sc, kind, fields)
}

// sendFrame requires series: no other frame may split a chunked object.
func (p *peer) sendFrame(sc scope, kind string, fields object) error {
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
		if f.Type == "page-join" {
			return p.joinPage(ctx, f)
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
	if err := p.admitFrame(ctx, f); err != nil {
		return err
	}
	switch {
	case f.Type == "object":
		return p.objectRequest(ctx, f)
	case f.Type == "chunk" || f.Type != "ack" && p.partial != nil:
		return p.chunk(ctx, f)
	}
	switch f.Type {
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
		read := s.owner.Read
		if f.Type == "compact" {
			read = s.owner.ReadToWrite
		}
		v, err := read(ctx, f.Page)
		var fields object
		if err == nil {
			fields = object{}
			if f.Type == "usage" {
				fields["usage"], err = v.Usage(s.local.ID)
			} else {
				s.hub.Lock()
				fields["report"], err = s.owner.CompactPage(ctx, v, s.local, func(cp colabstore.Envelope) { s.notifyCheckpoint(ctx, cp) })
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
	case "page-join":
		return p.joinPage(ctx, f)
	case "page-change":
		return p.changePage(ctx, f)
	case "page-earlier":
		return p.earlierContent(ctx, f)
	case "board-join":
		return p.joinBoard(ctx, f)
	case "board-change":
		return p.changeBoard(ctx, f)
	case "board-live":
		return p.showOnBoard(f)
	case "board-file-read":
		return p.readBoardFile(ctx, f)
	case "board-file-add":
		return p.addBoardFile(ctx, f)
	case "board-keep":
		return p.keepBoardAs(ctx, f)
	case "board-leave":
		p.leaveBoard()
		return nil
	case "metadata", "blocks", "work":
		if f.Type == "metadata" && f.Action == creatorSet {
			return p.send(f.scope, "metadataresult", object{"operationId": f.Operation, "state": "rejected", "code": "COLAB_INVALID", "message": creatorGone})
		}
		edit, err := structuredEdit(f)
		if err != nil {
			return err
		}
		if body, _ := edit.Structured["body"].(object); f.Type == "blocks" && p.device.RemoteOwner() && setsQuestionAgent(body) {
			return p.send(f.scope, "blocksresult", object{"operationId": f.Operation, "state": "rejected", "code": "COLAB_INVALID"})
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
		if p.lanes.closed.Load() || !p.subscribed || p.scope != f.scope {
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
	if changed, err := s.owner.FreshKey(ctx, f.Page); err != nil || changed {
		return cmp.Or(err, colabstore.ErrStaleEpoch)
	}
	s.hub.Lock()
	var accepted colabstore.Accepted
	var chain *colabmodel.CertificateChain
	if session != nil {
		chain = session.chain
		accepted, err = s.owner.Store.AppendLink(ctx, s.owner.Key, session.chain, e, readerNow())
	} else {
		if p.pageMember() || p.device.RemoteOwner() {
			if err := p.admitAppend(ctx, f.scope, e.Namespace); err != nil {
				s.hub.Unlock()
				return err
			}
		}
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
	if accepted == colabstore.New && !checkpoint {
		if view, readErr := s.owner.Read(ctx, f.Page); readErr == nil {
			if e.Namespace == colabstore.Own {
				_, _ = s.owner.QuestionStates(ctx, view, true)
			}
			// This device's changes count toward the page's limit too.
			if len(view.DueTails(s.local)) > 0 {
				s.combineTails(ctx, f.Page)
			}
		}
	}
	return err
}

func (s *Server) broadcast(ctx context.Context, sc scope, e colabstore.Envelope, chains []object) {
	if e.Namespace == colabstore.Own {
		s.guestThreadsDue(sc.Page)
	}
	s.toPage(ctx, sc, len(e.Bytes), func(ctx context.Context, q *peer) {
		if q.admit(ctx, sc) != nil {
			q.conn.CloseNow()
			return
		}
		data := object{"streamId": e.Stream.ID, "seq": number(e.Sequence), "envelopeHash": encode(e.Hash[:])}
		if len(chains) > 0 {
			data["chains"] = chains
		}
		q.series.Lock()
		err := deliver(q.sendFrame, sc, "broadcast", data, data, "envelope", e.Bytes, e.Hash)
		q.series.Unlock()
		if err != nil {
			q.conn.CloseNow()
		}
	})
}

// A peer that falls behind by more than this while it catches up starts over.
const (
	lateTells = 1024
	lateBytes = 12 << 20
)

// late is what happened to a page while a peer caught up with it.
type late struct {
	tell         []func(context.Context, *peer)
	count, bytes int
}

func (p *peer) tooLate() bool { return p.late.count > lateTells || p.late.bytes > lateBytes }

// The caller holds the hub. Catchup spends its own frame credit and
// drains these deliveries through the live window once it is complete.
func (p *peer) afterCatchup(size int, tell func(context.Context, *peer)) {
	p.late.count++
	p.late.bytes += size
	if p.tooLate() {
		p.late.tell = nil
		return
	}
	p.late.tell = append(p.late.tell, tell)
}

// toPage tells every peer of a page. One that is still catching up gets a
// snapshot from before this, so it is told right after that. The caller holds
// the hub.
func (s *Server) toPage(ctx context.Context, sc scope, size int, tell func(context.Context, *peer)) {
	for q := range s.peers {
		switch {
		case q.scope != sc:
		case q.subscribed:
			tell(ctx, q)
		case q.catching:
			q.afterCatchup(size, tell)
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
