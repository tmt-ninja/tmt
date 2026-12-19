package pagestore

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// KeyFileEnv names the key file where a deployment hands it in.
const KeyFileEnv = "TMT_COLAB_KEY_FILE"

// KeyError says why the store cannot use its key. It names the file and never
// its contents.
type KeyError struct {
	Path, Reason string
	Err          error
}

func (e *KeyError) Error() string {
	return fmt.Sprintf("The key of the Colab page store (%s) %s.", e.Path, e.Reason)
}
func (e *KeyError) Unwrap() error { return e.Err }

// KeyFile is where a store's key lives. A Given one is managed by whoever runs
// the container: it is read and never made, replaced or removed.
type KeyFile struct {
	Path  string
	Given bool
}

// FindKeyFile names the key file of the space kept under root. It lies outside
// the data folder, so a copy of that folder cannot be read. Any other root
// than the user's own has its keys beside it, so a test cannot reach the real one.
func FindKeyFile(root, space string, env func(string) string, userHome string) (KeyFile, error) {
	config, state := filepath.Join(userHome, ".config"), filepath.Join(userHome, ".local", "state")
	if v := env("XDG_CONFIG_HOME"); v != "" {
		config = v
	}
	if v := env("XDG_STATE_HOME"); v != "" {
		state = v
	}
	key := KeyFile{Path: env(KeyFileEnv)}
	outside := root
	switch {
	case key.Path != "":
		key.Given = true
		// A container keeps the data folder in a folder of its volume.
		if volume := filepath.Dir(root); volume != filepath.Dir(volume) {
			outside = volume
		}
	case filepath.Clean(root) == filepath.Join(config, "tmt"):
		key.Path = filepath.Join(state, "tmt", "colab-keys", space+".key")
	default:
		key.Path = filepath.Join(filepath.Clean(root)+".keys", space+".key")
	}
	if !filepath.IsAbs(key.Path) {
		return key, &KeyError{Path: key.Path, Reason: "needs an absolute path"}
	}
	inside, err := contains(outside, key.Path)
	if err != nil {
		return key, err
	}
	if inside {
		return key, &KeyError{Path: key.Path, Reason: "lies with the data it protects; it has to be outside " + outside}
	}
	return key, nil
}

// contains compares real paths, so that a link cannot lead back inside.
func contains(folder, path string) (bool, error) {
	folder, err := realPath(folder)
	if err != nil {
		return false, err
	}
	if path, err = realPath(path); err != nil {
		return false, err
	}
	relative, err := filepath.Rel(folder, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)), err
}

// realPath resolves what exists of a path and keeps the rest.
func realPath(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if parent := filepath.Dir(path); errors.Is(err, os.ErrNotExist) && parent != path {
		if resolved, err = realPath(parent); err == nil {
			resolved = filepath.Join(resolved, filepath.Base(path))
		}
	}
	return resolved, err
}

const nextKey = ".next"

// folder opens the key's folder. It belongs to this user alone, except where
// the key is handed in.
func (k KeyFile) folder() (*os.File, error) {
	dir, err := os.Open(filepath.Dir(k.Path))
	if err != nil {
		return nil, err
	}
	info, err := dir.Stat()
	if err == nil && !k.Given && !(info.IsDir() && info.Mode().Perm() == 0o700 && sys.FileOwnedByEffectiveUser(info)) {
		err = &KeyError{Path: k.Path, Reason: "is in a folder that other users can open; it must be yours with mode 0700"}
	}
	if err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil
}

func (k KeyFile) read(suffix string) (key [32]byte, err error) {
	dir, err := k.folder()
	if err != nil {
		return key, err
	}
	defer dir.Close()
	file, err := sys.OpenEntryNoFollow(dir, filepath.Base(k.Path)+suffix, os.O_RDONLY, 0)
	if err != nil {
		return key, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return key, err
	}
	// A container's secret belongs to root, and everyone in there can read it.
	if k.Given && !(info.Mode().IsRegular() && info.Mode().Perm()&0o022 == 0) {
		return key, &KeyError{Path: k.Path, Reason: "must be a regular file that only its owner can write"}
	}
	if !k.Given && !privateFile(info) {
		return key, &KeyError{Path: k.Path, Reason: "must be a regular file of yours with mode 0600"}
	}
	var raw [len(key) + 1]byte
	defer clear(raw[:])
	if n, err := io.ReadFull(file, raw[:]); n != len(key) || !errors.Is(err, io.ErrUnexpectedEOF) {
		return key, &KeyError{Path: k.Path, Reason: "does not hold 32 bytes", Err: err}
	}
	return [32]byte(raw[:len(key)]), nil
}

// Prepare makes sure that there is a key, before a store is turned on. made
// says whether the space has a store already: then its key is never replaced.
func (k KeyFile) Prepare(made bool) error {
	_, err := k.read("")
	if errors.Is(err, os.ErrNotExist) && !k.Given && !made {
		return k.write("", newKey())
	}
	if errors.Is(err, os.ErrNotExist) {
		return &KeyError{Path: k.Path, Reason: "is missing", Err: err}
	}
	return err
}

// write makes a new key file. It is on the disk when write returns, and an
// existing file is never replaced.
func (k KeyFile) write(suffix string, key [32]byte) error {
	if err := os.MkdirAll(filepath.Dir(k.Path), 0o700); err != nil {
		return err
	}
	dir, err := k.folder()
	if err != nil {
		return err
	}
	defer dir.Close()
	name := filepath.Base(k.Path) + suffix
	if err = sys.UnlinkEntry(dir, name+".part", false); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := sys.OpenEntryNoFollow(dir, name+".part", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err = file.Write(key[:]); err == nil {
		err = file.Sync()
	}
	if err == nil {
		err = os.Link(filepath.Join(filepath.Dir(k.Path), name+".part"), filepath.Join(filepath.Dir(k.Path), name))
	}
	if err = errors.Join(err, sys.UnlinkEntry(dir, name+".part", false), dir.Sync()); err != nil {
		return err
	}
	parent, err := os.Open(filepath.Dir(filepath.Dir(k.Path)))
	if err != nil {
		return err
	}
	return errors.Join(parent.Sync(), parent.Close())
}

// adopt makes the prepared next key the key.
func (k KeyFile) adopt() error {
	if err := os.Rename(k.Path+nextKey, k.Path); err != nil {
		return err
	}
	dir, err := k.folder()
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func newKey() (key [32]byte) {
	rand.Read(key[:]) // never fails
	return key
}

func privateFile(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm() == 0o600 && sys.FileOwnedByEffectiveUser(info)
}
