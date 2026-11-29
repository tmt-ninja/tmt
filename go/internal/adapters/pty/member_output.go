//go:build darwin || linux

package pty

import (
	"context"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// streamOutput is the sole reader of the live master. It publishes output and
// the final wait status in order. The callback consumes data before returning. An inherited slave kept open by a descendant
// cannot postpone the wait status once the owned child has been reaped.
func (m *memberProcess) streamOutput(ctx context.Context, publish func(ptyprotocol.ServerMessage) error) error {
	child := m.child
	readFinished := make(chan struct{})
	wakeFinished := make(chan struct{})
	go func() {
		defer close(wakeFinished)
		select {
		case <-ctx.Done():
		case <-child.exited:
		case <-readFinished:
			return
		}
		_ = m.master.SetReadDeadline(time.Now())
	}()
	defer func() {
		close(readFinished)
		<-wakeFinished
	}()

	var data [ptyprotocol.MaxOutput]byte
	emit := func(n int) error {
		return publish(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerOutput, Data: data[:n]})
	}
	for ctx.Err() == nil {
		n, err := m.master.Read(data[:])
		if n > 0 {
			if err := emit(n); err != nil {
				return err
			}
		}
		if err != nil || n == 0 {
			break
		}
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-child.exited:
	}
	// A reaped child can still have bytes queued in the kernel. Read directly
	// on the nonblocking master because the Go read deadline has already fired.
	// As in native ended_with, bound the drain even if a descendant keeps writing.
	for range 256 * 16 {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := sys.ReadAvailablePTY(m.master, data[:])
		if err != nil || n == 0 {
			break
		}
		if err := emit(n); err != nil {
			return err
		}
	}

	if child.waitErr != nil {
		return child.waitErr
	}
	return publish(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerExited, Exit: child.exit})
}
