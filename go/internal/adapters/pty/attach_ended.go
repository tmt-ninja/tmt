//go:build darwin || linux

package pty

import (
	"context"
	"os"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const answerLimit = 256

// AwaitAnswer reads one line from the person at an ended member's terminal.
// changed means that the terminal did something first, such as a start from
// another viewer or a close, so the caller reads its state again.
func (c *TerminalConnection) AwaitAnswer(ctx context.Context, input *os.File) (answer string, changed bool, err error) {
	signals, err := startAttachSignals(ctx)
	if err != nil {
		return "", false, err
	}
	defer signals.close()
	for {
		ready, err := sys.PollTerminal(input, c.socket, signals.reader, false)
		if err != nil {
			return "", false, err
		}
		switch {
		case ready.Wake:
			var wake [1]byte
			if _, err := signals.reader.Read(wake[:]); err != nil {
				return "", false, err
			}
			signals.queued.Store(false)
			if ctx.Err() != nil || signals.stopped.Load() != 0 {
				return "", false, context.Canceled
			}
		case ready.Input:
			var line [answerLimit]byte
			n, retry, err := sys.StdioRead(input, line[:])
			if retry {
				continue
			}
			return strings.TrimSpace(string(line[:n])), false, err
		case ready.Socket:
			return "", true, nil
		}
	}
}
