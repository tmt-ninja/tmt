package sys

import (
	"errors"
	"os"
)

// CloneFileAt is unsupported here; callers copy the bytes instead.
func CloneFileAt(_ *os.File, _ string, _ *os.File, _ string) error { return errors.ErrUnsupported }
