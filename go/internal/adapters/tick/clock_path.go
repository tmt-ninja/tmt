package tick

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	json "encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	clockPathFolder = "clock-path"
	clockPathMax    = 32 << 10
	// clockPathLimit leaves room for the JSON escapes of a long PATH.
	clockPathLimit = 6*2*clockPathMax + 1024
)

// ErrClockPath is a PATH record that cannot be trusted. The clock then uses the
// system folders.
var ErrClockPath = errors.New("the record is not a private file of yours")

// clockPath is the PATH of the terminal where a person last started the clock
// of one data folder. It describes the user's machine and not the data, so it
// lives in the user's state folder.
type clockPath struct {
	SchemaVersion uint8  `json:"schemaVersion"`
	Root          string `json:"root"`
	Path          string `json:"path"`
}

// clockPathFile names the record of one data folder.
func clockPathFile(root home.Root) (file, real string, err error) {
	if real, err = home.RealPath(root.Dir); err != nil {
		return "", "", err
	}
	userHome, err := invoke.HomeDir()
	if err != nil {
		return "", "", err
	}
	state := home.StateDir(invoke.Getenv, userHome)
	if !filepath.IsAbs(state) {
		return "", "", errors.New("the state folder needs an absolute path")
	}
	inside, err := home.Contains(real, state)
	if err != nil {
		return "", "", err
	}
	if inside {
		return "", "", errors.New("the state folder lies in the data folder")
	}
	sum := sha256.Sum256([]byte(real))
	return filepath.Join(state, clockPathFolder, hex.EncodeToString(sum[:16])+".json"), real, nil
}

func openClockPaths(file string) (*directory, error) {
	folder := filepath.Dir(file)
	info, err := os.Lstat(folder)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || !private(info) {
		return nil, ErrClockPath
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, err
	}
	dir, err := root.Open(".")
	if err != nil {
		root.Close()
		return nil, err
	}
	opened, err := dir.Stat()
	if err != nil || !os.SameFile(info, opened) || !sys.FileOwnedByEffectiveUser(opened) {
		dir.Close()
		root.Close()
		return nil, errors.Join(ErrClockPath, err)
	}
	return &directory{root: root, file: dir}, nil
}

// ReadClockPath returns the recorded PATH, or none when nothing is recorded.
func ReadClockPath(root home.Root) (string, error) {
	file, real, err := clockPathFile(root)
	if err != nil {
		return "", err
	}
	dir, err := openClockPaths(file)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer dir.close()
	open, err := dir.open(filepath.Base(file), os.O_RDONLY)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", ErrClockPath
	}
	defer open.Close()
	body, err := io.ReadAll(io.LimitReader(open, clockPathLimit+1))
	if err != nil {
		return "", err
	}
	var record clockPath
	if len(body) > clockPathLimit || json.Unmarshal(body, &record) != nil || record.SchemaVersion != 1 ||
		record.Root != real || record.Path == "" || !safeText(record.Path, clockPathMax) {
		return "", ErrClockPath
	}
	return record.Path, nil
}

// RecordClockPath keeps the PATH of a person's own terminal for the clock.
func RecordClockPath(root home.Root, path string) error {
	if path == "" || !safeText(path, clockPathMax) {
		return errors.New("the PATH is empty, too long or has control characters")
	}
	file, real, err := clockPathFile(root)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return err
	}
	dir, err := openClockPaths(file)
	if err != nil {
		return err
	}
	defer dir.close()
	body, err := json.Marshal(clockPath{SchemaVersion: 1, Root: real, Path: path})
	if err != nil {
		return err
	}
	return dir.replace(filepath.Base(file), "."+rand.Text(), body)
}
