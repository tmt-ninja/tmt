package serve

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pagemcp"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageops"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// The door of a share service. What this file and share_owner.go do not name
// does not exist.

const (
	shareEnded  = "SHARE_ENDED"
	shareDisk   = "SHARE_DISK"
	mcpPath     = "/mcp/"
	ownerPath   = "/owner/"
	openWithin  = 10 * time.Second
	readWithin  = 10 * time.Second
	writeWithin = time.Minute
)

func (h *ShareService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	header := w.Header()
	header.Set("Cache-Control", "no-store")
	header.Set("Content-Security-Policy", policy)
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "no-referrer")
	limits := http.NewResponseController(w)
	_ = limits.SetReadDeadline(time.Now().Add(readWithin))
	_ = limits.SetWriteDeadline(time.Now().Add(writeWithin))
	name := r.URL.Path
	if r.RequestURI != name || !h.ownPage(r) {
		deny(w, http.StatusBadRequest)
		return
	}
	select {
	case h.requests <- struct{}{}:
	default:
		deny(w, http.StatusServiceUnavailable)
		return
	}
	release := func() { <-h.requests }
	if rest, ok := strings.CutPrefix(name, guestPath+"/"); ok {
		h.guest(w, r, rest, release)
		return
	}
	defer release()
	if rest, ok := strings.CutPrefix(name, ownerPath); ok {
		h.ownerRequest(w, r, rest)
		return
	}
	if rest, ok := strings.CutPrefix(name, mcpPath); ok {
		h.mcpRequest(w, r, rest)
		return
	}
	h.appFile(w, r)
}

// ownPage refuses a request that a page of another site made, or that reached
// this service by another name.
func (h *ShareService) ownPage(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	return slices.Contains(h.hosts, r.Host) && (len(origins) == 0 || len(origins) == 1 && origins[0] == "http://"+r.Host)
}

// appFile gives everyone the same app, which opens as the view of the page that
// the address names.
func (h *ShareService) appFile(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Path
	if colabmodel.ValidGeneratedID(name[1:]) {
		name = "/"
	} else if !strings.HasPrefix(name, "/assets/") && name != "/renderer.html" && name != "/mockup-renderer.html" {
		h.refuse(w, http.StatusNotFound, "NOT_FOUND")
		return
	}
	if r.Method != http.MethodGet {
		h.refuse(w, http.StatusNotFound, "NOT_FOUND")
		return
	}
	app := r.Clone(r.Context())
	app.URL.Path, app.Header = name, http.Header{}
	h.app.serveGuest(w, app)
}

func (h *ShareService) refuse(w http.ResponseWriter, status int, code string) {
	respond(w, status, object{"code": code})
}

// failed answers what went wrong and says nothing of what there is.
func (h *ShareService) failed(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, pageops.ErrEnded):
		h.refuse(w, http.StatusUnauthorized, shareEnded)
	case errors.Is(err, pageops.ErrViewOnly):
		h.refuse(w, http.StatusForbidden, "SHARE_VIEW_ONLY")
	case errors.Is(err, errFilesFull):
		h.refuse(w, http.StatusConflict, "FILES_FULL")
	case colabstore.DiskRefuses(err):
		h.refuse(w, http.StatusInsufficientStorage, shareDisk)
	case errors.Is(err, errShareUnknown), errors.Is(err, ErrAttachmentNotFound):
		h.refuse(w, http.StatusNotFound, "NOT_FOUND")
	case errors.Is(err, errShareOpen):
		h.refuse(w, http.StatusConflict, "SHARE_OPEN")
	case errors.Is(err, errShareExists), errors.Is(err, pagestore.ErrAddressTaken):
		h.refuse(w, http.StatusConflict, "SHARE_EXISTS")
	case errors.Is(err, colabstore.ErrCapacity):
		h.refuse(w, http.StatusRequestEntityTooLarge, "CAPACITY")
	case errors.Is(err, errShareInvalid):
		h.refuse(w, http.StatusBadRequest, "INVALID")
	default:
		h.refuse(w, http.StatusServiceUnavailable, "UNAVAILABLE")
	}
}

// address finds the open address of a page that has this secret. Whatever is
// wrong with them, the answer is pageops.ErrEnded.
func (h *ShareService) address(ctx context.Context, page, secret, kind string) (pagestore.Address, error) {
	raw, ok := colabmodel.Binary(secret, 32)
	if !ok || len(raw) != 32 || !colabmodel.ValidGeneratedID(page) {
		return pagestore.Address{}, pageops.ErrEnded
	}
	a, err := h.addresses().FindAddress(ctx, page, sha256.Sum256(raw), kind)
	if errors.Is(err, colabpage.ErrDenied) {
		err = pageops.ErrEnded
	}
	return a, err
}

func bearer(r *http.Request) string {
	secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	return secret
}

// guest answers a browser that has an address.
func (h *ShareService) guest(w http.ResponseWriter, r *http.Request, rest string, release func()) {
	if page, ok := strings.CutSuffix(rest, "/files"); ok && r.Method == http.MethodPost && colabmodel.ValidGeneratedID(page) {
		h.takeFile(w, r, page, release)
		return
	}
	page, file, isFile := strings.Cut(rest, "/files/")
	if r.Method != http.MethodGet || !colabmodel.ValidGeneratedID(page) || isFile && !colabmodel.ValidGeneratedID(file) {
		release()
		h.refuse(w, http.StatusNotFound, "NOT_FOUND")
		return
	}
	if !isFile && offers(r, guestProtocol) {
		release() // a tab stays for hours
		h.guestTab(w, r, page)
		return
	}
	defer release()
	a, err := h.address(r.Context(), page, bearer(r), pagestore.BrowserAddress)
	if err != nil {
		h.failed(w, err)
		return
	}
	if !isFile {
		right := "view"
		if a.Edit {
			right = "edit"
		}
		if err = h.through(w, r, a.ID, func() { respond(w, http.StatusOK, object{"right": right}) }); err != nil {
			h.failed(w, err)
		}
		return
	}
	data, err := h.guestFile(r.Context(), page, file)
	if err == nil {
		err = h.through(w, r, a.ID, func() { sendFile(w, data) }) // it may have ended meanwhile
	}
	if err != nil {
		h.failed(w, err)
	}
}

func (h *ShareService) stillOpen(ctx context.Context, id string) (pagestore.Address, error) {
	a, err := h.addresses().OpenAddress(ctx, id)
	if errors.Is(err, colabpage.ErrDenied) {
		err = pageops.ErrEnded
	}
	return a, err
}

// guestTab is a tab's connection. The first message says its address.
func (h *ShareService) guestTab(w http.ResponseWriter, r *http.Request, page string) {
	s := h.Server
	select {
	case h.opening <- struct{}{}:
	default:
		deny(w, http.StatusServiceUnavailable)
		return
	}
	waiting := true
	arrived := func() {
		if waiting {
			waiting = false
			<-h.opening
		}
	}
	defer arrived()
	s.hub.Lock()
	if s.shutdown || h.ctx.Err() != nil {
		s.hub.Unlock()
		deny(w, http.StatusServiceUnavailable)
		return
	}
	s.tunnels.Add(1)
	s.hub.Unlock()
	defer s.tunnels.Done()
	limits := http.NewResponseController(w)
	_ = limits.SetReadDeadline(time.Time{})
	_ = limits.SetWriteDeadline(time.Time{})
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{guestProtocol}})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1024)
	ctx, cancel := context.WithTimeout(h.ctx, openWithin)
	defer cancel()
	kind, raw, err := conn.Read(ctx)
	var open struct {
		Type   string `json:"type"`
		Secret string `json:"secret"`
		Person string `json:"person"`
	}
	if err != nil || kind != websocket.MessageText || strict(raw, &open) != nil || open.Type != "open" || !colabmodel.ValidGeneratedID(open.Person) {
		return
	}
	a, err := h.address(ctx, page, open.Secret, pagestore.BrowserAddress)
	if err != nil {
		return // the tab asks by GET, and hears why
	}
	arrived()
	p := h.admitTab(ctx, conn, a, open.Person)
	if p == nil {
		_ = conn.Close(websocket.StatusTryAgainLater, "")
		return
	}
	p.run()
}

func (h *ShareService) admitTab(ctx context.Context, conn *websocket.Conn, a pagestore.Address, person string) *guestPeer {
	s := h.Server
	s.hub.Lock()
	defer s.hub.Unlock()
	same := 0
	for g := range s.guests {
		if g.who.member == a.ID {
			same++
		}
	}
	if s.shutdown || len(s.guests) >= shareSockets || same >= shareSocketsOfOne {
		return nil
	}
	// An end takes the hub's lock, and either finds this tab or is found here.
	if _, err := h.stillOpen(ctx, a.ID); err != nil {
		return nil
	}
	return s.letIn(conn, h.visitorOf(a, person))
}

// visitorOf is one person at one address. The person is what their browser says.
func (h *ShareService) visitorOf(a pagestore.Address, person string) visitor {
	return visitor{page: a.Page, member: a.ID, device: a.ID, signer: signerOf(a.ID, person), view: !a.Edit, check: func(ctx context.Context, op colabstore.MemberOperation) error {
		now, err := h.addresses().OpenAddress(ctx, a.ID)
		if err != nil {
			return err
		}
		if op != colabstore.MemberRead && !now.Edit {
			return colabstore.ErrDenied
		}
		return nil
	}}
}

// signerOf names the writer of a person's comments. Without the owner's key
// nobody can tell the person from it.
func signerOf(address, person string) string {
	sum := sha256.Sum256([]byte("tmt-colab-share-person-v1:" + address + ":" + person))
	sum[6], sum[8] = sum[6]&15|64, sum[8]&63|128
	raw := hex.EncodeToString(sum[:16])
	return raw[:8] + "-" + raw[8:12] + "-" + raw[12:16] + "-" + raw[16:20] + "-" + raw[20:]
}

// markOwn marks what this writer said.
func markOwn(threads []page.Thread, writer string) {
	if writer == "" {
		return
	}
	for i := range threads {
		threads[i].Own = threads[i].Writer == writer
		for j := range threads[i].Comments {
			threads[i].Comments[j].Own = threads[i].Comments[j].Writer == writer
		}
	}
}

func (h *ShareService) mcpRequest(w http.ResponseWriter, r *http.Request, rest string) {
	page, secret, ok := strings.Cut(rest, "/")
	if !ok {
		h.refuse(w, http.StatusNotFound, "NOT_FOUND")
		return
	}
	a, err := h.address(r.Context(), page, secret, pagestore.MCPAddress)
	if errors.Is(err, pageops.ErrEnded) {
		h.refuse(w, http.StatusNotFound, shareEnded) // 401 starts a sign-in in a client
		return
	}
	if err != nil {
		h.failed(w, err)
		return
	}
	h.mcpGate.Lock()
	full := h.mcp[a.ID] >= shareRequestsOfOne
	if !full {
		h.mcp[a.ID]++
	}
	h.mcpGate.Unlock()
	if full {
		h.refuse(w, http.StatusServiceUnavailable, "UNAVAILABLE")
		return
	}
	defer func() {
		h.mcpGate.Lock()
		defer h.mcpGate.Unlock()
		if h.mcp[a.ID]--; h.mcp[a.ID] == 0 {
			delete(h.mcp, a.ID)
		}
	}()
	out := &heldAnswer{ResponseWriter: w, status: http.StatusOK}
	pagemcp.Serve(out, r, h.visit(a), h.Version)
	if err = h.through(w, r, a.ID, out.send); errors.Is(err, pageops.ErrEnded) {
		h.refuse(w, http.StatusNotFound, shareEnded)
	} else if err != nil {
		h.failed(w, err)
	}
}

// heldAnswer keeps an answer until it may go out.
type heldAnswer struct {
	http.ResponseWriter
	status int
	body   []byte
}

func (a *heldAnswer) WriteHeader(status int) { a.status = status }

func (a *heldAnswer) Write(b []byte) (int, error) {
	a.body = append(a.body, b...)
	return len(b), nil
}

func (a *heldAnswer) send() {
	a.Header().Set("Content-Length", strconv.Itoa(len(a.body)))
	a.ResponseWriter.WriteHeader(a.status)
	_, _ = a.ResponseWriter.Write(a.body)
}

// isOwner checks the key of whoever shares.
func (h *ShareService) isOwner(r *http.Request) bool {
	given := sha256.Sum256([]byte(bearer(r)))
	return subtle.ConstantTimeCompare(given[:], h.key[:]) == 1
}

func sendFile(w http.ResponseWriter, data []byte) {
	defer clear(data)
	// The app knows the type from the page. Nothing here is a page to open.
	header := w.Header()
	header.Set("Content-Type", "application/octet-stream")
	header.Set("Content-Disposition", "attachment")
	header.Set("Content-Length", strconv.Itoa(len(data)))
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}
