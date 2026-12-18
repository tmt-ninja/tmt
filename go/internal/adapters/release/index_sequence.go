package release

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// indexSequences keeps the last accepted sequence of each signed channel
// pointer under the tmt home, so a replayed older pointer that still carries
// a valid signature is refused (#8009). An empty dir keeps no state.
type indexSequences struct{ dir string }

func (s indexSequences) path(product string, channel NativeChannel) string {
	return filepath.Join(s.dir, "release-index", product+"."+string(channel)+".sequence")
}

// last returns the stored sequence, or 0 before any signed pointer was
// accepted.
func (s indexSequences) last(product string, channel NativeChannel) (uint64, error) {
	if s.dir == "" {
		return 0, nil
	}
	path := s.path(product, channel)
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("Could not read the stored release-index sequence: %w. Make %s readable, then retry", err, path)
	}
	sequence, ok := nativeVersionNumber(strings.TrimSuffix(string(raw), "\n"))
	if !ok || sequence == 0 {
		return 0, fmt.Errorf("The stored release-index sequence in %s is damaged. Delete that file, then retry: the next verified release records it again", path)
	}
	return sequence, nil
}

// accept records sequence once the whole chain it introduced verified. A
// lower or equal value leaves the stored one.
func (s indexSequences) accept(product string, channel NativeChannel, sequence uint64) error {
	if s.dir == "" {
		return nil
	}
	if last, err := s.last(product, channel); err != nil || sequence <= last {
		return err
	}
	path := s.path(product, channel)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".sequence-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(strconv.FormatUint(sequence, 10) + "\n")
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
