package run

import (
	"os"

	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// inputReader reads the board's terminal until it ends or is held. While it
// is held, typed bytes stay in the terminal, for the process that a reload
// starts there.
type inputReader struct {
	in     *os.File
	events chan []tui.Event
	report chan<- struct{}
	// rest is an unfinished sequence or character of the last read.
	rest []byte
	wake *os.File
	done chan struct{}
	// blind is closed when the system cannot wait for this terminal, as macOS
	// cannot for /dev/tty: the reader then stays in Read until the process ends.
	blind chan struct{}
	ended bool
}

func (r *inputReader) start() error {
	if r.wake != nil || r.ended {
		return nil
	}
	held, wake, err := os.Pipe()
	if err != nil {
		return err
	}
	r.wake, r.done, r.blind = wake, make(chan struct{}), make(chan struct{})
	go func(done, blind chan struct{}) {
		defer close(done)
		defer held.Close()
		sees := true
		wait := func() bool {
			for sees {
				ready, err := sys.PollTerminal(r.in, held, held, false)
				if err != nil {
					sees = false
					close(blind)
				} else if ready.Wake {
					return false
				} else if ready.Input {
					return true
				}
			}
			return true
		}
		var ended bool
		if r.rest, r.report, ended = readInput(r.in, r.rest, r.events, r.report, wait); ended {
			close(r.events)
		}
	}(r.done, r.blind)
	return nil
}

// hold ends the reading and returns what was read but not taken yet; quiet
// means that nothing was, not even a part of a key.
func (r *inputReader) hold() (kept []tui.Event, quiet bool) {
	if r.wake == nil {
		return nil, false
	}
	select {
	case <-r.blind:
		return nil, true
	default:
	}
	r.wake.Close()
	r.wake = nil
	for reading := true; reading; {
		select {
		case <-r.done:
			reading = false
		case batch, open := <-r.events:
			kept, r.ended = append(kept, batch...), !open
			if r.ended {
				<-r.done
				reading = false
			}
		}
	}
	for !r.ended {
		select {
		case batch, open := <-r.events:
			kept, r.ended = append(kept, batch...), !open
			continue
		default:
		}
		break
	}
	return kept, !r.ended && len(kept) == 0 && len(r.rest) == 0
}
