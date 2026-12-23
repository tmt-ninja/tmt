package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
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
	device  colabstore.DeviceContext
	grant   pagestore.Guest
	page    *pageowner.Page
	sub     *pageowner.Sub
	threads chan struct{} // the page's comments changed
	ctx     context.Context
	end     context.CancelFunc
	sending sync.Mutex
}

// PrepareHub turns the page store on, which holds the grants of a hub. A new
// space gets it before its first page.
func PrepareHub(ctx context.Context, root, exe, core string, inherit bool) error {
	settings, err := readSwitch(root)
	if err != nil || settings.PageStore > 0 {
		return err
	}
	if inherit {
		return errors.New("turn the page store on with tmt colab settings page-store on before this space becomes a hub")
	}
	if _, err = os.Lstat(filepath.Join(root, "colab", "owner.key")); errors.Is(err, os.ErrNotExist) {
		s, err := openOwner(ctx, root, exe, false)
		if err != nil {
			return err
		}
		if err = s.release(); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	_, err = SwitchPages(ctx, root, exe, core, "on")
	return err
}

// StartHub makes a bound serve a hub, before it connects to Remote.
func (s *Server) StartHub(ctx context.Context) error { return s.allowGuests(ctx) }

// allowGuests makes this serve a hub. Without it no member of a network gets
// further than the door.
func (s *Server) allowGuests(ctx context.Context) error {
	if s.owner.Pages == nil {
		return errors.New("a hub needs the page store on")
	}
	// The mark comes first: no release that knows no guests opens a store with grants.
	if err := s.owner.Store.MarkHub(ctx, true); err != nil {
		return err
	}
	if err := s.owner.Pages.Guests().AllowGuests(ctx); err != nil {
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
	list, err := s.owner.Pages.Guests().Guests(ctx)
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
	// Only a lasting refusal is a 403, as the app ends the page for good on it.
	answer := func(err error) {
		if err == nil || errors.Is(err, colabstore.ErrDenied) || errors.Is(err, pagestore.ErrDenied) {
			refuse()
		} else {
			deny(w, http.StatusServiceUnavailable)
		}
	}
	if !s.isHub() {
		// A hub that is starting takes its guests in a moment.
		hub, err := s.owner.Store.Hub(r.Context())
		if hub {
			deny(w, http.StatusServiceUnavailable)
		} else {
			answer(err)
		}
		return
	}
	file, isFile := strings.CutPrefix(r.URL.Path, guestPath+"/files/")
	if r.Method != http.MethodGet || !s.isHub() || !(isFile && colabmodel.ValidGeneratedID(file)) && r.URL.Path != guestPath {
		refuse()
		return
	}
	g, err := s.grantOf(r.Context(), d.MemberID)
	if err == nil {
		err = s.owner.Pages.Guests().AdmitGuest(r.Context(), g.Member, g.Page, pagestore.GuestDevice{ID: d.ID, Key: key, Revision: d.Revision}, uint64(time.Now().UnixMilli()))
	}
	if err == nil {
		err = s.admitGuest(r.Context(), d, g.Page, colabstore.MemberRead)
	}
	if err != nil {
		answer(err)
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
	defer clear(data)
	// The app knows the type from the page. Nothing here is a page to open.
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", "attachment")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}

// guestFile opens a file that a block on the page shows. A file of a comment,
// of Chat or of another page is none.
func (s *Server) guestFile(ctx context.Context, id, file string) ([]byte, error) {
	v, err := s.owner.Read(ctx, id)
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
	p := &guestPeer{server: s, conn: conn, device: d, grant: g, threads: make(chan struct{}, 1)}
	p.ctx, p.end = context.WithCancel(context.Background())
	s.guests[p] = true
	s.tunnels.Add(1)
	s.hub.Unlock()
	defer func() {
		if cause := recover(); cause != nil { // as for a peer's frame
			log.Printf("colab: panic in a guest's frame: %v\n%s", cause, debug.Stack())
		}
		p.end()
		conn.CloseNow()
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
	if p.sub != nil {
		p.page.Leave(p.sub)
		p.sub = nil
	}
}

// guestFrame is all that a guest's tab sends.
type guestFrame struct {
	Type   string `json:"type"`
	Writer string `json:"writer,omitzero"`
	Fresh  bool   `json:"fresh,omitzero"`
	// Change is a page-change, and Comment a comment with its Operation.
	Change    json.RawMessage   `json:"change,omitzero"`
	Operation string            `json:"operation,omitzero"`
	Comment   page.GuestComment `json:"comment,omitzero"`
}

// frame handles one frame. An error ends the connection, and says nothing.
func (p *guestPeer) frame(raw []byte) error {
	var f guestFrame
	if err := strict(raw, &f); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(p.ctx, 60*time.Second)
	defer cancel()
	if err := p.server.admitGuest(ctx, p.device, p.grant.Page, colabstore.MemberEdit); err != nil {
		return err
	}
	switch f.Type {
	case "page-join":
		return p.join(ctx, f)
	case "page-change":
		return p.change(ctx, f)
	case "comment":
		return p.comment(ctx, f)
	}
	return colabstore.ErrInvalid
}

func (p *guestPeer) join(ctx context.Context, f guestFrame) error {
	if !colabmodel.ValidGeneratedID(f.Writer) {
		return colabstore.ErrInvalid
	}
	p.leave()
	s := p.server
	if _, err := s.owner.Read(ctx, p.grant.Page); err != nil {
		return err
	}
	now := time.Now()
	owner, err := s.owner.Pages.Open(ctx, p.grant.Page, now)
	if err != nil {
		return err
	}
	sub, joined, err := owner.JoinGuest(ctx, p.grant.Member, p.device.ID, p.grant.Name, f.Writer, f.Fresh, uint64(now.UnixMilli()))
	if err != nil {
		return err
	}
	p.page, p.sub = owner, sub
	if err = p.send("page-joined", pageJoined{Stored: true, Revision: joined.Revision, Last: joined.Last, Known: joined.Known, Page: joined.Page}); err != nil {
		return err
	}
	p.start(func() {
		for c := range sub.Out {
			if p.send("page-changed", c) != nil {
				break
			}
			// The comments go and come with their blocks.
			if slices.ContainsFunc(c.Ops, func(op colabschema.AppliedOp) bool { return op.Gone || op.Put != nil }) {
				p.threadsDue()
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
	if p.sub == nil || !s.admit() {
		return colabstore.ErrDenied
	}
	defer s.admitted.Done()
	c, err := pageChange(f.Change)
	if err != nil {
		return err
	}
	_, err = p.page.Change(ctx, p.sub, c, s.attribution())
	if err == nil {
		return nil
	}
	refusal, err := s.changeRefused(c, err)
	if err != nil {
		return err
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
	err := s.guestComment(ctx, p.device, p.grant, f.Operation, f.Comment)
	answer := object{"operation": f.Operation}
	switch {
	case err == nil:
	case errors.Is(err, colabstore.ErrDenied):
		return err
	case errors.Is(err, page.ErrInvalid), errors.Is(err, page.ErrThreadNotFound), errors.Is(err, colabstore.ErrConflict):
		answer["code"] = "COLAB_INVALID"
	case errors.Is(err, colabstore.ErrCapacity):
		answer["code"] = "COLAB_CAPACITY"
	default:
		log.Printf("colab: a guest's comment: %v", err)
		answer["code"] = "COLAB_UNAVAILABLE"
	}
	return p.send("commented", answer)
}

func (s *Server) guestComment(ctx context.Context, d colabstore.DeviceContext, g pagestore.Guest, operation string, c page.GuestComment) error {
	s.writer.Lock()
	defer s.writer.Unlock()
	w, err := s.owner.GuestWriter(ctx, g.Member)
	if err != nil {
		return err
	}
	defer clear(w.Seed[:])
	v, err := s.owner.ReadToWrite(ctx, g.Page)
	if err != nil {
		return err
	}
	if v.GuestWrote(w.ID, operation, c) {
		return nil
	}
	p, err := s.owner.PrepareGuestComment(ctx, v, w, g.Name, colabmodel.NewGeneratedID(), [2]string{operation, operation}, c, uint64(time.Now().UnixMilli()))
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
	if err = s.admitGuest(ctx, d, g.Page, colabstore.MemberDiscuss); err != nil {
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
		if g.grant.Page == page {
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

// tellThreads sends the page's comments, whole, whenever they or the blocks
// that they are on changed.
func (p *guestPeer) tellThreads() {
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-p.threads:
		}
		err := p.server.admitGuest(p.ctx, p.device, p.grant.Page, colabstore.MemberRead)
		var v *page.View
		if err == nil {
			v, err = p.server.owner.Read(p.ctx, p.grant.Page)
		}
		if err == nil {
			c := v.ForGuest()
			err = p.send("threads", object{"page": p.grant.Page, "writer": p.writer(), "threads": c.Threads, "replies": c.Replies})
		}
		if err != nil {
			p.end() // it comes back and gets them
			return
		}
	}
}

// writer signs the guest's comments. By it the tab knows which are theirs.
func (p *guestPeer) writer() string {
	w, err := p.server.owner.GuestWriter(p.ctx, p.grant.Member)
	if err != nil {
		return ""
	}
	clear(w.Seed[:])
	return w.ID
}

// send sends one value in as many frames as it needs.
func (p *guestPeer) send(kind string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	p.sending.Lock()
	defer p.sending.Unlock()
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
	if err := s.owner.Pages.Guests().RemoveGuest(ctx, page, member, uint64(time.Now().UnixMilli())); err != nil {
		return err
	}
	for g := range s.guests {
		if g.grant.Member == member {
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
