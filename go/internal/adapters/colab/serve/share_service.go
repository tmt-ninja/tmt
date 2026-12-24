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
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/sharepage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
)

// ShareService lets people and agents use single pages by an address. It has
// no space, Remote, devices or agents, only the page store and the files, and it
// answers only what share_door.go lists. See share-service-v1.md.
type ShareService struct {
	*Server
	pages    *sharepage.Service
	store    *pagestore.Store
	listener net.Listener
	hosts    []string
	key      [32]byte // the hash of the key of whoever shares
	requests chan struct{}
	opening  chan struct{} // connections that have not said their address
	uploads  chan struct{} // files that are coming in
	mcp      map[string]int
	mcpGate  sync.Mutex
	publish  sync.Mutex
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

// OpenShare opens the folder of a share service, or makes it, and listens on
// this machine. Port 0 takes a free one.
func OpenShare(ctx context.Context, dir, exe string, port int, app *App) (_ *ShareService, err error) {
	root, err := shareFolder(dir)
	if err != nil {
		return nil, err
	}
	h := &ShareService{requests: make(chan struct{}, shareRequests), opening: make(chan struct{}, shareOpening), uploads: make(chan struct{}, uploads), mcp: map[string]int{}}
	if err = h.open(ctx, root); errors.Is(err, colabstore.ErrAlreadyServing) {
		return nil, errors.New("a share service is running already on " + root)
	}
	if err != nil {
		return nil, err
	}
	s := h.Server
	h.ctx, h.end = context.WithCancel(context.Background())
	defer func() {
		if err != nil {
			h.end()
			err = errors.Join(err, s.release())
		}
	}()
	s.equip(root, exe, app)
	key, err := shareKey(filepath.Join(root, "colab"))
	if err != nil {
		return nil, err
	}
	h.key = sha256.Sum256([]byte(key))
	if err := h.tidyFiles(ctx); err != nil {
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

func (h *ShareService) addresses() *pagestore.Store { return h.store }

// Run answers until ctx ends, and then finishes what was admitted.
func (h *ShareService) Run(ctx context.Context) error {
	s := h.Server
	server := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 8192, ErrorLog: log.New(io.Discard, "", 0)}
	tended := h.tendLoop(ctx)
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
	tended()
	s.tunnels.Wait()
	return errors.Join(err, s.release())
}

// Close releases a service that never ran.
func (h *ShareService) Close() error {
	h.end()
	h.Server.Stop()
	return errors.Join(h.listener.Close(), h.release())
}

// endAddresses ends one address, or all of a page. Once it returns, nothing more
// comes through them, and none of their connections is open.
func (h *ShareService) endAddresses(ctx context.Context, id, page string) error {
	s := h.Server
	return h.pages.End(ctx, id, page, time.Now(), func(ended []string) {
		s.hub.Lock()
		defer s.hub.Unlock()
		for g := range s.guests {
			if slices.Contains(ended, g.who.member) {
				g.end()
				h.pages.Pages.EndGuest(g.who.page, g.who.member)
			}
		}
	})
}

// tendLoop removes what is past its time, until ctx ends.
func (h *ShareService) tendLoop(ctx context.Context) func() {
	done := make(chan struct{})
	// The same timer-started worker as watchRelease.
	time.AfterFunc(0, func() {
		defer close(done)
		ticker := time.NewTicker(idlePoll)
		defer ticker.Stop()
		for {
			h.pages.Pages.Tend(ctx, time.Now(), func() ([]string, error) { return h.store.Pages(ctx) })
			select {
			case <-ctx.Done():
				return
			case <-h.closed:
				return
			case <-ticker.C:
			}
		}
	})
	return func() { <-done }
}

// Commented has the tabs on a page read its comments again.
func (h *ShareService) Commented(page string) {
	h.hub.Lock()
	defer h.hub.Unlock()
	h.guestThreadsDue(page)
}

func (h *ShareService) DiskRefuses(err error) bool { return colabstore.DiskRefuses(err) }

func (h *ShareService) Report(err error) { log.Printf("colab share: %v", err) }
