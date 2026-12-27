// Package control implements Remote's local owner protocol. Only the owner
// of the serving store can bind. Clients never open a store or retry a write.
package control

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/door"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/line"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objecthub"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/operations"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/pairing"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	Socket          = "control.sock"
	LineBytes       = 24 * 1024
	RequestWait     = 5 * time.Second
	StopWait        = 40 * time.Second
	ServeStartup    = 35 * time.Second
	restartIdleWait = 250 * time.Millisecond
	unsupported     = "REMOTE_CONTROL_UNSUPPORTED"
	unknown         = "Unknown control operation."
)

type objectView interface {
	Snapshot() []objecthub.Status
	WhileIdle(context.Context, func()) (bool, error)
}
type RestartView struct {
	Background    bool
	Registrations []map[string]any
	// Network is the open network entry; the zero value is none. It holds
	// paths of a certificate and a key, never their content.
	Network door.NetworkBinding
	// NetworkSessions are the sessions of that entry.
	NetworkSessions *session.Sessions
}
type Config struct {
	Origin, Prefix string
	Pairing        *pairing.Service
	Invites        *pairing.Invites
	Sessions       *session.Sessions
	Devices        *operations.Devices
	Approval       *operations.Approval
	Stop           *atomic.Bool
	Objects        objectView
	Restart        *RestartView
	Diagnostics    func(uint64) any
	ValidTarget    func(string) bool
	// Sharing is the line to the hosted sharing service.
	Sharing func() line.State
}

type Server struct {
	cfg      Config
	path     string
	file     os.FileInfo
	listener *net.UnixListener
	mu       sync.Mutex
	active   map[*net.UnixConn]struct{}
	workers  sync.WaitGroup
	closed   bool
	once     sync.Once
	closeErr error
}

func socketError(detail any) error {
	return remoteprotocol.NewError("REMOTE_IO", fmt.Sprintf("Control socket failed: %v.", detail))
}
func unsafeState() error {
	return remoteprotocol.NewError("REMOTE_STATE_UNSAFE", "control.sock must be this user's owner-only socket in a private directory.")
}
func invalid() error {
	return remoteprotocol.NewError("REMOTE_INPUT_INVALID", "Invalid remote operation input.")
}

// NetworkStart is how a person opens the network entry.
const NetworkStart = "Start it with tmt remote serve --background --listen <ip:port> --public-origin <https-origin> --tls proxy --proxy-peers <cidrs>, then run this command again."

func noNetworkEntry() error {
	return remoteprotocol.NewError("REMOTE_NETWORK_CLOSED", "Nothing was changed, because Remote runs without a network entry, and only that entry takes invitations. Stop it with tmt remote stop. "+NetworkStart)
}
func outdated() error {
	return remoteprotocol.NewError("REMOTE_SERVE_OUTDATED", "Nothing was changed, because the running Remote is an older version that does not know this command. Run tmt remote stop, or press Ctrl-C in its terminal, then start it again with tmt remote serve --background.")
}
func notRunning() error {
	return remoteprotocol.NewError("REMOTE_NOT_RUNNING", "Remote is not running; start it with tmt remote serve --background, then run this command again.")
}

func privateDirectory(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 || !sys.FileOwnedByEffectiveUser(info) {
		return unsafeState()
	}
	return nil
}
func ownedSocket(info os.FileInfo) bool {
	return info.Mode().Type() == os.ModeSocket && sys.FileOwnedByEffectiveUser(info)
}

// Bind replaces only a stale same-user socket under the live serve lease.
// The caller closes the server before releasing the store.
func Bind(store *remotestore.Store, cfg Config) (*Server, error) {
	if store == nil || cfg.Pairing == nil || cfg.Stop == nil || cfg.Devices == nil || cfg.Sessions == nil || !remoteprotocol.ValidDoorOrigin(cfg.Origin) || !remotestore.ValidRoutePrefix(cfg.Prefix) {
		return nil, invalid()
	}
	s := &Server{cfg: cfg, active: make(map[*net.UnixConn]struct{})}
	err := store.WithServingDirectory(func(dir string) error {
		if err := privateDirectory(dir); err != nil {
			return err
		}
		s.path = filepath.Join(dir, Socket)
		if prev, err := os.Lstat(s.path); err == nil {
			if !ownedSocket(prev) {
				return unsafeState()
			}
			if err := os.Remove(s.path); err != nil {
				return socketError(err)
			}
		} else if !os.IsNotExist(err) {
			return socketError(err)
		}
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: s.path, Net: "unix"})
		if err != nil {
			return socketError(err)
		}
		l.SetUnlinkOnClose(false)
		file, err := os.Lstat(s.path)
		if err != nil || !ownedSocket(file) {
			l.Close()
			return unsafeState()
		}
		s.listener, s.file = l, file
		if err := os.Chmod(s.path, 0600); err != nil {
			l.Close()
			s.unlink()
			return socketError(err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}
func (s *Server) unlink() error {
	current, err := os.Lstat(s.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if os.SameFile(current, s.file) {
		return os.Remove(s.path)
	}
	return nil
}

// Serve runs the accept loop in its caller. The serve owner schedules each
// accepted function once in an independent worker so pairing cannot block stop.
func (s *Server) Serve(launch func(func())) error {
	if launch == nil {
		return invalid()
	}
	for {
		// Automatic offers have no owner stream to drive expiry.
		s.cfg.Pairing.Expire()
		if err := s.listener.SetDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return socketError(err)
		}
		c, err := s.listener.AcceptUnix()
		if errors.Is(err, os.ErrDeadlineExceeded) {
			continue
		}
		if errors.Is(err, net.ErrClosed) {
			return nil
		}
		if err != nil {
			return socketError(err)
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			c.Close()
			return nil
		}
		s.active[c] = struct{}{}
		s.workers.Add(1)
		s.mu.Unlock()
		launch(func() {
			defer s.workers.Done()
			defer func() { c.Close(); s.mu.Lock(); delete(s.active, c); s.mu.Unlock() }()
			s.handle(c)
		})
	}
}
func (s *Server) Close() error {
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true
		err := s.listener.Close()
		for c := range s.active {
			c.CloseRead()
		}
		s.mu.Unlock()
		s.cfg.Pairing.Shutdown()
		s.workers.Wait()
		s.closeErr = errors.Join(err, s.unlink())
	})
	return s.closeErr
}

type document map[string]jsontext.Value
type row = map[string]any

func (d document) text(k string) string {
	var v string
	_ = json.Unmarshal(d[k], &v)
	return v
}
func (d document) only(keys ...string) bool {
	if len(d) != len(keys) {
		return false
	}
	for _, k := range keys {
		if d[k] == nil {
			return false
		}
	}
	return true
}
func readLine(r *bufio.Reader) (document, error) {
	line, err := r.ReadSlice('\n')
	if err != nil {
		return nil, err
	}
	var d document
	if len(line) > LineBytes+1 || json.Unmarshal(line, &d) != nil || d == nil {
		return nil, invalid()
	}
	return d, nil
}
func writeLine(c net.Conn, value any, until time.Time) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := c.SetWriteDeadline(until); err != nil {
		return err
	}
	n, err := c.Write(append(data, '\n'))
	if err == nil && n != len(data)+1 {
		return io.ErrShortWrite
	}
	return err
}
func respond(c net.Conn, value any, err error) error {
	if err != nil {
		var e *remoteprotocol.Error
		if !errors.As(err, &e) {
			e = remoteprotocol.StateUnavailable(err)
		}
		value = row{"error": row{"code": e.Code, "message": e.Message}}
	}
	return writeLine(c, value, time.Now().Add(RequestWait))
}
