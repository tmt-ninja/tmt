//go:build darwin || linux

package pty

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// ErrMemberOccupied means a live supervisor holds this member lock.
var ErrMemberOccupied = errors.New("a supervisor already owns this terminal")

// memberSocket owns an exact socket and its per-member flock for the whole
// supervisor lifetime, including after the terminal program has exited.
type memberSocket struct {
	dir        *os.Root
	lock       *os.File
	listener   *net.UnixListener
	socketName string
	lockName   string
	// scriptName is a terminal's pending multi-line script (native
	// pty/mod.rs script_path, #7254); normally the shell removes it.
	scriptName string
	socketInfo fs.FileInfo
	lockInfo   fs.FileInfo
}

func openMemberSocket(root home.Root, id string) (_ *memberSocket, err error) {
	name := id + ".sock"
	path := filepath.Join(root.Dir, "pty", name)
	if !filepath.IsAbs(root.Dir) || !validMember(id) || len(path) > 100 {
		return nil, os.ErrInvalid
	}
	if err := os.MkdirAll(root.Dir, 0700); err != nil {
		return nil, err
	}
	dir, err := openMemberDirectory(root)
	if err != nil {
		return nil, err
	}
	member := &memberSocket{dir: dir, socketName: name, lockName: id + ".lock", scriptName: id + ".script"}
	defer func() {
		if err != nil {
			err = errors.Join(err, member.close())
		}
	}()
	handle, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	member.lock, err = sys.OpenEntryNoFollow(handle, member.lockName, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	lock, err := member.lock.Stat()
	if err != nil || !privateMemberEntry(lock, 0) {
		return nil, errors.Join(ErrTerminalUnverified, err)
	}
	locked, err := sys.TryLockExclusive(member.lock)
	if err != nil {
		return nil, err
	}
	if !locked {
		return nil, ErrMemberOccupied
	}
	current, err := dir.Lstat(member.lockName)
	if err != nil || !os.SameFile(lock, current) {
		return nil, errors.Join(ErrTerminalUnverified, err)
	}
	member.lockInfo = lock
	// Holding the exact lock, a private old socket is the dead owner's
	// leftover. An unexpected entry is evidence to retain, never unlink.
	old, err := dir.Lstat(member.socketName)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	case !privateMemberEntry(old, os.ModeSocket):
		return nil, ErrTerminalUnverified
	default:
		if err := removeMemberEntry(dir, member.socketName, old); err != nil {
			return nil, err
		}
	}
	member.listener, err = net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	member.listener.SetUnlinkOnClose(false)
	socket, err := dir.Lstat(member.socketName)
	if err != nil || socket.Mode().Type() != os.ModeSocket || !sys.FileOwnedByEffectiveUser(socket) {
		return nil, errors.Join(ErrTerminalUnverified, err)
	}
	member.socketInfo = socket
	if err := dir.Chmod(member.socketName, 0600); err != nil {
		return nil, err
	}
	return member, nil
}

func openMemberDirectory(root home.Root) (*os.Root, error) {
	base, err := os.OpenRoot(root.Dir)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	if err := base.Mkdir("pty", 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	info, err := base.Lstat("pty")
	if err != nil || !privateMemberEntry(info, os.ModeDir) {
		return nil, errors.Join(ErrTerminalUnverified, err)
	}
	dir, err := base.OpenRoot("pty")
	if err != nil {
		return nil, err
	}
	current, err := dir.Lstat(".")
	if err != nil || !os.SameFile(info, current) {
		dir.Close()
		return nil, errors.Join(ErrTerminalUnverified, err)
	}
	return dir, nil
}

func privateMemberEntry(info fs.FileInfo, kind fs.FileMode) bool {
	return info.Mode().Type() == kind && info.Mode().Perm()&0077 == 0 && sys.FileOwnedByEffectiveUser(info)
}

func removeMemberEntry(dir *os.Root, name string, expected fs.FileInfo) error {
	if expected == nil {
		return nil
	}
	current, err := dir.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !os.SameFile(expected, current) {
		return ErrTerminalUnverified
	}
	return dir.Remove(name)
}

func (s *memberSocket) close() error {
	var listenerErr, lockErr error
	if s.listener != nil {
		listenerErr = s.listener.Close()
		if errors.Is(listenerErr, net.ErrClosed) {
			listenerErr = nil
		}
	}
	if s.scriptName != "" {
		_ = s.dir.Remove(s.scriptName)
	}
	socketErr := removeMemberEntry(s.dir, s.socketName, s.socketInfo)
	lockPathErr := removeMemberEntry(s.dir, s.lockName, s.lockInfo)
	if s.lock != nil {
		lockErr = s.lock.Close()
	}
	return errors.Join(listenerErr, socketErr, lockPathErr, lockErr, s.dir.Close())
}
