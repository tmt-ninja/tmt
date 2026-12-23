package door

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

const (
	// accessInterval bounds how long a running door goes on after Remote is
	// turned off: one interval, plus the settings lock's own bound.
	accessInterval = time.Second
	// accessPatience is how long the setting may stay unavailable (busy, or a
	// passing error) before a running door ends.
	accessPatience = 10 * time.Second
)

var errNotAdmitted = errors.New("remote door was not admitted")

// Admission is the only way to a listener: every binding is one of its
// methods, and only Admit creates a usable one.
type Admission struct{ root string }

// Admit refuses while Remote is off or its setting cannot be read. It takes no
// option: no flag or environment variable passes it.
func Admit(root string) (Admission, error) {
	if err := remotestore.CheckAccess(root); err != nil {
		return Admission{}, err
	}
	return Admission{root: root}, nil
}

// Loopback reserves one listener on IPv4 loopback.
func (a Admission) Loopback(port int) (*Door, error) {
	if a.root == "" {
		return nil, errNotAdmitted
	}
	return bindLoopback(port)
}

// Network reserves the TLS or proxied listener of an explicit binding.
func (a Admission) Network(binding NetworkBinding) (*Door, error) {
	if a.root == "" {
		return nil, errNotAdmitted
	}
	return binding.bind()
}

// WhileOn runs the door under WithShutdown and reads the setting again every
// interval. When Remote is off or its file is damaged it sets stop at once, the
// same path as an ordinary stop, and returns the refusal. A setting that is
// only unavailable ends the door when that lasts for accessPatience.
func (a Admission) WhileOn(stop *atomic.Bool, run func(context.Context) error) error {
	ctx, cancel := context.WithCancel(context.Background())
	var refusal error
	var monitor sync.WaitGroup
	monitor.Go(func() {
		ticker := time.NewTicker(accessInterval)
		defer ticker.Stop()
		var unavailable time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			began := time.Now()
			err := remotestore.CheckAccess(a.root)
			if err == nil {
				unavailable = time.Time{}
				continue
			}
			var answer *remoteprotocol.Error
			if errors.As(err, &answer) && answer.Code == remotestore.AccessUnavailable {
				if unavailable.IsZero() {
					unavailable = began
				}
				if time.Since(unavailable) < accessPatience {
					continue
				}
			}
			refusal = err
			stop.Store(true)
			return
		}
	})
	err := WithShutdown(stop, run)
	cancel()
	monitor.Wait()
	if refusal != nil && (err == nil || errors.Is(err, context.Canceled)) {
		return refusal
	}
	return err
}
