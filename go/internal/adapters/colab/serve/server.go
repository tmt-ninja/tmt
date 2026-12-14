// Package serve mounts Colab on Remote's private extension socket. Remote
// authenticates the browser. The Colab store verifies its current grant.
package serve

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Server owns the lock through the last admitted write and socket unlink.
// Only the writer mutex can admit page operations on the decoder.
type Server struct {
	Path       string
	app        *App
	owner      *page.Owner
	local      page.Writer
	lock       *os.File
	listener   *net.UnixListener
	identity   os.FileInfo
	door       string
	writer     sync.Mutex
	hub        sync.Mutex
	peers      map[*peer]bool
	tunnels    sync.WaitGroup
	gate       sync.Mutex
	draining   bool
	admitted   sync.WaitGroup
	pending    map[string]scope
	closed     chan struct{}
	closing    sync.Once
	beforeSave func()
}

func (s *Server) Space() string { return s.owner.Key.SpaceID() }
func (s *Server) Pages(ctx context.Context) ([]string, error) {
	return s.owner.Store.Pages(ctx, s.owner.Key)
}

func Bind(ctx context.Context, root, exe string, app *App) (*Server, error) {
	lock, err := colabstore.AcquireServeLock(root)
	if err != nil {
		return nil, err
	}
	s := &Server{lock: lock, app: app, owner: &page.Owner{}, peers: map[*peer]bool{}, pending: map[string]scope{}, closed: make(chan struct{}), door: "unavailable"}
	ok := false
	defer func() {
		if !ok {
			s.release()
		}
	}()
	s.owner.Decoder, err = colabdecoder.NewOwner(exe)
	if err != nil {
		return nil, err
	}
	s.owner.Key, err = colabstore.OpenKeyring(root)
	if err != nil {
		return nil, err
	}
	s.owner.Store, err = colabstore.Open(ctx, root, nil)
	if err != nil {
		return nil, err
	}
	s.local.ID, s.local.Seed, err = s.owner.Store.LocalWriter(ctx, s.owner.Key)
	if err != nil {
		return nil, err
	}
	s.Path = filepath.Join(root, "colab", "door.sock")
	if info, err := os.Lstat(s.Path); err == nil {
		if info.Mode().Type() != os.ModeSocket || !sys.FileOwnedByEffectiveUser(info) {
			return nil, os.ErrPermission
		}
		// Only an abandoned socket under our exclusive lease may be replaced.
		probe, err := net.DialTimeout("unix", s.Path, time.Second)
		if err == nil {
			probe.Close()
			return nil, colabstore.ErrAlreadyServing
		}
		if !sys.SocketConnectionRefused(err) {
			return nil, err
		}
		if err = os.Remove(s.Path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	s.listener, err = net.ListenUnix("unix", &net.UnixAddr{Name: s.Path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	s.listener.SetUnlinkOnClose(false)
	s.identity, err = os.Lstat(s.Path)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(s.Path, 0600); err != nil {
		return nil, err
	}
	ok = true
	return s, nil
}

func (s *Server) release() error {
	var err error
	if s.listener != nil {
		s.listener.Close()
		if info, e := os.Lstat(s.Path); e == nil && os.SameFile(s.identity, info) {
			err = os.Remove(s.Path)
		} else if !errors.Is(e, os.ErrNotExist) {
			err = os.ErrPermission
		}
	}
	clear(s.local.Seed[:])
	if s.owner.Store != nil {
		err = errors.Join(err, s.owner.Store.Close())
	}
	if s.owner.Key != nil {
		s.owner.Key.Close()
	}
	return errors.Join(err, s.lock.Close())
}

// Stop rejects new writes immediately. Observers can still query pending
// saves while a replacement waits for already admitted work.
func (s *Server) Stop() {
	s.closing.Do(func() {
		s.gate.Lock()
		s.draining = true
		s.gate.Unlock()
		s.admitted.Wait()
		s.listener.Close()
		close(s.closed)
	})
}

// Discard releases a bound server whose startup was cancelled before Run.
func (s *Server) Discard() error { s.Stop(); return s.release() }

func (s *Server) Run(ctx context.Context, door string) error {
	s.door = door
	server := &http.Server{Handler: s, ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 2 * time.Second, WriteTimeout: 65 * time.Second, MaxHeaderBytes: 8192, ErrorLog: log.New(io.Discard, "", 0)}
	server.SetKeepAlivesEnabled(false)
	cancel := context.AfterFunc(ctx, s.Stop)
	err := server.Serve(s.listener)
	cancel()
	if errors.Is(err, net.ErrClosed) || errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	s.Stop()
	<-s.closed
	// Shutdown waits for HTTP handlers. WebSocket upgrades are hijacked
	// connections and must be closed and joined separately.
	wait, done := context.WithTimeout(context.Background(), 70*time.Second)
	defer done()
	if e := server.Shutdown(wait); e != nil {
		err = errors.Join(err, e, server.Close())
	}
	s.hub.Lock()
	for p := range s.peers {
		p.conn.CloseNow()
	}
	s.hub.Unlock()
	s.tunnels.Wait()
	return errors.Join(err, s.release())
}
