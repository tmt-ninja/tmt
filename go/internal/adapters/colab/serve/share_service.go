package serve

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
)

// ShareService lets people and agents use single pages by an address. It is a
// serve with a space of its own that has no Remote, devices or agents, and it
// answers only what share_door.go lists. See share-service-v1.md.
type ShareService struct {
	*Server
	listener net.Listener
	hosts    []string
	key      [32]byte // the hash of the key of whoever shares
	requests chan struct{}
	opening  chan struct{} // connections that have not said their address
	uploads  chan struct{} // files that are coming in
	mcp      map[string]int
	mcpGate  sync.Mutex
	publish  sync.Mutex
	turns    sync.Map         // one MCP writer's edits at a time, by address
	answers  map[*answer]bool // on their way through an address. The hub's lock guards it
	ctx      context.Context
	end      context.CancelFunc
	// Version is what an MCP client hears of the service.
	Version string
}

const (
	shareRequests      = 64
	shareOpening       = 16
	shareSockets       = 64
	shareSocketsOfOne  = 16
	shareRequestsOfOne = 16
)

var sourceOfBlocks = sha256.Sum256(nil)

// OpenShare opens the folder of a share service, or makes it, and listens on
// this machine. Port 0 takes a free one.
func OpenShare(ctx context.Context, dir, exe string, port int, app *App) (_ *ShareService, err error) {
	root, err := shareFolder(dir)
	if err != nil {
		return nil, err
	}
	s, err := openOwner(ctx, root, exe, false, opening{share: true})
	if errors.Is(err, colabstore.ErrAlreadyServing) {
		return nil, errors.New("a share service is running already on " + root)
	}
	if err != nil {
		return nil, err
	}
	h := &ShareService{Server: s, requests: make(chan struct{}, shareRequests), opening: make(chan struct{}, shareOpening), uploads: make(chan struct{}, uploads), mcp: map[string]int{}, answers: map[*answer]bool{}}
	h.ctx, h.end = context.WithCancel(context.Background())
	defer func() {
		if err != nil {
			h.end()
			err = errors.Join(err, s.release())
		}
	}()
	_ = s.owner.Store.UseLog(ctx) // as in a serve
	s.equip(root, exe, app)
	s.guests = map[*guestPeer]bool{}
	key, err := shareKey(filepath.Join(root, "colab"))
	if err != nil {
		return nil, err
	}
	h.key = sha256.Sum256([]byte(key))
	if err := s.tidyFiles(ctx); err != nil {
		log.Printf("colab share: files that no page has stay for now: %v", err)
	}
	h.listener, err = (&net.ListenConfig{}).Listen(ctx, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	_, at, err := net.SplitHostPort(h.listener.Addr().String())
	if err != nil {
		return nil, errors.Join(err, h.listener.Close())
	}
	h.hosts = []string{"127.0.0.1:" + at, "localhost:" + at}
	return h, nil
}

// Address is where the service listens.
func (h *ShareService) Address() string { return "http://" + h.hosts[0] }

// KeyPath names the file with the key of whoever shares.
func (h *ShareService) KeyPath() string { return filepath.Join(h.root, "colab", shareKeyName) }

// OpenAddresses counts the addresses that somebody can use.
func (h *ShareService) OpenAddresses(ctx context.Context) (n int, err error) {
	list, err := h.addresses().Addresses(ctx)
	for _, a := range list {
		if a.Ended == 0 {
			n++
		}
	}
	return n, err
}

func (h *ShareService) addresses() *pagestore.Store { return h.owner.Pages.Guests() }

// Run answers until ctx ends, and then finishes what was admitted.
func (h *ShareService) Run(ctx context.Context) error {
	s := h.Server
	server := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 8192, ErrorLog: log.New(io.Discard, "", 0)}
	cleaned, written := s.idleLoop(ctx), s.writeBackLoop(ctx)
	stopped := context.AfterFunc(ctx, func() {
		h.end()
		s.Stop()
		h.listener.Close()
	})
	defer stopped()
	err := server.Serve(h.listener)
	if errors.Is(err, net.ErrClosed) || errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	h.end()
	s.Stop()
	wait, done := context.WithTimeout(context.Background(), 70*time.Second)
	defer done()
	if e := server.Shutdown(wait); e != nil {
		err = errors.Join(err, e, server.Close())
	}
	s.hub.Lock()
	s.shutdown = true
	for g := range s.guests {
		g.end()
	}
	s.hub.Unlock()
	cleaned()
	written()
	s.tunnels.Wait()
	return errors.Join(err, s.release())
}

// Close releases a service that never ran.
func (h *ShareService) Close() error {
	h.end()
	h.Server.Stop()
	return errors.Join(h.listener.Close(), h.release())
}

// answer is one that is being written to whoever has an address.
type answer struct {
	address, page string
	cut           func()
	written       chan struct{}
}

// through writes an answer to whoever has an address, unless it has ended. The
// error then says so, and nothing is written.
func (h *ShareService) through(w http.ResponseWriter, r *http.Request, address string, write func()) error {
	limits := http.NewResponseController(w)
	a, err := h.beginAnswer(r.Context(), address, func() { _ = limits.SetWriteDeadline(time.Unix(1, 0)) })
	if err != nil {
		return err
	}
	defer func() {
		h.hub.Lock()
		delete(h.answers, a)
		h.hub.Unlock()
		close(a.written)
	}()
	write()
	_ = limits.Flush() // or the rest is written when the request is over
	return nil
}

func (h *ShareService) beginAnswer(ctx context.Context, address string, cut func()) (*answer, error) {
	h.hub.Lock()
	defer h.hub.Unlock()
	// An end takes the hub's lock, and either finds this answer or is found here.
	open, err := h.stillOpen(ctx, address)
	if err != nil {
		return nil, err
	}
	a := &answer{address: open.ID, page: open.Page, cut: cut, written: make(chan struct{})}
	h.answers[a] = true
	return a, nil
}

// endAddresses ends one address, or all of a page. Once it returns, nothing more
// is stored through them, and no content of the page is written.
func (h *ShareService) endAddresses(ctx context.Context, id, page string) error {
	last, err := h.closeAddresses(ctx, id, page)
	for _, written := range last {
		written()
	}
	return err
}

// closeAddresses ends them and cuts off what is being written. The caller waits
// for the last writes without a lock, as their writers need the hub. A writer is
// found until its last write is over, so an end that comes again, or meets
// another one, waits for the same writes.
func (h *ShareService) closeAddresses(ctx context.Context, id, page string) (last []func(), err error) {
	s := h.Server
	s.writer.Lock()
	defer s.writer.Unlock()
	s.hub.Lock()
	defer s.hub.Unlock()
	_, err = h.addresses().EndAddresses(ctx, id, page, uint64(time.Now().UnixMilli()))
	if err != nil {
		return nil, err
	}
	for g := range s.guests {
		if g.who.member == id || g.who.page == page {
			g.end()
			s.owner.Pages.EndGuest(g.who.page, g.who.member)
			last = append(last, g.lastFrame)
		}
	}
	for a := range h.answers {
		if a.address == id || a.page == page {
			a.cut()
			last = append(last, func() { <-a.written })
		}
	}
	return last, nil
}
