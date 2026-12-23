package tick

import (
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/userstate"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const (
	clockPathName = "path"
	clockPathMax  = 32 << 10
)

// clockPath is the PATH of the terminal where a person last started the clock
// of one data folder.
type clockPath struct {
	Path string `json:"path"`
}

// ReadClockPath returns the recorded PATH, or none when nothing is recorded.
func ReadClockPath(root home.Root) (string, error) {
	var record clockPath
	found, err := userstate.Read(root, clockPathName, &record)
	if err != nil || !found {
		return "", err
	}
	if record.Path == "" || !safeText(record.Path, clockPathMax) {
		return "", userstate.ErrRecord
	}
	return record.Path, nil
}

// RecordClockPath keeps the PATH of a person's own terminal for the clock.
func RecordClockPath(root home.Root, path string) error {
	if path == "" || !safeText(path, clockPathMax) {
		return errors.New("the PATH is empty, too long or has control characters")
	}
	return userstate.Write(root, clockPathName, clockPath{path})
}
