package tick

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

const (
	backgroundCheck = time.Second
	// backgroundGrace is how long work in progress may go on after a stop.
	backgroundGrace = 15 * time.Second
	// backgroundIdle is how long a clock stays without work to do.
	backgroundIdle = 10 * time.Minute
)

var (
	errClockHost = errors.New("The background clock may not connect to a terminal host that members use.")
	errClockTmux = errors.New("The background clock did not start, because it did not find tmux. In your own terminal, run: " + flavor.Binary + " service start. It then uses the PATH of that terminal.")
	// errClockDeclined ends a background clock that a person's stop overtook.
	errClockDeclined = errors.New("The background clock was stopped before it started.")
)

// probeClock proves what a clock needs before it may keep the lease. A host
// that is gone is not a failure: its members are offline. A refused permission
// means that this process runs in a sandbox and would fail every wake.
func probeClock(ctx context.Context, store *storage.Storage) error {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	servers, err := store.ClockProbe(ctx)
	if err != nil {
		return errors.Join(errClockStorage, err)
	}
	for _, server := range servers {
		conn, err := (&net.Dialer{}).DialContext(ctx, "unix", server.Socket)
		if errors.Is(err, fs.ErrPermission) {
			return errClockHost
		}
		if err != nil {
			continue
		}
		_ = conn.Close()
		if _, found := invoke.FindExecutable("tmux", os.Getenv("PATH")); server.Host == "tmux" && !found {
			return errClockTmux
		}
	}
	return nil
}

// backgroundWatch decides when a background clock ends: a stop, a request to
// end, a lost record, home or installation, or no work for a while.
type backgroundWatch struct {
	root  home.Root
	token string
	// executable is this clock's own program; an uninstall removes it.
	executable string
	needed     func(context.Context) (bool, error)
	grace      time.Duration
	idle       time.Duration
	// end asks the clock to begin no more work. It may still be taken back.
	end atomic.Bool
	// idled is set when the clock ends because it has no work.
	idled atomic.Bool
	// stop ends the watch and waits for it.
	stop func()
}

// beginBackground runs the self-test, makes this the background clock and
// watches for its end. The returned context ends with the watch's grace.
func beginBackground(ctx context.Context, root home.Root, store *storage.Storage, token, executable string) (context.Context, *backgroundWatch, error) {
	if err := probeClock(ctx, store); err != nil {
		return nil, nil, err
	}
	adopted, err := adoptService(root, token)
	if err != nil {
		return nil, nil, err
	}
	if !adopted {
		return nil, nil, errClockDeclined
	}
	watched, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	watch := &backgroundWatch{root: root, token: token, executable: executable, grace: backgroundGrace, idle: backgroundIdle,
		stop: func() { cancel(); <-done },
		needed: func(ctx context.Context) (bool, error) {
			need, err := ReadServiceNeed(ctx, root, store)
			return need.Scheduled, err
		}}
	go func() {
		defer close(done)
		watch.run(watched, cancel, backgroundCheck)
	}()
	return watched, watch, nil
}

// unneeded reports whether the clock ends for lack of work and still has none.
// The watch looks only once a minute, so work can have come since.
func (w *backgroundWatch) unneeded() bool {
	if !w.idled.Load() {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	needed, err := w.needed(ctx)
	return err == nil && !needed
}

// asked reads the record. A record without this clock's token belongs to a
// removed or replaced home; a damaged one could hide a stop.
func (w *backgroundWatch) asked() bool {
	if w.removed() {
		return true
	}
	record, err := ReadService(w.root)
	if err != nil {
		return errors.Is(err, ErrServiceRecord)
	}
	return record.Background != w.token || record.asksToEnd(w.token)
}

// decide makes the end final, or reports that a start took the stop back. Both
// change the record under its lock, so a start knows whether the clock stays.
func (w *backgroundWatch) decide() bool {
	if _, gone := os.Stat(filepath.Join(w.root.Dir, dirName)); gone != nil {
		return true // do not bring a removed home back
	}
	stays := false
	_, err := ChangeService(w.root, func(r *ServiceRecord) bool {
		if r.Background != w.token {
			return false
		}
		if stays = !w.idled.Load() && !r.asksToEnd(w.token) && !w.removed(); stays || r.EndToken == w.token {
			return false
		}
		r.EndToken = w.token
		return true
	})
	if stays && err == nil {
		w.end.Store(false)
		return false
	}
	return true
}

func (w *backgroundWatch) removed() bool {
	_, err := os.Stat(w.executable)
	return errors.Is(err, fs.ErrNotExist)
}

// run sets ending until ctx ends, and calls cancel when work in progress did
// not finish within the grace. A start that comes in time takes a stop back.
func (w *backgroundWatch) run(ctx context.Context, cancel context.CancelFunc, every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	useful, checked := time.Now(), time.Now()
	var asked time.Time
	idle := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		now := time.Now()
		if now.Sub(checked) >= min(time.Minute, w.idle) {
			checked = now
			if needed, err := w.needed(ctx); err != nil || needed {
				useful = now
			}
			idle = now.Sub(useful) >= w.idle
		}
		if end := idle || w.asked(); !end {
			asked = time.Time{}
		} else if asked.IsZero() {
			asked = now
		}
		w.idled.Store(idle)
		w.end.Store(!asked.IsZero())
		if !asked.IsZero() && now.Sub(asked) >= w.grace && w.decide() {
			cancel()
			return
		}
	}
}

// backgroundFault is the record of a background clock's error, or nil when the
// error is not a failure: another clock runs, or a stop came first.
func backgroundFault(err error, now uint64) *ServiceFault {
	var busy *BusyError
	if err == nil || errors.As(err, &busy) || errors.Is(err, errClockDeclined) {
		return nil
	}
	code, message, _ := Failure(err)
	var hung *hungError
	if errors.As(err, &hung) {
		code, message = "SERVICE_CLOCK_HUNG", hung.Error()
	}
	for _, host := range []error{errClockHost, errClockTmux} {
		if errors.Is(err, host) {
			code, message = "TICK_HOST_UNREACHABLE", host.Error()
		}
	}
	return &ServiceFault{Code: code, Message: safeFault(message), AtMs: now}
}

func safeFault(message string) string {
	if safeText(message, serviceTextMax) {
		return message
	}
	return "The background clock failed."
}
