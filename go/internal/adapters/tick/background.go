package tick

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/sys"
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
	errClockTmux = errors.New("The background clock did not find tmux. Start it once from your own terminal, so that it knows your PATH.")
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
		if err := findHostProgram(server); err != nil {
			return err
		}
	}
	return nil
}

// findHostProgram adds the folder of a running host's own program to PATH when
// PATH does not have it. The clock often starts without a person's PATH, and
// the server shows which program its members use.
func findHostProgram(server core.ServerEvidence) error {
	if _, found := invoke.FindExecutable(server.Host, os.Getenv("PATH")); found {
		return nil
	}
	if server.PID <= math.MaxInt32 {
		if program := sys.ProcessExecutable(int(server.PID)); filepath.Base(program) == server.Host && invoke.IsExecutable(program) {
			return os.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+filepath.Dir(program))
		}
	}
	if server.Host == "tmux" {
		return errClockTmux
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
	end        atomic.Bool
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

// asked reads the record. A record without this clock's token belongs to a
// removed or replaced home; a damaged one could hide a stop.
func (w *backgroundWatch) asked() bool {
	if _, err := os.Stat(w.executable); errors.Is(err, fs.ErrNotExist) {
		return true
	}
	record, err := ReadService(w.root)
	if err != nil {
		return errors.Is(err, ErrServiceRecord)
	}
	return record.Background != w.token || record.asksToEnd(w.token)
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
		w.end.Store(!asked.IsZero())
		if !asked.IsZero() && now.Sub(asked) >= w.grace {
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
