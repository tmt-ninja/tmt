// Package extstate updates one extension-owned document the way the native
// tmt-extension-state Document does: one lock per directory identity under
// <state root>/document-locks, a current-byte change, and one reserved
// staging name published by an atomic rename. Go and native writers of the
// same file exclude each other through that lock.
package extstate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	locksDirectory = "document-locks"
	stagingSuffix  = ".tmt-staging"
	// WriteWait bounds waiting for another writer, as native WRITE_WAIT.
	WriteWait = 5 * time.Second
)

// Error is a state failure, printed as the native StateError prints it.
// Errors from a caller's change or admit function are returned unwrapped.
type Error struct {
	Path, Operation, Reason, Retry string
	Err                            error
	// Timeout, Uncertain: the native variants with their own wording;
	// MaybeSaved marks a timeout after which the change may be saved.
	Timeout, Uncertain, MaybeSaved bool
	// Cleanup is a staging cleanup failure that followed this one.
	Cleanup error
}

func (e *Error) Error() string {
	var text string
	switch {
	case e.Timeout:
		started := "the change was not started"
		if e.MaybeSaved {
			started = "the change may not be saved"
		}
		text = e.Path + ": " + e.Operation + " timed out: " + errorText(e.Err) + "; " + started + ". Retry: " + e.Retry
	case e.Uncertain:
		text = e.Path + ": " + e.Operation + ": " + errorText(e.Err) + "; new bytes may already be saved. Retry: " + e.Retry
	case e.Reason != "":
		text = e.Path + ": " + e.Reason
	default:
		text = e.Path + ": " + e.Operation + ": " + errorText(e.Err)
	}
	if e.Cleanup != nil {
		text += "; staging cleanup also failed: " + errorText(e.Cleanup)
	}
	return text
}

func (e *Error) Unwrap() error { return e.Err }

func errorText(err error) string {
	if err == nil {
		return ""
	}
	var failure sqliteFailure
	if errors.As(err, &failure) {
		return failure.Error()
	}
	return sys.IOErrorText(err)
}

func ioError(path, operation string, err error) *Error {
	return &Error{Path: path, Operation: operation, Err: err}
}

func unsafe(path, reason string) *Error { return &Error{Path: path, Reason: reason} }

// Document is one file updated under the shared document lock.
type Document struct {
	stateRoot, destination, retry string
	limit                         int64
	// Admit, when set, checks the open current file before it is read.
	Admit func(*os.File) error
	// PublishMode, when set, is the mode of every published file; by
	// default a replacement keeps the current file's mode (new files 0600).
	PublishMode os.FileMode
	// siblingLock replaces the document-locks lock with a writer's own
	// lock file beside the document (WithSiblingLock).
	siblingLock string
}

// WithSiblingLock serializes with a native writer that locks a sibling file
// instead of document-locks (Digest's .digest.toml.lock): the lock is that
// file (0600, flock), and the destination bytes are checked again before
// the rename, as that writer does. Staging, publication and cleanup stay
// this package's.
func (d *Document) WithSiblingLock(name string) (*Document, error) {
	if name == "" || name != filepath.Base(name) || name == "." || name == ".." {
		return nil, &Error{Path: d.destination, Reason: "sibling lock must be a file name"}
	}
	copied := *d
	copied.siblingLock = name
	return &copied, nil
}

// New admits absolute paths, a byte bound and the exact retry text.
func New(stateRoot, destination string, limit int64, retry string) (*Document, error) {
	name := filepath.Base(destination)
	if !filepath.IsAbs(stateRoot) || !filepath.IsAbs(destination) || name == "/" || name == "." || limit <= 0 || retry == "" {
		return nil, &Error{Path: destination, Reason: "document needs absolute state and destination paths, a byte bound and exact retry"}
	}
	if strings.HasPrefix(name, ".") && len(name) >= len(stagingSuffix) && strings.EqualFold(name[len(name)-len(stagingSuffix):], stagingSuffix) {
		return nil, &Error{Path: destination, Reason: "destination name is reserved for document staging"}
	}
	return &Document{stateRoot: stateRoot, destination: destination, limit: limit, retry: retry}, nil
}

func (d *Document) staging() string { return "." + filepath.Base(d.destination) + stagingSuffix }

// Read returns the current bytes, or nil when the document does not exist.
func (d *Document) Read() ([]byte, error) {
	parent, err := os.Open(filepath.Dir(d.destination))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, ioError(d.destination, "read document", err)
	}
	defer parent.Close()
	current, _, err := d.current(parent, d.destination, false)
	return current, err
}

// locked runs work with the directory open and the document lock held.
func (d *Document) locked(ctx context.Context, work func(dir *os.Root, parent *os.File, destination string) error) error {
	resolved, err := filepath.EvalSymlinks(filepath.Dir(d.destination))
	if err != nil {
		return ioError(filepath.Dir(d.destination), "resolve document parent", err)
	}
	destination := filepath.Join(resolved, filepath.Base(d.destination))
	dir, err := os.OpenRoot(resolved)
	if err != nil {
		return ioError(resolved, "open document directory", err)
	}
	defer dir.Close()
	parent, err := dir.Open(".")
	if err != nil {
		return ioError(resolved, "open document directory", err)
	}
	defer parent.Close()
	info, err := sys.FingerprintFile(parent)
	if err != nil {
		return ioError(resolved, "admit document directory", err)
	}
	if info.Mode&0170000 != 0040000 || info.UID != uint32(os.Geteuid()) || info.Mode&022 != 0 {
		return unsafe(resolved, "document parent must be owned and not writable by other users")
	}
	var lock *os.File
	if d.siblingLock != "" {
		lock, err = openSiblingLock(parent, filepath.Join(resolved, d.siblingLock), d.siblingLock)
	} else {
		lock, err = d.openLock(fmt.Sprintf("%016x-%016x.lock", info.Device, info.Inode))
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := d.lock(ctx, lock, destination); err != nil {
		return err
	}
	return work(dir, parent, destination)
}

func (d *Document) openLock(filename string) (*os.File, error) {
	if err := os.MkdirAll(d.stateRoot, 0700); err != nil {
		return nil, ioError(d.stateRoot, "open document locks", err)
	}
	root, err := os.Open(d.stateRoot)
	if err != nil {
		return nil, ioError(d.stateRoot, "open document locks", err)
	}
	defer root.Close()
	locks := filepath.Join(d.stateRoot, locksDirectory)
	if err := os.Mkdir(locks, 0700); err == nil {
		if err := root.Sync(); err != nil {
			return nil, ioError(d.stateRoot, "open document locks", err)
		}
	} else if !errors.Is(err, fs.ErrExist) {
		return nil, ioError(locks, "open document locks", err)
	}
	lockDir, err := sys.OpenEntryNoFollow(root, locksDirectory, os.O_RDONLY, 0)
	if err != nil {
		return nil, ioError(locks, "open document locks", err)
	}
	defer lockDir.Close()
	info, err := sys.FingerprintFile(lockDir)
	if err != nil {
		return nil, ioError(locks, "open document locks", err)
	}
	if info.UID != uint32(os.Geteuid()) || info.Mode&0170777 != 0040700 {
		return nil, unsafe(locks, "document lock directory must be owned and private")
	}
	path := filepath.Join(locks, filename)
	lock, err := sys.OpenEntryNoFollow(lockDir, filename, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, ioError(path, "open lock", err)
	}
	lockInfo, err := sys.FingerprintFile(lock)
	if err != nil || lockInfo.UID != uint32(os.Geteuid()) || lockInfo.Mode&0170777 != 0100600 {
		lock.Close()
		return nil, unsafe(path, "document lock must be an owned private regular file")
	}
	return lock, nil
}

func openSiblingLock(parent *os.File, path, name string) (*os.File, error) {
	lock, err := sys.OpenEntryNoFollow(parent, name, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, ioError(path, "open lock", err)
	}
	info, err := sys.FingerprintFile(lock)
	if err != nil || info.UID != uint32(os.Geteuid()) || info.Mode&0170000 != 0100000 {
		lock.Close()
		return nil, unsafe(path, "document lock must be an owned regular file")
	}
	return lock, nil
}

func (d *Document) lock(ctx context.Context, lock *os.File, destination string) error {
	ctx, cancel := context.WithTimeout(ctx, WriteWait)
	defer cancel()
	for {
		acquired, err := sys.TryLockExclusive(lock)
		if err != nil {
			return ioError(destination, "lock state", err)
		}
		if acquired {
			return nil
		}
		timer := time.NewTimer(10 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return &Error{Path: destination, Operation: "acquire write lock", Retry: d.retry, Err: ctx.Err(), Timeout: true}
		case <-timer.C:
		}
	}
}

// current reads the admitted document and its permission bits.
func (d *Document) current(parent *os.File, path string, writing bool) ([]byte, os.FileMode, error) {
	file, err := sys.OpenEntryNoFollow(parent, filepath.Base(path), os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, ioError(path, "read document", err)
	}
	defer file.Close()
	info, err := sys.FingerprintFile(file)
	if err != nil {
		return nil, 0, ioError(path, "admit document", err)
	}
	if info.Mode&0170000 != 0100000 || info.UID != uint32(os.Geteuid()) || info.Mode&022 != 0 {
		return nil, 0, unsafe(path, "document must be an owned regular file not writable by other users")
	}
	if writing && info.Mode&0200 == 0 {
		return nil, 0, unsafe(path, "document owner has no write permission")
	}
	if d.Admit != nil {
		if err := d.Admit(file); err != nil {
			return nil, 0, err
		}
	}
	body, err := io.ReadAll(io.LimitReader(file, d.limit+1))
	if err != nil {
		return nil, 0, ioError(path, "read document", err)
	}
	if int64(len(body)) > d.limit {
		return nil, 0, &Error{Path: path, Reason: "document exceeds its byte bound"}
	}
	if body == nil {
		body = []byte{}
	}
	return body, os.FileMode(info.Mode & 07777), nil
}

func cleanupReserved(dir *os.Root, parent *os.File, name, path string) error {
	file, err := sys.OpenEntryNoFollow(parent, name, os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		// A symlink or other non-file refuses O_NOFOLLOW opens.
		if _, statErr := dir.Lstat(name); statErr == nil {
			return unsafe(path, "reserved document staging is not an owned regular file")
		}
		return ioError(path, "admit reserved staging", err)
	}
	info, err := sys.FingerprintFile(file)
	file.Close()
	if err != nil {
		return ioError(path, "admit reserved staging", err)
	}
	if info.UID != uint32(os.Geteuid()) || info.Mode&0170000 != 0100000 {
		return unsafe(path, "reserved document staging is not an owned regular file")
	}
	if err := dir.Remove(name); err != nil {
		return ioError(path, "recover reserved document staging", err)
	}
	return nil
}

// Recover removes an interrupted publication's staging file.
func (d *Document) Recover(ctx context.Context) error {
	return d.locked(ctx, func(dir *os.Root, parent *os.File, destination string) error {
		if err := cleanupReserved(dir, parent, d.staging(), filepath.Join(filepath.Dir(destination), d.staging())); err != nil {
			return err
		}
		if err := parent.Sync(); err != nil {
			return ioError(destination, "sync recovered document directory", err)
		}
		return nil
	})
}

// Update replaces the document with change(current) under the lock; current
// is nil when the document does not exist. Equal bytes publish nothing.
func (d *Document) Update(ctx context.Context, change func(current []byte) ([]byte, error)) error {
	return d.locked(ctx, func(dir *os.Root, parent *os.File, destination string) error {
		name := d.staging()
		stagingPath := filepath.Join(filepath.Dir(destination), name)
		if err := cleanupReserved(dir, parent, name, stagingPath); err != nil {
			return err
		}
		current, mode, err := d.current(parent, destination, true)
		if err != nil {
			return err
		}
		next, err := change(current)
		if err != nil {
			return err
		}
		if int64(len(next)) > d.limit {
			return &Error{Path: destination, Reason: "updated document exceeds its byte bound"}
		}
		if current != nil && bytes.Equal(current, next) {
			if err := parent.Sync(); err != nil {
				return ioError(destination, "sync document directory", err)
			}
			return nil
		}
		return d.publish(dir, parent, name, stagingPath, destination, next, mode, current)
	})
}

func (d *Document) publish(dir *os.Root, parent *os.File, name, stagingPath, destination string, body []byte, mode os.FileMode, original []byte) (result error) {
	stage, err := dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return ioError(stagingPath, "create document staging", err)
	}
	defer stage.Close()
	created, err := stage.Stat()
	if err != nil {
		return ioError(stagingPath, "admit document staging", err)
	}
	defer func() {
		current, err := dir.Lstat(name)
		var cleanup error
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			cleanup = err
		case os.SameFile(created, current):
			cleanup = dir.Remove(name)
		default:
			cleanup = errors.New("reserved document staging changed during publication")
		}
		if cleanup == nil {
			return
		}
		var primary *Error
		if result != nil && errors.As(result, &primary) {
			primary.Cleanup = cleanup
		} else if result == nil {
			result = ioError(destination, "remove document staging", cleanup)
		}
	}()
	if _, err := stage.Write(body); err != nil {
		return ioError(destination, "write document staging", err)
	}
	if d.PublishMode != 0 {
		mode = d.PublishMode
	}
	if mode != 0 {
		if err := stage.Chmod(mode); err != nil {
			return ioError(destination, "preserve document permissions", err)
		}
	}
	if err := stage.Sync(); err != nil {
		return ioError(destination, "sync document staging", err)
	}
	if d.siblingLock != "" {
		now, _, err := d.current(parent, destination, true)
		if err != nil {
			return err
		}
		if (now == nil) != (original == nil) || !bytes.Equal(now, original) {
			return &Error{Path: destination, Reason: "document changed during the edit; retry"}
		}
	}
	if err := dir.Rename(name, filepath.Base(destination)); err != nil {
		return ioError(destination, "publish document", err)
	}
	if err := parent.Sync(); err != nil {
		return &Error{Path: destination, Operation: "sync published document directory", Retry: d.retry, Err: err, Uncertain: true}
	}
	return nil
}
