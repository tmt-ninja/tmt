// Package objecthub owns Remote's installation-wide local object channels.
package objecthub

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objects"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
	"github.com/tmt-ninja/tmt/go/internal/extobjects/carrier"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

type declaration struct {
	name    string
	tunnels int
	http    bool
}

type slot struct {
	declaration
	backend         objects.Handle
	active          *channel
	setup           *flight
	reason          string
	retry, cooldown time.Time
	backoff         time.Duration
}

// settle is how long after its arrival a read grant may still wait for a
// session that could not be checked. It is far below request: an extension that gets no result in that
// time ends the channel for everybody.
type bounds struct{ request, callback, settle time.Duration }
type connector func(context.Context, string) (net.Conn, error)

type Service struct {
	ctx          context.Context
	stop         context.CancelFunc
	host, prefix string
	connect      connector
	local        *objects.Local
	budget       *carrier.Budget
	nowMS        func() int64
	quotas       objects.Quotas
	bounds       bounds
	worker       sync.WaitGroup
	closeOnce    sync.Once
	closeErr     error
	wake         chan struct{}
	mu           sync.Mutex
	slots        []*slot
	retired      []*channel
	origins      map[wire.Uuid4]*Ticket
	permits      map[wire.Uuid4]*permit
}

func uuid() wire.Uuid4 {
	var v wire.Uuid4
	rand.Read(v[:])
	v[6] = v[6]&15 | 64
	v[8] = v[8]&63 | 128
	return v
}

// Local declarations belong to the installation, never the incoming route.
func localDeclarations() []declaration {
	return []declaration{{name: "colab", tunnels: 16, http: true}}
}

// Open takes the door's trusted host and prefix (without trailing slash).
// Only static Local declarations participate. Close before releasing store.
func Open(ctx context.Context, store *remotestore.Store, host, prefix string) (*Service, error) {
	return open(ctx, store, host, prefix, localDeclarations(), objects.ContractQuotas(), func() int64 { return time.Now().UnixMilli() })
}

func open(ctx context.Context, store *remotestore.Store, host, prefix string, decls []declaration, q objects.Quotas, clock func() int64) (*Service, error) {
	if len(decls) == 0 {
		return nil, nil
	}
	s := &Service{
		host: host, prefix: prefix, nowMS: clock, quotas: q,
		budget: carrier.ContractBudget(), bounds: bounds{30 * time.Second, 5 * time.Second, 5 * time.Second},
		wake:    make(chan struct{}, 1),
		origins: make(map[wire.Uuid4]*Ticket), permits: make(map[wire.Uuid4]*permit),
	}
	for _, d := range decls {
		if !objects.ValidExtension(d.name) || s.find(d.name) != nil || d.tunnels <= 0 {
			return nil, objects.ErrInvalid
		}
		s.slots = append(s.slots, &slot{declaration: d, reason: "setup"})
	}
	local, err := objects.Open(ctx, store, q, clock)
	if err != nil {
		return nil, err
	}
	s.local = local
	for _, d := range s.slots {
		d.backend, _ = local.Handle(d.name)
	}
	s.connect = s.dial
	s.ctx, s.stop = context.WithCancel(context.Background())
	s.worker.Go(s.run)
	return s, nil
}

func (s *Service) find(name string) *slot {
	for _, d := range s.slots {
		if d.name == name {
			return d
		}
	}
	return nil
}

func (s *Service) mount(name string) string { return s.prefix + "/x/" + name + "/" }

func (s *Service) dial(ctx context.Context, name string) (net.Conn, error) {
	dir := filepath.Join(s.local.DataRoot(), name)
	path := filepath.Join(dir, "door.sock")
	for _, item := range []struct {
		path string
		kind os.FileMode
	}{{dir, os.ModeDir}, {path, os.ModeSocket}} {
		info, err := os.Lstat(item.path)
		if err != nil {
			return nil, err
		}
		if info.Mode().Type() != item.kind || info.Mode().Perm()&0077 != 0 || !sys.FileOwnedByEffectiveUser(info) {
			return nil, errors.New("unsafe extension endpoint")
		}
	}
	return (&net.Dialer{}).DialContext(ctx, "unix", path)
}

func (s *Service) Close() error {
	s.closeOnce.Do(func() {
		s.stop()
		s.worker.Wait()
		s.closeErr = s.local.Close()
	})
	return s.closeErr
}

type Status struct {
	Extension string `json:"extension"`
	State     string `json:"state"`
	Reason    string `json:"reason,omitempty"`
}

// Snapshot also serves a degraded door after Open failed. It never opens
// storage, activates an extension or exposes private endpoint details.
func (s *Service) Snapshot() []Status {
	if s == nil {
		out := []Status{}
		for _, d := range localDeclarations() {
			out = append(out, Status{d.name, "unavailable", "storage"})
		}
		return out
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Status, 0, len(s.slots))
	for _, d := range s.slots {
		v := Status{d.name, "unavailable", d.reason}
		if d.running() {
			v.State, v.Reason = "ready", ""
		} else if d.setup != nil && s.ctx.Err() == nil {
			v.State, v.Reason = "starting", ""
		}
		out = append(out, v)
	}
	return out
}

func (d *slot) running() bool {
	return d.active != nil && d.active.ctx.Err() == nil && d.active.bus.Fault() == nil
}

func (s *Service) idle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.slots {
		if d.setup != nil {
			return false
		}
	}
	return s.ctx.Err() == nil && s.budget.IsIdle()
}

// WhileIdle samples both the wire budget and durable transfers. Never hold
// the registry lock over ledger I/O or the restart decision.
func (s *Service) WhileIdle(ctx context.Context, action func()) (bool, error) {
	if s == nil {
		return false, ErrUnavailable
	}
	if !s.idle() {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	ok, err := s.local.TransfersIdle(ctx)
	if err != nil || !ok || !s.idle() {
		return false, err
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	action()
	return true, nil
}

// ListenerAbsent distinguishes an extension that is not running from a
// broken handshake or an unsafe listener. Only the former is silent.
func ListenerAbsent(err error) bool {
	return errors.Is(err, os.ErrNotExist) || sys.SocketConnectionRefused(err)
}
