// Package objects implements Remote's lease-bound local-fs object backend.
// Extension names select a subtree. Admission belongs to the object service.
package objects

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"regexp"
	"sync"
	"sync/atomic"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
)

const (
	BackendID       = "local-fs"
	ChunkBytes      = 32768
	MaxPayloadBytes = 12 << 20
	MaxBindingBytes = 2048
	stagingMS       = 86400000
	block           = 4096
	record          = 8192
	fence           = 4608
	treeBase        = 20480
	ledgerBase      = 262144
)

var (
	ErrInvalid     = errors.New("invalid")
	ErrConflict    = errors.New("conflict")
	ErrMissing     = errors.New("missing")
	ErrUnavailable = errors.New("REMOTE_STATE_UNAVAILABLE")
	ErrUnsupported = errors.New("REMOTE_STATE_UNSUPPORTED")
	extensionName  = regexp.MustCompile("^[a-z][a-z0-9-]{0,31}$")
)

type Capacity string

func (c Capacity) Error() string { return "capacity: " + string(c) }

type ID [32]byte

type Key struct{ Namespace, Object ID }

type Spec struct {
	Intent  ID
	Key     Key
	Digest  [32]byte
	Length  int64
	Binding []byte
}

func (s Spec) equal(other Spec) bool {
	return s.Intent == other.Intent && s.Key == other.Key && s.Digest == other.Digest && s.Length == other.Length && bytes.Equal(s.Binding, other.Binding)
}

type Progress struct {
	Intent    ID
	NextIndex uint32
	Received  int64
}

type State string

const (
	NotObserved State = "not-observed"
	Pending     State = "pending"
	Committed   State = "committed"
	Discarded   State = "discarded"
	Expired     State = "expired"
	Unknown     State = "unknown"
	Unavailable State = "unavailable"
)

type Transfer struct {
	State                State
	Original             Spec
	AdoptedMS, ExpiresMS int64
	Progress             Progress
}

type Quotas struct {
	NamespaceBytes, ExtensionBytes, InstallationBytes       uint64
	NamespaceEntries, ExtensionEntries, InstallationEntries uint32
	ActiveIntents, RetainedExtension, RetainedInstallation  uint32
}

func ContractQuotas() Quotas {
	return Quotas{64 << 20, 512 << 20, 1024 << 20, 1024, 8192, 32768, 32, 16384, 65536}
}

type Usage struct {
	ChargedBytes                               uint64
	Entries, ActiveUploads, RetainedIdentities uint32
}

type Local struct{ inner *backend }

type Handle struct {
	inner *backend
	ext   string
}

type backend struct {
	lease      *remotestore.ObjectLedger
	db         *sql.DB
	root       string
	now        func() int64
	quotas     Quotas
	unmeasured atomic.Bool
	flights    flights
}

type operation struct {
	*backend
	ctx context.Context
	ext string
}

func Open(ctx context.Context, store *remotestore.Store, q Quotas, nowMS func() int64) (*Local, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if nowMS == nil {
		return nil, ErrInvalid
	}
	lease, err := store.OpenObjectLedger(ctx)
	if err != nil {
		return nil, classify(err)
	}
	b := &backend{lease: lease, now: nowMS, quotas: q}
	err = lease.Use(func(db *sql.DB, root string) error {
		b.db, b.root = db, root
		o := operation{b, ctx, ""}
		if err := o.schema(); err != nil {
			return err
		}
		if err := o.reconcile(); err != nil {
			return err
		}
		_, err := o.usage(nil)
		return err
	})
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return nil, classify(errors.Join(err, lease.Close()))
	}
	return &Local{b}, nil
}

func (l *Local) Close() error { return l.inner.lease.Close() }

// DataRoot anchors extension sockets to the same serving lease as the ledger.
func (l *Local) DataRoot() string { return l.inner.root }

func (l *Local) Handle(ext string) (Handle, error) {
	if !ValidExtension(ext) {
		return Handle{}, ErrInvalid
	}
	return Handle{l.inner, ext}, nil
}

func ValidExtension(ext string) bool { return ext != "remote" && extensionName.MatchString(ext) }

func classify(err error) error {
	var limit Capacity
	if err == nil || errors.As(err, &limit) {
		return err
	}
	for _, kind := range []error{ErrInvalid, ErrConflict, ErrMissing, ErrUnavailable, ErrUnsupported, remotestore.ErrUnsafeObjects, context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, kind) {
			return err
		}
	}
	return errors.Join(ErrUnavailable, err)
}

// Keep the lease through the last effect, and suppress late results even on
// purely observational and idempotent paths.
func run[T any](ctx context.Context, b *backend, ext string, f func(operation) (T, error)) (T, error) {
	var result, zero T
	if b == nil {
		return zero, ErrUnavailable
	}
	err := b.lease.Use(func(*sql.DB, string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var err error
		result, err = f(operation{b, ctx, ext})
		return err
	})
	if ctx.Err() != nil {
		return zero, ctx.Err()
	}
	if err != nil {
		return zero, classify(err)
	}
	return result, nil
}

func (l *Local) Reconcile(ctx context.Context) error {
	_, err := run(ctx, l.inner, "", func(o operation) (struct{}, error) { return struct{}{}, o.reconcile() })
	return err
}

func (l *Local) InstallationUsage(ctx context.Context) (Usage, error) {
	return run(ctx, l.inner, "", func(o operation) (Usage, error) { return o.usage(nil) })
}

func (h Handle) Usage(ctx context.Context, ns *ID) (Usage, error) {
	return run(ctx, h.inner, h.ext, func(o operation) (Usage, error) { return o.usage(ns) })
}

func (l *Local) TransfersIdle(ctx context.Context) (bool, error) {
	return run(ctx, l.inner, "", func(o operation) (bool, error) {
		u, err := o.usage(nil)
		if err != nil || u.ActiveUploads != 0 || !o.flights.mu.TryLock() {
			return false, err
		}
		defer o.flights.mu.Unlock()
		return len(o.flights.namespaces) == 0, nil
	})
}

type scoped struct {
	ext string
	id  ID
}

type flights struct {
	mu         sync.Mutex
	namespaces map[scoped]int
	intents    map[scoped]bool
	draining   map[scoped]bool
	changed    chan struct{}
}

// An exclusive drain starts only after the durable fence. Never wait for
// storage with the flight mutex held.
func (o operation) hold(ns ID, intent *ID, drain bool) (func(), error) {
	f := &o.flights
	key := scoped{o.ext, ns}
	var transfer scoped
	if intent != nil {
		transfer = scoped{o.ext, *intent}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.changed == nil {
		f.changed = make(chan struct{})
		f.namespaces = make(map[scoped]int)
		f.intents = make(map[scoped]bool)
		f.draining = make(map[scoped]bool)
	}
	for f.draining[key] || drain && f.namespaces[key] != 0 || intent != nil && f.intents[transfer] {
		changed := f.changed
		f.mu.Unlock()
		select {
		case <-o.ctx.Done():
		case <-changed:
		}
		f.mu.Lock()
		if err := o.ctx.Err(); err != nil {
			return nil, err
		}
	}
	if drain {
		f.draining[key] = true
	}
	if intent != nil {
		f.intents[transfer] = true
	}
	f.namespaces[key]++
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		if drain {
			delete(f.draining, key)
		}
		if intent != nil {
			delete(f.intents, transfer)
		}
		f.namespaces[key]--
		if f.namespaces[key] == 0 {
			delete(f.namespaces, key)
		}
		close(f.changed)
		f.changed = make(chan struct{})
	}, nil
}
