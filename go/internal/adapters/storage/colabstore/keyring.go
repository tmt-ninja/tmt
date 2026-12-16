package colabstore

import (
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"os"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/extstate"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	ownerKeyName     = "owner.key"
	serveLockName    = "serve.lock"
	keyringLockName  = "keyring.lock"
	templateLockName = "template-saves.lock"
)

var (
	ErrInvalidOwnerKey = errors.New("Invalid owner key length; key was not replaced.")
	ErrAlreadyServing  = errors.New("Local space is already serving.")
	ErrKeyringBusy     = errors.New("Owner keyring publication is already in progress.")
)

// AcquireServeLock reserves the same file and flock as native Colab. The
// caller holds the returned descriptor for the whole serving lifecycle.
func AcquireServeLock(root string) (*os.File, error) {
	layout, err := extstate.OpenLayout(root, "colab", stateFiles)
	if err != nil {
		return nil, err
	}
	dir, err := os.Open(layout.Directory)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return lockPrivateFile(dir, serveLockName, ErrAlreadyServing)
}

// AcquireTemplateLock serializes name admission through publication across
// pages, including saves from native Colab using this same sibling lock.
func AcquireTemplateLock(ctx context.Context, root string) (*os.File, error) {
	layout, err := extstate.ExistingLayout(root, "colab", stateFiles)
	if err != nil {
		return nil, err
	}
	if layout == nil {
		return nil, os.ErrNotExist
	}
	dir, err := os.Open(layout.Directory)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	busy := errors.New("template save in progress")
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// Concurrent first opens on macOS can report ENOENT while the
	// other creator publishes the lock. Retry only that first open.
	for first := true; ; first = false {
		f, err := lockPrivateFile(dir, templateLockName, busy)
		if first && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != busy {
			return f, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func lockPrivateFile(dir *os.File, name string, contention error) (*os.File, error) {
	file, err := sys.OpenEntryNoFollow(dir, name, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err == nil && !privateFile(info) {
		err = errUnsafeFile
	}
	if err == nil {
		var acquired bool
		acquired, err = sys.TryLockExclusive(file)
		if err == nil && !acquired {
			err = contention
		}
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

// Keyring holds signing material without a private-key export method.
type Keyring struct {
	seed       [ed25519.SeedSize]byte
	owner      [ed25519.PublicKeySize]byte
	space      string
	closed     bool
	membership atomic.Pointer[membershipLog]
}

func ReadKeyring(root string) (*Keyring, error) {
	layout, err := extstate.ExistingLayout(root, "colab", stateFiles)
	if err != nil {
		return nil, err
	}
	if layout == nil {
		return nil, os.ErrNotExist
	}
	dir, err := os.Open(layout.Directory)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return readKeyring(dir)
}

func readKeyring(dir *os.File) (*Keyring, error) {
	file, err := sys.OpenEntryNoFollow(dir, ownerKeyName, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !privateFile(info) {
		return nil, errUnsafeFile
	}
	raw, err := io.ReadAll(io.LimitReader(file, ed25519.SeedSize+1))
	defer clear(raw)
	if err != nil {
		return nil, err
	}
	if len(raw) != ed25519.SeedSize {
		return nil, ErrInvalidOwnerKey
	}
	key := &Keyring{seed: [ed25519.SeedSize]byte(raw)}
	key.owner = colabmodel.SigningPublicKey(key.seed)
	key.space, err = colabmodel.SpaceID(key.owner)
	if err != nil {
		key.Close()
		return nil, ErrInvalidOwnerKey
	}
	return key, nil
}

func (k *Keyring) Close() {
	clear(k.seed[:])
	k.membership.Store(nil)
	k.closed = true
}

func (k *Keyring) SpaceID() string       { return k.space }
func (k *Keyring) OwnerPublic() [32]byte { return k.owner }

func (k *Keyring) SignStatement(previous *colabmodel.StatementHead, op string, payload []byte) (*colabmodel.StatementEnvelope, error) {
	if k.closed {
		return nil, os.ErrClosed
	}
	return colabmodel.SignStatement(k.space, previous, op, payload, k.seed)
}

func (k *Keyring) SealWrap(header colabmodel.WrapHeader, secret [32]byte) (*colabmodel.WrapEnvelope, error) {
	if k.closed {
		return nil, os.ErrClosed
	}
	return colabmodel.SealWrap(header, secret, k.seed)
}

// ManagementMember derives the stable owner-local management principal.
func (k *Keyring) ManagementMember() (colabmodel.OwnerMember, error) {
	if k.closed {
		return colabmodel.OwnerMember{}, os.ErrClosed
	}
	return colabmodel.ManagementMember(k.seed, k.space)
}

// AdoptServeLock accepts the previous process's open description only
// when it still names this private root's lock.
func AdoptServeLock(root string) (*os.File, error) {
	layout, err := extstate.ExistingLayout(root, "colab", stateFiles)
	if err != nil {
		return nil, err
	}
	if layout == nil {
		return nil, os.ErrNotExist
	}
	dir, err := os.Open(layout.Directory)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	expected, err := sys.OpenEntryNoFollow(dir, serveLockName, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer expected.Close()
	info, err := expected.Stat()
	if err != nil || !privateFile(info) {
		return nil, errUnsafeFile
	}
	actual, err := os.Stdin.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return nil, errUnsafeFile
	}
	lock, err := sys.TakeStdin()
	if err != nil {
		return nil, err
	}
	ok, err := sys.TryLockExclusive(lock)
	if err != nil || !ok {
		lock.Close()
		if err == nil {
			err = ErrAlreadyServing
		}
		return nil, err
	}
	return lock, nil
}
