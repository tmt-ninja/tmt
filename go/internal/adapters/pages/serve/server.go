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

	"github.com/tmt-ninja/tmt/go/internal/adapters/extserve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pagedecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Server owns the lock through the last admitted write and socket unlink.
// Only the writer mutex can admit page operations on the decoder.
type Server struct {
	root, exe    string
	templateSlot chan struct{}
	// lookupSlot keeps at most one registry lookup in flight per serve (#7826).
	lookupSlot  chan struct{}
	objects     objectchannel.Owner
	core        string
	objectSlots chan struct{}
	releaseInfo release
	activity    activityCache
	facts       workReader
	replacing   bool
	Path        string
	app         *App
	owner       *page.Owner
	local       page.Writer
	lock        *os.File
	listener    *net.UnixListener
	identity    os.FileInfo
	door        string
	edits       pageLocks
	// commandEdits holds a *commandTurn for each page that commands change.
	commandEdits sync.Map
	commandLocks sync.Map // *lockTurn
	writer       writeLock
	links        map[string]workLinks // guarded by writer
	managed      managedReplies
	projects     projectReplies
	hub          broadcastLock
	peers        map[*peer]bool
	guests       map[*guestPeer]bool // under hub; nil unless this serve is a hub
	guestGone    chan struct{}       // a removal that Remote has to hear of
	readers      readerSessions
	attach       attachSlots
	tunnels      sync.WaitGroup
	gate         sync.Mutex
	draining     bool
	admitted     sync.WaitGroup
	pending      map[string]pendingSave
	closed       chan struct{}
	closing      sync.Once
	doorCleanup  func() error
	diagnostic   *extserve.ErrorRecord
	record       *os.File
	shutdown     bool
	holds        chan struct{}
	typed        typedPages
	switched     pageSwitch
	boards       boards
	pictures     pictures
	sharing      pageLocks
	shareWork    shareWork
	filesWithin  time.Duration // of one stop, see filesHome
	shareAnswer  time.Duration // how long a request waits for shareWork
	listWithin   time.Duration // how long a list begins to read pages
	files        fileTending
	rekeyDue     chan struct{}
	endedDue     chan struct{}
	squads       chan newSquad
}

func (s *Server) Space() string { return s.owner.Key.SpaceID() }
func (s *Server) Catalog(ctx context.Context) (*spacestore.Catalog, error) {
	return s.owner.Store.Catalog(ctx, s.owner.Key)
}

// A checked copy uses the original's key. A move opens the stores itself
// under the same lock, before applying either setting.
type opening struct {
	key  *pagestore.KeyFile
	move bool
}

func openOwner(ctx context.Context, root, exe string, inherit bool, copy ...opening) (*Server, error) {
	acquire := spacestore.AcquireServeLock
	if inherit {
		acquire = spacestore.AdoptServeLock
	}
	lock, err := acquire(root)
	if err != nil {
		return nil, err
	}
	s := &Server{root: root, lock: lock, owner: &page.Owner{}, peers: map[*peer]bool{}, pending: map[string]pendingSave{}, closed: make(chan struct{}), door: "unavailable", edits: pageLocks{rank: pageRank}, sharing: pageLocks{rank: sharingRank}, filesWithin: 30 * time.Second, shareAnswer: 10 * time.Second, listWithin: 500 * time.Millisecond}
	ok := false
	defer func() {
		if !ok {
			s.release()
		}
	}()
	if err = refuseShared(root); err != nil {
		return nil, err
	}
	s.owner.Decoder, err = pagedecoder.NewOwner(exe)
	if err != nil {
		return nil, err
	}
	s.owner.Key, err = spacestore.OpenKeyring(root)
	if err != nil {
		return nil, err
	}
	if s.owner.Store, err = spacestore.Open(ctx, root, nil); err != nil {
		return nil, err
	}
	s.local.ID, s.local.Seed, err = s.owner.Store.LocalWriter(ctx, s.owner.Key)
	if err != nil {
		return nil, err
	}
	s.owner.Folded, s.owner.Deleted = s.folded, s.deletedPage
	if err = s.startPages(ctx, root, copy...); err != nil {
		return nil, err
	}
	if len(copy) == 0 {
		s.knowShared(root)
	}
	if len(copy) == 0 || copy[0].move { // a move copies them into its backup
		s.startBoards(ctx, root)
	}
	ok = true
	return s, nil
}

// openPages opens the page store.
func openPages(ctx context.Context, root, space string, copy ...opening) (*pagestore.Store, pagestore.KeyFile, error) {
	var key pagestore.KeyFile
	var err error
	if len(copy) > 0 {
		key = *copy[0].key
	} else if key, err = findPageKey(root, space); err != nil {
		return nil, key, err
	}
	store, err := pagestore.Open(ctx, root, space, key)
	return store, key, err
}

func Bind(ctx context.Context, root, exe string, app *App) (*Server, error) {
	return BindWithLock(ctx, root, exe, app, false)
}
func BindWithLock(ctx context.Context, root, exe string, app *App, inherit bool) (*Server, error) {
	s, err := openOwner(ctx, root, exe, inherit)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			s.release()
		}
	}()
	// It can fail while somebody reads. Commits then keep their promise without it.
	_ = s.owner.Store.UseLog(ctx)
	s.equip(root, exe, app)
	dir, err := os.Open(filepath.Join(root, "colab"))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	s.record, err = sys.OpenEntryNoFollow(dir, "serve-error.json", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	info, err := s.record.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || !sys.FileOwnedByEffectiveUser(info) {
		return nil, os.ErrPermission
	}
	s.diagnostic, err = extserve.ClearErrorRecord(s.record, 16384)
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
			return nil, spacestore.ErrAlreadyServing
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

func (s *Server) equip(root, exe string, app *App) {
	s.app = app
	s.root, s.exe = root, exe
	s.templateSlot = make(chan struct{}, 1)
	s.lookupSlot = make(chan struct{}, 1)
	s.holds = make(chan struct{}, 4)
	s.objectSlots = make(chan struct{}, 2)
	s.rekeyDue = make(chan struct{}, 1)
	s.endedDue = make(chan struct{}, 1)
	s.squads = make(chan newSquad, 16)
	s.owner.Rekeyed = s.rekeyed
}

func (s *Server) release() error { return errors.Join(s.cleanup(), s.lock.Close()) }
func (s *Server) cleanup() error {
	var err error
	if s.listener != nil {
		s.listener.Close()
		if info, e := os.Lstat(s.Path); e == nil && os.SameFile(s.identity, info) {
			err = os.Remove(s.Path)
		} else if !errors.Is(e, os.ErrNotExist) {
			err = os.ErrPermission
		}
	}
	err = errors.Join(err, s.closePages(), s.closeBoards())
	clear(s.local.Seed[:])
	if s.owner.Store != nil {
		err = errors.Join(err, s.owner.Store.Close())
	}
	if s.owner.Key != nil {
		s.owner.Key.Close()
	}
	if s.doorCleanup != nil {
		err = errors.Join(err, s.doorCleanup())
	}
	if s.record != nil {
		if err != nil && s.diagnostic != nil {
			s.diagnostic.Failure("cleanup", "COLAB_OUTCOME_UNKNOWN", "Colab cleanup could not be confirmed.")
		}
		err = errors.Join(err, s.record.Close())
	}
	return err
}

// Stop rejects new writes immediately. Observers can still query pending
// saves while a replacement waits for already admitted work.
func (s *Server) Stop() { s.stop(false) }
func (s *Server) stop(replacing bool) {
	s.closing.Do(func() {
		s.gate.Lock()
		s.draining = true
		s.replacing = replacing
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
	listener := limitedListener{s.listener, make(chan struct{}, 32), make(chan struct{}, 64)}
	server := &http.Server{ConnState: listener.state, ConnContext: markRefused, Handler: refuseFull(s), ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 2 * time.Second, WriteTimeout: 65 * time.Second, MaxHeaderBytes: 8192, ErrorLog: log.New(io.Discard, "", 0)}
	server.SetKeepAlivesEnabled(false)
	cancel := context.AfterFunc(ctx, s.Stop)
	join := s.watchRelease(ctx)
	stopAgents := s.watchAgents(ctx)
	stopSquads := s.squadLoop(ctx)
	rekeyed := s.rekeyLoop(ctx)
	s.nudgeRekey()
	signed := s.endedLoop(ctx)
	s.nudgeEnded()
	cleaned := s.idleLoop(ctx)
	written := s.writeBackLoop(ctx)
	revoked := s.guestRevokeLoop(ctx)
	err := server.Serve(listener)
	stopAgents()
	stopSquads()
	join()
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
	s.shutdown = true
	for p := range s.peers {
		p.conn.CloseNow()
	}
	for g := range s.guests {
		g.end()
	}
	s.hub.Unlock()
	rekeyed()
	signed()
	cleaned()
	written()
	revoked()
	s.shareWork.end()
	s.objects.Close()
	s.tunnels.Wait()
	if err != nil {
		s.diagnostic.Failure("serve", "COLAB_SERVE_FAILED", "Colab serving failed. Run tmt page serve --foreground to see why.")
	}
	err = errors.Join(err, s.cleanup())
	if err == nil {
		err = s.replace(ctx)
	}
	return errors.Join(err, s.lock.Close())
}

// admit pairs the drain decision with the wait group increment so that no
// new mutation can enter after Stop begins waiting.
func (s *Server) admit() bool {
	s.gate.Lock()
	defer s.gate.Unlock()
	if s.draining {
		return false
	}
	s.admitted.Add(1)
	return true
}
