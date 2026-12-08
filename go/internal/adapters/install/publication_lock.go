package install

import (
	"errors"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// takePublicationLock is native file_lock.rs exclusive's flock step
// (:24-29) for every lock this package takes.
func takePublicationLock(lock *os.File) error {
	held, err := sys.TryLockExclusive(lock)
	if err != nil {
		return errors.New("Cannot acquire publication lock; another installer may be running: " + sys.FlockErrorText(err))
	}
	if !held {
		return errors.New(publicationLockHeld())
	}
	return nil
}
