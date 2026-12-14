package extserve

import (
	"context"
	"io"
	"os"
	"os/signal"
	"sync/atomic"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// ErrorRecord is the one private failure record of a background serve. The
// caller opens the file, so the path, permissions and the moment (after the
// serve lock is held) stay the product's. It is cleared once, written at most
// once and never appended to; no asynchronous writer exists and file I/O
// carries no wall-time promise.
type ErrorRecord struct {
	file    *os.File
	limit   int
	written bool
}

// ClearErrorRecord empties file and makes that durable.
func ClearErrorRecord(file *os.File, limit int) (*ErrorRecord, error) {
	if err := file.Truncate(0); err != nil {
		return nil, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	if err := file.Sync(); err != nil {
		return nil, err
	}
	return &ErrorRecord{file: file, limit: limit}, nil
}

// Failure records a fixed, sanitized phase, code and message. A record that
// would exceed the bound, or a second record, leaves the file as it was.
func (r *ErrorRecord) Failure(phase, code, message string) {
	if r.written {
		return
	}
	bytes, err := encodePayload(struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Phase   string `json:"phase"`
		Version int    `json:"version"`
	}{code, message, phase, 1})
	if err != nil || len(bytes) > r.limit {
		return
	}
	r.written = true
	if _, err := r.file.Write(bytes); err == nil {
		_ = r.file.Sync()
	}
}

// Signals sets one stop flag on shutdown signals until Close. A launcher also
// stops on SIGHUP, so closing its terminal before the handoff cancels the
// startup it still owns.
type Signals struct {
	channel chan os.Signal
	done    chan struct{}
	ctx     context.Context
	cancel  context.CancelFunc
}

// Context ends on the same signal that cancels a launch or worker.
func (s *Signals) Context() context.Context { return s.ctx }

// RegisterSignals starts delivering SIGINT and SIGTERM (and SIGHUP for a
// launcher) to stop.
func RegisterSignals(stop *atomic.Bool, launcher bool) *Signals {
	signals := []os.Signal{os.Interrupt, sys.TerminationSignal}
	if launcher {
		signals = append(signals, sys.HangupSignal)
	}
	s := &Signals{channel: make(chan os.Signal, 1), done: make(chan struct{})}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	signal.Notify(s.channel, signals...)
	go func() {
		for {
			select {
			case <-s.channel:
				stop.Store(true)
				s.cancel()
			case <-s.done:
				return
			}
		}
	}()
	return s
}

// Close unregisters the signals.
func (s *Signals) Close() {
	signal.Stop(s.channel)
	s.cancel()
	close(s.done)
}
