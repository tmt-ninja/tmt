package workspace

import (
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const waitingStartLimit = 1024

// WaitingStart is the mark of a start whose agent does not run yet. Such a start
// may not be in the store, because it waits for the store. So a person who takes
// the member out meanwhile removes the mark, and the start gives up.
type WaitingStart struct{ path string }

// MarkWaitingStart marks a start of the member with this name or ID. The caller
// removes the mark with Done.
func MarkWaitingStart(root home.Root, selector string) (WaitingStart, error) {
	directory := waitingStarts(root)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return WaitingStart{}, err
	}
	file, err := os.CreateTemp(directory, "start-*")
	if err != nil {
		return WaitingStart{}, err
	}
	mark := WaitingStart{file.Name()}
	_, err = file.WriteString(core.NormalizeName(selector))
	if closed := file.Close(); err == nil {
		err = closed
	}
	if err != nil {
		mark.Done()
		return WaitingStart{}, err
	}
	return mark, nil
}

// Wanted says that nobody has taken the member out since the mark was made.
func (s WaitingStart) Wanted() bool {
	_, err := os.Lstat(s.path)
	return !os.IsNotExist(err)
}

func (s WaitingStart) Done() { _ = os.Remove(s.path) }

// CallOffStarts makes every waiting start of this member give up.
func CallOffStarts(root home.Root, id core.IdentityID, name core.Name) error {
	directory, err := os.Open(waitingStarts(root))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer directory.Close()
	names, err := directory.Readdirnames(waitingStartLimit)
	if err != nil && len(names) == 0 {
		return nil
	}
	for _, mark := range names {
		path := filepath.Join(directory.Name(), mark)
		selector, err := os.ReadFile(path)
		if err != nil || string(selector) != string(id) && string(selector) != core.NormalizeName(string(name)) {
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func waitingStarts(root home.Root) string { return filepath.Join(root.Dir, "starting") }
