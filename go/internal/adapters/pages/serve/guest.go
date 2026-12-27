package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/sharepage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// A hub's guest is one person on one page. They come in by a door of their own:
// everything in this file is all they can ask for. See "A guest" in
// colab-v1.md. A guest names no page. The grant does.

const (
	guestPath     = "/api/guest"
	guestProtocol = "colab-guest-v1"
	guestSockets  = 4
	guestWrite    = 10 * time.Second
)

// guestPeer is one of the guest's open tabs.
type guestPeer struct {
	server  *Server
	conn    *websocket.Conn
	who     visitor
	page    *pageowner.Page
	sub     *pageowner.Sub
	parts   changeParts
	threads chan struct{} // the page's comments changed
	ctx     context.Context
	end     context.CancelFunc
	sending sync.Mutex
}

// visitor is who uses a guest's door: the guest of a hub, or somebody who has an
// address of a share service.
type visitor struct {
	page   string
	member string // whom the page store checks with each change
	device string
	name   string // empty at a share service, where each comment brings one
	person string // at a share service, whom the browser names
	view   bool   // may only read
	shared bool   // at a share service
	host   guestHost
	// check asks again whether they may do this now.
	check func(context.Context, colabstore.MemberOperation) error
}

// writer is who the visitor is on this page: whose their comments are, and what
// they deleted.
func (v visitor) writer(p *pageowner.Page) string {
	if v.shared {
		return pageowner.WriterOf(p.Handle(), v.member, v.person)
	}
	return v.member
}

// guestHost has the page that a visitor is on.
type guestHost interface {
	guestPage(ctx context.Context, id string) (*pageowner.Page, error)
	guestComment(ctx context.Context, who visitor, name, operation string, c page.GuestComment) error
	// guestThreads returns the comments, and the writer of theirs.
	guestThreads(ctx context.Context, who visitor) (writer string, threads []page.Thread, replies []page.GuestReply, err error)
}

func (s *Server) guestVisitor(d colabstore.DeviceContext, g pagestore.Guest) visitor {
	return visitor{page: g.Page, member: g.Member, device: d.ID, name: g.Name, host: s, check: func(ctx context.Context, op colabstore.MemberOperation) error {
		return s.admitGuest(ctx, d, g.Page, op)
	}}
}

// allowGuests makes this serve a hub. Without it no member of a network gets
// further than the door.
func (s *Server) allowGuests(ctx context.Context) error {
	if s.owner.Pages == nil {
		return errors.New("a hub needs the page store on")
	}
	if err := s.owner.Pages.Local.AllowGuests(ctx); err != nil {
		return err
	}
	s.hub.Lock()
	defer s.hub.Unlock()
	s.guests, s.guestGone = map[*guestPeer]bool{}, make(chan struct{}, 1)
	return nil
}

func (s *Server) isHub() bool {
	s.hub.Lock()
	defer s.hub.Unlock()
	return s.guests != nil
}

func (s *Server) grantOf(ctx context.Context, member string) (pagestore.Guest, error) {
	list, err := s.owner.Pages.Local.Guests(ctx)
	if err != nil {
		return pagestore.Guest{}, err
	}
	i := slices.IndexFunc(list, func(g pagestore.Guest) bool { return g.Member == member && g.Removed == 0 })
	if i < 0 {
		return pagestore.Guest{}, colabstore.ErrDenied
	}
	return list[i], nil
}

// guestRole is the hub's page policy: whoever has joined edits their one page.
func (s *Server) guestRole(ctx context.Context, member, page string) (string, error) {
	g, err := s.grantOf(ctx, member)
	if errors.Is(err, colabstore.ErrDenied) || err == nil && (g.Page != page || g.Joined == 0) {
		return "", nil
	}
	return "editor", err
}

func (s *Server) admitGuest(ctx context.Context, d colabstore.DeviceContext, page string, op colabstore.MemberOperation) error {
	return s.owner.Store.AdmitMember(ctx, s.owner.Key, d, page, 0, op, s.guestRole)
}

// isGuest reports whether a request for the app comes from a member of the hub's
// network. Someone who was removed still gets it: the app tells them.
func (s *Server) isGuest(raw string) bool {
	var d colabstore.DeviceContext
	if raw == "" || !s.isHub() || strict([]byte(raw), &d) != nil {
		return false
	}
	_, ok := d.GuestKey()
	return ok
}

// guestRequest answers everything that a guest's browser asks for. Whatever it
// is not, it gets the same answer, so that nobody learns what there is.
func (s *Server) guestRequest(w http.ResponseWriter, r *http.Request, d colabstore.DeviceContext, key [32]byte) {
	refuse := func() { deny(w, http.StatusForbidden) }
	file, isFile := strings.CutPrefix(r.URL.Path, guestPath+"/files/")
	if r.Method != http.MethodGet || !s.isHub() || !(isFile && colabmodel.ValidGeneratedID(file)) && r.URL.Path != guestPath {
		refuse()
		return
	}
	g, err := s.grantOf(r.Context(), d.MemberID)
	if err == nil {
		err = s.owner.Pages.Local.AdmitGuest(r.Context(), g.Member, g.Page, pagestore.GuestDevice{ID: d.ID, Key: key, Revision: d.Revision}, uint64(time.Now().UnixMilli()))
	}
	if err == nil {
		err = s.admitGuest(r.Context(), d, g.Page, colabstore.MemberRead)
	}
	if err != nil {
		refuse()
		return
	}
	if !isFile {
		if offers(r, guestProtocol) {
			s.guestSocket(w, r, d, g)
		} else {
			w.WriteHeader(http.StatusNoContent) // they have access: a socket that fails cannot say
		}
		return
	}
	data, err := s.guestFile(r.Context(), g.Page, file)
	if err == nil {
		err = s.admitGuest(r.Context(), d, g.Page, colabstore.MemberRead) // they may have been removed meanwhile
	}
	if err != nil {
		refuse()
		return
	}
	sendFile(w, data)
}

// guestFile opens a file that a block on the page shows. A file of a comment,
// of Chat or of another page is none.
func (s *Server) guestFile(ctx context.Context, id, file string) ([]byte, error) {
	v, err := s.owner.Read(ctx, id) // newest text or nothing: it says which files are shown
	if err != nil {
		return nil, err
	}
	blocks, _ := v.Content["blocks"].(object)
	if !colabschema.GuestFile(blocks, file) {
		return nil, ErrAttachmentNotFound
	}
	if !slices.ContainsFunc(v.AttachmentCandidates(), func(c page.AttachmentCandidate) bool {
		return c.Source == "document" && c.Selector.AttachmentID == file
	}) {
		return nil, ErrAttachmentNotFound
	}
	body, err := json.Marshal(AttachReadRequest{Version: 1, Page: id, Attachment: file})
	if err != nil {
		return nil, err
	}
	read, err := s.readAttachment(ctx, body)
	if err != nil {
		return nil, err
	}
	data, ok := colabmodel.Binary(read.(AttachmentRead).Bytes, colabmodel.AttachmentPlaintextBytes)
	if !ok {
		return nil, colabstore.ErrInvalid
	}
	return data, nil
}

func offers(r *http.Request, protocol string) bool {
	return slices.ContainsFunc(strings.Split(r.Header.Get("Sec-WebSocket-Protocol"), ","), func(v string) bool { return strings.TrimSpace(v) == protocol })
}

func (s *Server) guestSocket(w http.ResponseWriter, r *http.Request, d colabstore.DeviceContext, g pagestore.Guest) {
	s.hub.Lock()
	if s.shutdown || len(s.guests) >= guestSockets {
		s.hub.Unlock()
		deny(w, http.StatusServiceUnavailable)
		return
	}
	// A removal takes the hub's lock, and either finds this tab or is found here.
	if role, err := s.guestRole(r.Context(), g.Member, g.Page); err != nil || role == "" {
		s.hub.Unlock()
		deny(w, http.StatusForbidden)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{guestProtocol}})
	if err != nil {
		s.hub.Unlock()
		return
	}
	p := s.letIn(conn, s.guestVisitor(d, g))
	s.hub.Unlock()
	p.run()
}

// letIn notes a new tab. The caller holds the hub, and then runs the tab.
func (s *Server) letIn(conn *websocket.Conn, who visitor) *guestPeer {
	p := &guestPeer{server: s, conn: conn, who: who, threads: make(chan struct{}, 1)}
	p.ctx, p.end = context.WithCancel(context.Background())
	s.guests[p] = true
	s.tunnels.Add(1)
	return p
}

func (p *guestPeer) run() {
	s, conn := p.server, p.conn
	defer func() {
		if cause := recover(); cause != nil { // as for a peer's frame
			log.Printf("colab: panic in a guest's frame: %v\n%s", cause, debug.Stack())
		}
		p.end()
		conn.CloseNow()
		p.lastFrame() // whoever ends this tab finds it until then
		p.leave()
		s.hub.Lock()
		delete(s.guests, p)
		s.hub.Unlock()
		s.tunnels.Done()
	}()
	conn.SetReadLimit(frameLimit)
	// A tab that is removed does not wait for its next frame.
	context.AfterFunc(p.ctx, func() { conn.CloseNow() })
	p.start(p.keepalive)
	p.start(p.tellThreads)
	for {
		kind, raw, err := conn.Read(p.ctx)
		if err != nil || kind != websocket.MessageText || p.frame(raw) != nil {
			return
		}
	}
}

// start runs do beside the tab's frames. Stopping waits for it, as it reads from
// the owner. Only the tab's own connection starts one, which is itself waited for.
func (p *guestPeer) start(do func()) {
	p.server.tunnels.Add(1)
	time.AfterFunc(0, func() {
		defer p.server.tunnels.Done()
		do()
	})
}

func (p *guestPeer) keepalive() {
	tick := time.NewTicker(syncKeepalive)
	defer tick.Stop()
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-tick.C:
		}
		ctx, cancel := context.WithTimeout(p.ctx, syncKeepalive)
		err := p.conn.Ping(ctx)
		cancel()
		if err != nil {
			p.end()
			return
		}
	}
}

func (p *guestPeer) leave() {
	p.parts.drop()
	if p.sub != nil {
		p.page.Leave(p.sub)
		p.sub = nil
	}
}

// guestFrame is all that a guest's tab sends here, where a change may also come
// in parts.
type guestFrame struct {
	sharepage.GuestFrame
	Index int    `json:"index,omitzero"` // of a part of a change
	Count int    `json:"count,omitzero"`
	Bytes string `json:"bytes,omitzero"`
}

// frame handles one frame. An error ends the connection, and says nothing.
func (p *guestPeer) frame(raw []byte) error {
	var f guestFrame
	if err := strict(raw, &f); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(p.ctx, 60*time.Second)
	defer cancel()
	op := colabstore.MemberEdit
	if p.who.view && f.Type == "page-join" {
		op = colabstore.MemberRead
	}
	if err := p.who.check(ctx, op); err != nil {
		return err
	}
	switch f.Type {
	case "page-join":
		err := p.join(ctx, f)
		if p.who.shared && colabstore.DiskRefuses(err) {
			_ = p.send("page-refused", object{"code": shareDisk}) // of no change, so without a number
		}
		return err
	case "page-change":
		return p.change(ctx, f)
	case "comment":
		return p.comment(ctx, f)
	}
	return colabstore.ErrInvalid
}

func (p *guestPeer) join(ctx context.Context, f guestFrame) error {
	if p.who.view && f.Writer != "" || !p.who.view && !colabmodel.ValidGeneratedID(f.Writer) {
		return colabstore.ErrInvalid
	}
	p.leave()
	now := time.Now()
	owner, err := p.who.host.guestPage(ctx, p.who.page)
	if err != nil {
		return err
	}
	var sub *pageowner.Sub
	var joined pageowner.Joined
	if p.who.view {
		sub, joined = owner.WatchGuest(p.who.member)
	} else if sub, joined, err = owner.JoinGuest(ctx, p.who.member, p.who.device, p.who.writer(owner), p.who.name, f.Writer, f.Fresh, uint64(now.UnixMilli())); err != nil {
		return err
	}
	p.page, p.sub = owner, sub
	answer := pageJoined{Stored: true, Revision: joined.Revision, Last: joined.Last, Known: joined.Known, Page: joined.Page}
	if !p.who.view {
		answer.ChangeBytes, answer.Splits = changeBytes, true
	}
	if err = p.send("page-joined", answer); err != nil {
		return err
	}
	p.start(func() {
		for c := range sub.Out {
			if p.send("page-changed", c) != nil {
				break
			}
			if c.Blocks {
				p.threadsDue() // they get the comments of what the page shows now
			}
		}
		if owner.Ended(sub) {
			p.end()
		}
	})
	p.threadsDue()
	return nil
}

func (p *guestPeer) change(ctx context.Context, f guestFrame) error {
	s := p.server
	if p.sub == nil || p.who.view {
		return colabstore.ErrDenied
	}
	raw, err := p.parts.take(f.Change, f.Index, f.Count, f.Bytes, p.end)
	if err != nil || raw == nil {
		return err
	}
	if !s.admit() {
		return colabstore.ErrDenied
	}
	defer s.admitted.Done()
	c, err := sharepage.PageChange(raw)
	if err != nil {
		return colabstore.ErrInvalid
	}
	_, err = p.page.Change(ctx, p.sub, c, s.attribution())
	if err == nil {
		return nil
	}
	full := colabstore.DiskRefuses(err)
	refusal, err := s.changeRefused(c, err)
	if err != nil {
		return err
	}
	if full && p.who.shared {
		refusal["code"] = shareDisk
	}
	return p.send("page-refused", refusal)
}

// comment stores one comment. The same operation again gets the same answer.
func (p *guestPeer) comment(ctx context.Context, f guestFrame) error {
	s := p.server
	if !colabmodel.ValidGeneratedID(f.Operation) || !s.admit() {
		return colabstore.ErrInvalid
	}
	defer s.admitted.Done()
	name := p.who.name
	if p.who.shared {
		name = f.Name
	} else if f.Name != "" {
		return colabstore.ErrInvalid
	}
	err := page.ErrInvalid
	if !p.who.shared || sharepage.ValidPersonName(name) {
		err = p.who.host.guestComment(ctx, p.who, name, f.Operation, f.Comment)
	}
	answer := object{"operation": f.Operation}
	switch {
	case err == nil:
	case p.who.shared && colabstore.DiskRefuses(err):
		answer["code"] = shareDisk
	case errors.Is(err, colabstore.ErrDenied), errors.Is(err, pageowner.ErrDenied):
		return err
	case errors.Is(err, colabpage.ErrFrozen):
		answer["code"] = shareFrozen
	case errors.Is(err, page.ErrInvalid), errors.Is(err, colabmodel.ErrInvalid), errors.Is(err, page.ErrThreadNotFound), errors.Is(err, colabstore.ErrConflict), errors.Is(err, colabpage.ErrStale):
		answer["code"] = "COLAB_INVALID"
	case errors.Is(err, colabstore.ErrCapacity), errors.Is(err, colabpage.ErrFull):
		answer["code"] = "COLAB_CAPACITY"
	default:
		log.Printf("colab: a guest's comment: %v", err)
		answer["code"] = "COLAB_UNAVAILABLE"
	}
	return p.send("commented", answer)
}

func (s *Server) guestComment(ctx context.Context, who visitor, name, operation string, c page.GuestComment) error {
	s.writer.Lock()
	defer s.writer.Unlock()
	w, err := s.owner.GuestWriter(ctx, who.member)
	if err != nil {
		return err
	}
	defer clear(w.Seed[:])
	defer s.pause(who.page)()
	v, err := s.owner.ReadToWrite(ctx, who.page)
	if err != nil {
		return err
	}
	if v.GuestWrote(w.ID, operation, c) {
		return nil
	}
	p, err := s.owner.PrepareGuestComment(ctx, v, w, name, colabmodel.NewGeneratedID(), [2]string{operation, operation}, c, uint64(time.Now().UnixMilli()))
	if err != nil || p == nil {
		return err
	}
	updates, chain, err := p.Updates()
	if err != nil {
		return err
	}
	s.hub.Lock()
	defer s.hub.Unlock()
	// A removal holds both locks, so it is either stored by now or comes after.
	if err = who.check(ctx, colabstore.MemberDiscuss); err != nil {
		return err
	}
	raw, accepted, err := s.owner.Commit(ctx, p)
	if err != nil {
		return err
	}
	var out colabstore.Outcome
	if err = json.Unmarshal(raw, &out); err != nil {
		return err
	}
	if out.Status != "committed" {
		return fmt.Errorf("a guest's comment was not stored: %s", out.Code)
	}
	if accepted == colabstore.New {
		s.announceUpdates(ctx, p.Manifest(), updates, chain, true)
	}
	return nil
}

// guestThreadsDue has the guest's tabs read the page's comments again. The
// caller holds the hub.
func (s *Server) guestThreadsDue(page string) {
	for g := range s.guests {
		if g.who.page == page {
			g.threadsDue()
		}
	}
}

func (p *guestPeer) threadsDue() {
	select {
	case p.threads <- struct{}{}:
	default:
	}
}

// tellThreads sends the page's comments, whole, whenever they changed.
func (p *guestPeer) tellThreads() {
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-p.threads:
		}
		err := p.who.check(p.ctx, colabstore.MemberRead)
		if err == nil {
			var writer string
			var threads []page.Thread
			var replies []page.GuestReply
			if writer, threads, replies, err = p.who.host.guestThreads(p.ctx, p.who); err == nil {
				err = p.send("threads", object{"page": p.who.page, "writer": writer, "threads": threads, "replies": replies})
			}
		}
		if err != nil {
			p.end() // it comes back and gets them
			return
		}
	}
}

func (s *Server) guestPage(ctx context.Context, id string) (*pageowner.Page, error) {
	if _, err := s.owner.Read(ctx, id); err != nil { // brings the page's owner to what space.db has
		return nil, err
	}
	return s.owner.Pages.Open(ctx, id, time.Now())
}

// guestThreads also names the writer that signs the guest's comments. By it the
// tab knows which are theirs.
func (s *Server) guestThreads(ctx context.Context, who visitor) (string, []page.Thread, []page.GuestReply, error) {
	v, err := s.owner.Read(ctx, who.page)
	if err != nil {
		return "", nil, nil, err
	}
	writer, err := s.owner.GuestWriterID(who.member)
	if err != nil {
		writer = ""
	}
	p, err := s.owner.Pages.Open(ctx, who.page, time.Now())
	if err != nil {
		return "", nil, nil, err
	}
	shown := map[string]bool{}
	now, _ := p.View()
	for id := range now.Blocks {
		shown[id] = true
	}
	c := v.Conversations().About(shown)
	return writer, c.GuestThreads(), c.GuestReplies(), nil
}

// send sends one value in as many frames as it needs.
func (p *guestPeer) send(kind string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	p.sending.Lock()
	defer p.sending.Unlock()
	if err := p.ctx.Err(); err != nil {
		return err
	}
	count := (len(raw) + chunkSize - 1) / chunkSize
	for i := range count {
		frame, err := json.Marshal(object{"type": kind, "index": i, "count": count, "bytes": encode(raw[i*chunkSize : min(len(raw), (i+1)*chunkSize)])})
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(p.ctx, guestWrite)
		err = p.conn.Write(ctx, websocket.MessageText, frame)
		cancel()
		if err != nil {
			return err
		}
	}
	return nil
}

// lastFrame waits until a tab that has ended sends nothing more.
func (p *guestPeer) lastFrame() {
	p.sending.Lock()
	defer p.sending.Unlock()
}

// removeGuest ends a grant. Once it returns, nothing more of the guest is
// stored, and none of their tabs is open.
func (s *Server) removeGuest(ctx context.Context, page, member string) error {
	if !s.isHub() {
		return colabstore.ErrDenied
	}
	s.writer.Lock()
	defer s.writer.Unlock()
	s.hub.Lock()
	defer s.hub.Unlock()
	if err := s.owner.Pages.Local.RemoveGuest(ctx, page, member, uint64(time.Now().UnixMilli())); err != nil {
		return err
	}
	for g := range s.guests {
		if g.who.member == member {
			g.end()
		}
	}
	s.owner.Pages.EndGuest(page, member)
	select {
	case s.guestGone <- struct{}{}:
	default:
	}
	return nil
}
