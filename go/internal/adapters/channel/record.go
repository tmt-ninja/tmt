//go:build darwin || linux

package channel

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	recordLimit = 4096
	lockName    = ".lock"
	lockWait    = 2 * time.Second
	lockPoll    = 10 * time.Millisecond
)

var errNoChannelDirectory = errors.New("channel directory has not been created")

type processRecord struct {
	PID   uint64 `json:"pid"`
	Start string `json:"start"`
}

type paneRecord struct {
	Host            string `json:"host"`
	ServerID        string `json:"serverId"`
	SocketPath      string `json:"socketPath"`
	ServerPID       uint64 `json:"serverPid"`
	ServerStartTime string `json:"serverStartTime"`
	PaneID          string `json:"paneId"`
	PanePID         uint64 `json:"panePid"`
}

type claudeRecord struct {
	Version     uint8          `json:"version"`
	BindingID   string         `json:"bindingId"`
	IdentityID  string         `json:"identityId,omitempty"`
	Generation  string         `json:"generation"`
	LaunchOwner processRecord  `json:"launchOwner"`
	Pane        *paneRecord    `json:"pane,omitempty"`
	Foreground  *processRecord `json:"foreground,omitempty"`
	Claude      *processRecord `json:"claude"`
}

type channelDir struct {
	root *os.Root
	file *os.File
}

func openChannelDir(root home.Root, create bool) (*channelDir, error) {
	return openChannelDirWithMode(root, create, 0077)
}

// nativeParentMode is the permission bits the channels directory may not
// carry for a caller that accepts the directory as native makes it: native
// record.rs creates it with the caller's umask, so in the native-compatible
// build it may be readable and searchable by other users, never writable.
// Elsewhere it is owner-only.
func nativeParentMode() fs.FileMode {
	if flavor.NativeCompatible {
		return 0022
	}
	return 0077
}

// openChannelDirForRead opens the existing channels directory for a reader
// of Claude's records. Native's readers ask nothing of the directory's mode
// (claude/channel.rs read_record :1094-1116 opens the record by path,
// pane_enrolled :734-760 lists the directory); only enrollment needs it
// private. The owner, real-directory and same-inode checks are the same as
// for every other open.
func openChannelDirForRead(root home.Root) (*channelDir, error) {
	return openChannelDirWithMode(root, false, nativeParentMode())
}

func openChannelDirWithMode(root home.Root, create bool, forbiddenMode fs.FileMode) (*channelDir, error) {
	if !filepath.IsAbs(root.Dir) {
		return nil, ErrEnrollment
	}
	base, err := os.OpenRoot(root.Dir)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	dir, err := openChannelChild(base, channelDirectory, create, forbiddenMode)
	if !create && errors.Is(err, fs.ErrNotExist) {
		return nil, errNoChannelDirectory
	}
	return dir, err
}

func openPrivateChannelChild(base *os.Root, name string, create bool) (*channelDir, error) {
	return openChannelChild(base, name, create, 0077)
}

func openChannelChild(base *os.Root, name string, create bool, forbiddenMode fs.FileMode) (*channelDir, error) {
	trusted := func(info fs.FileInfo) bool {
		mode := info.Mode().Perm()
		return info.IsDir() && mode&0700 == 0700 && mode&forbiddenMode == 0 && sys.FileOwnedByEffectiveUser(info)
	}
	if create {
		if err := base.Mkdir(name, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	info, err := base.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !trusted(info) {
		return nil, errors.New("channel directory must be an owner-only directory")
	}
	dir, err := base.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	fd, err := dir.Open(".")
	if err != nil {
		dir.Close()
		return nil, err
	}
	opened, err := fd.Stat()
	if err != nil || !os.SameFile(info, opened) || !trusted(opened) {
		fd.Close()
		dir.Close()
		return nil, errors.New("channel directory changed while opening it")
	}
	return &channelDir{root: dir, file: fd}, nil
}

func (dir *channelDir) close() {
	dir.file.Close()
	dir.root.Close()
}

func (dir *channelDir) lock(ctx context.Context) (*os.File, error) {
	return dir.lockNamed(ctx, lockName)
}

func (dir *channelDir) lockNamed(ctx context.Context, name string) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, err := sys.OpenEntryNoFollow(dir.file, name, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := privateRegular(file); err != nil {
		file.Close()
		return nil, err
	}
	wait, cancel := context.WithTimeout(ctx, lockWait)
	defer cancel()
	tick := time.NewTicker(lockPoll)
	defer tick.Stop()
	for wait.Err() == nil {
		ok, err := sys.TryLockExclusive(file)
		if err != nil {
			file.Close()
			return nil, err
		}
		if ok && wait.Err() == nil {
			return file, nil
		}
		select {
		case <-wait.Done():
		case <-tick.C:
		}
	}
	file.Close()
	return nil, wait.Err()
}

func privateRegular(file *os.File) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || !sys.FileOwnedByEffectiveUser(info) {
		return errors.New("channel entry must be a private regular file")
	}
	return nil
}

func (dir *channelDir) readClaude(bindingID string) (*claudeRecord, error) {
	data, err := dir.readPrivate(bindingID+".json", recordLimit)
	if err != nil || data == nil {
		return nil, err
	}
	return decodeClaudeRecord(data, bindingID)
}

// readClaudeForSend is native claude/channel.rs read_record (:1094-1114)
// for the send path, the pane evidence scan (:760) and the enrollment
// takeover read (acquire_lease :444-450): one no-follow open, a regular
// file, the bound. The
// record's own mode and owner are not evidence there; the channels
// directory, opened owner-only, is (directory_is_private :589-591).
// Every write, and the other readers, keep readClaude's private-file check.
func (dir *channelDir) readClaudeForSend(bindingID string) (*claudeRecord, error) {
	file, err := sys.OpenEntryNoFollow(dir.file, bindingID+".json", os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("channel entry must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(recordLimit)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > recordLimit || !utf8.Valid(data) {
		return nil, errors.New("invalid channel enrollment record")
	}
	return decodeClaudeRecord(data, bindingID)
}

func (dir *channelDir) readPrivate(name string, limit int) ([]byte, error) {
	file, err := sys.OpenEntryNoFollow(dir.file, name, os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if err := privateRegular(file); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit || !utf8.Valid(data) {
		return nil, errors.New("invalid channel enrollment record")
	}
	return data, nil
}

func decodeClaudeRecord(data []byte, bindingID string) (*claudeRecord, error) {
	object, err := strictObject(data, "version", "bindingId", "identityId", "generation", "launchOwner", "pane", "foreground", "claude")
	if err != nil {
		return nil, err
	}
	for _, key := range []string{"launchOwner", "foreground", "claude"} {
		if raw := object[key]; raw != nil && !bytes.Equal(raw, []byte("null")) {
			if _, err := strictObject(raw, "pid", "start"); err != nil {
				return nil, err
			}
		}
	}
	if pane := object["pane"]; pane != nil && !bytes.Equal(pane, []byte("null")) {
		if _, err := strictObject(pane, "host", "serverId", "socketPath", "serverPid", "serverStartTime", "paneId", "panePid"); err != nil {
			return nil, err
		}
	}
	var record claudeRecord
	if err := json.Unmarshal(data, &record); err != nil || !record.valid(bindingID) {
		return nil, errors.New("invalid channel enrollment record")
	}
	return &record, nil
}

// strictObject rejects duplicate keys and trailing JSON. Supplying names also
// rejects fields outside the named schema.
func strictObject(data []byte, names ...string) (map[string]json.RawMessage, error) {
	invalid := errors.New("invalid channel JSON object")
	d := json.NewDecoder(bytes.NewReader(data))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return nil, invalid
	}
	values := make(map[string]json.RawMessage, len(names))
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || (len(names) != 0 && !slices.Contains(names, key)) || values[key] != nil {
			return nil, invalid
		}
		var raw json.RawMessage
		if err := d.Decode(&raw); err != nil {
			return nil, invalid
		}
		values[key] = raw
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') {
		return nil, invalid
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, invalid
	}
	return values, nil
}

func (dir *channelDir) writeClaude(record claudeRecord) error {
	return dir.writePrivate(record.BindingID+".json", record, recordLimit)
}

func (dir *channelDir) writePrivate(name string, record any, limit int) error {
	raw, err := output.Marshal(record)
	if err != nil {
		return err
	}
	if len(raw) > limit {
		return errors.New("channel enrollment record exceeds its bound")
	}
	var nonce [16]byte
	rand.Read(nonce[:])
	pending := fmt.Sprintf(".record-%x", nonce)
	file, err := sys.OpenEntryNoFollow(dir.file, pending, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer dir.root.Remove(pending)
	_, writeErr := file.Write(raw)
	var syncErr error
	if writeErr == nil {
		syncErr = file.Sync()
	}
	if err := errors.Join(writeErr, syncErr, file.Close()); err != nil {
		return err
	}
	if err := dir.root.Rename(pending, name); err != nil {
		return err
	}
	return dir.file.Sync()
}
