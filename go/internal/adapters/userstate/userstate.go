// Package userstate keeps what TMT remembers about the user's own decisions
// for one data folder. The records lie in the user's state folder, never in
// the data folder.
package userstate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/privatedir"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

const recordLimit = 4 << 20

// ErrRecord is a record that is damaged, foreign or not private.
var ErrRecord = errors.New("the record is damaged or not a private file of yours")

var errInside = errors.New("the state folder lies in the data folder")

// record names its data folder, so that a copy counts nowhere else.
type record struct {
	SchemaVersion uint8          `json:"schemaVersion"`
	Root          string         `json:"root"`
	Value         jsontext.Value `json:"value"`
}

// place is the folder of one data folder's records.
type place struct{ parent, name, root string }

func locate(root home.Root) (place, error) {
	real, err := home.RealPath(root.Dir)
	if err != nil {
		return place{}, err
	}
	userHome, err := invoke.HomeDir()
	if err != nil {
		return place{}, err
	}
	state := home.StateDir(invoke.Getenv, userHome)
	if !filepath.IsAbs(real) || !filepath.IsAbs(state) {
		return place{}, errors.New("the data folder and the state folder need absolute paths")
	}
	inside, err := home.Contains(real, state)
	if err != nil {
		return place{}, err
	}
	if inside {
		return place{}, errInside
	}
	sum := sha256.Sum256([]byte(real))
	return place{filepath.Join(state, "clock"), hex.EncodeToString(sum[:16]), real}, nil
}

// Read fills value from the record name. It reports false when none exists.
func Read(root home.Root, name string, value any) (bool, error) {
	at, err := locate(root)
	if err != nil {
		return false, err
	}
	dir, err := privatedir.Open(at.parent, at.name, false)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, ErrRecord
	}
	defer dir.Close()
	return at.read(dir, name, value)
}

func (p place) read(dir *privatedir.Dir, name string, value any) (bool, error) {
	file, err := dir.Open(name+".json", os.O_RDONLY)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, ErrRecord
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, recordLimit+1))
	if err != nil {
		return false, err
	}
	var r record
	if len(body) > recordLimit || json.Unmarshal(body, &r) != nil || r.SchemaVersion != 1 || r.Root != p.root ||
		json.Unmarshal(r.Value, value, json.RejectUnknownMembers(true)) != nil {
		return false, ErrRecord
	}
	return true, nil
}

// Write replaces the record name.
func Write(root home.Root, name string, value any) error {
	at, err := locate(root)
	if err != nil {
		return err
	}
	dir, err := at.create()
	if err != nil {
		return err
	}
	defer dir.Close()
	return at.write(dir, name, value)
}

func (p place) create() (*privatedir.Dir, error) {
	if err := os.MkdirAll(p.parent, 0700); err != nil {
		return nil, err
	}
	dir, err := privatedir.Open(p.parent, p.name, true)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(p.parent, p.name), err)
	}
	return dir, nil
}

func (p place) write(dir *privatedir.Dir, name string, value any) error {
	raw, err := json.Marshal(value, json.Deterministic(true))
	if err != nil {
		return err
	}
	body, err := json.Marshal(record{SchemaVersion: 1, Root: p.root, Value: raw})
	if err != nil {
		return err
	}
	if len(body) > recordLimit {
		return errors.New("the record is too large")
	}
	return dir.Replace(name+".json", body)
}

// Forget deletes all records of a data folder and names what it deleted.
func Forget(root home.Root) (removed string, err error) {
	at, err := locate(root)
	if errors.Is(err, errInside) {
		return "", nil // nothing is ever recorded there
	}
	if err != nil {
		return "", err
	}
	parent, err := os.OpenRoot(at.parent)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer parent.Close()
	if _, err := parent.Lstat(at.name); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return filepath.Join(at.parent, at.name), parent.RemoveAll(at.name)
}
