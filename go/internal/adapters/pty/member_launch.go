//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

const memberLaunchBudget = time.Minute
const memberLaunchTailLimit = 8192

// MemberLaunchResult is either a committed binding marker or a known exit
// with a bounded, printable tail of the startup output.
type MemberLaunchResult struct {
	Marker string
	Exited *ptyprotocol.Exit
	Output string
}

// AwaitMemberLaunch waits once for a binding or an exact exit on the newly
// started supervisor's socket. Retain the spawned supervisor until this call
// returns. An error leaves startup unconfirmed.
func AwaitMemberLaunch(ctx context.Context, root home.Root, id string, supervisorPID uint64) (MemberLaunchResult, error) {
	return awaitMemberLaunch(ctx, root, id, supervisorPID, false)
}

func awaitMemberLaunch(ctx context.Context, root home.Root, id string, supervisorPID uint64, closeExited bool) (MemberLaunchResult, error) {
	path := filepath.Join(root.Dir, "pty", id+".sock")
	if !filepath.IsAbs(root.Dir) || !validMember(id) || len(path) > 100 || supervisorPID == 0 || supervisorPID > (1<<31)-1 {
		return MemberLaunchResult{}, ErrTerminalUnverified
	}
	connect, cancel := context.WithTimeout(ctx, terminalBudget)
	defer cancel()
	client, err := dialMember(connect, path, supervisorPID)
	if err != nil {
		return MemberLaunchResult{}, err
	}
	defer client.Close()
	if err := client.withDeadline(connect, client.hello); err != nil {
		return MemberLaunchResult{}, err
	}
	cancel()
	wait, cancelWait := context.WithTimeout(ctx, memberLaunchBudget)
	defer cancelWait()
	var result MemberLaunchResult
	err = client.withDeadline(wait, func() error {
		var err error
		result, err = client.awaitLaunch()
		return err
	})
	if err == nil && closeExited && result.Exited != nil {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), terminalBudget)
		defer cancel()
		_ = client.withDeadline(closeCtx, func() error {
			_, err := client.control(ptyprotocol.Control{Tag: ptyprotocol.ControlClose})
			return err
		})
	}
	return result, err
}

func (c *TerminalConnection) awaitLaunch() (MemberLaunchResult, error) {
	request := ptyprotocol.Control{Tag: ptyprotocol.ControlAwaitLaunch}
	if err := c.send(ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientControl, Control: &request}); err != nil {
		return MemberLaunchResult{}, err
	}
	var tail []byte
	for {
		frame, err := c.receive()
		if err != nil {
			return MemberLaunchResult{}, err
		}
		switch frame.Tag {
		case ptyprotocol.ServerControl:
			if frame.Control != nil && frame.Control.Tag == ptyprotocol.ReplyLaunched {
				return MemberLaunchResult{Marker: frame.Control.Text}, nil
			}
		case ptyprotocol.ServerOutput:
			tail = append(tail, frame.Data...)
			if len(tail) > memberLaunchTailLimit {
				size := copy(tail, tail[len(tail)-memberLaunchTailLimit:])
				tail = tail[:size]
			}
			continue
		case ptyprotocol.ServerResized:
			continue
		case ptyprotocol.ServerExited:
			output := strings.Map(func(r rune) rune {
				if unicode.IsControl(r) && r != '\t' && r != '\n' {
					return -1
				}
				return r
			}, terminalSequence.ReplaceAllString(string(tail), ""))
			return MemberLaunchResult{Exited: &frame.Exit, Output: output}, nil
		}
		return MemberLaunchResult{}, errors.New("the supervisor did not confirm the managed launch")
	}
}

// terminalSequence is a colour, cursor or title command of a terminal: it goes
// as a whole, or its visible half would stand in the text.
var terminalSequence = regexp.MustCompile("\x1b(?:\\[[0-?]*[ -/]*[@-~]|\\][^\x07\x1b]*(?:\x07|\x1b\\\\)?|[@-Z\\\\^_=>78])")

// ConfirmMemberLaunch releases the listening parent only after the caller has
// committed the exact binding and its published marker is verified.
func ConfirmMemberLaunch(ctx context.Context, root home.Root, binding core.Binding, identity core.Identity) error {
	ctx, cancel := context.WithTimeout(ctx, terminalBudget)
	defer cancel()
	client, err := OpenTerminal(ctx, root, identity, binding)
	if err != nil {
		return err
	}
	defer client.Close()
	return client.withDeadline(ctx, func() error {
		reply, err := client.control(ptyprotocol.Control{Tag: ptyprotocol.ControlLaunchReady, PanePID: uint32(binding.PanePID)})
		if err != nil {
			return err
		}
		if reply.Tag != ptyprotocol.ReplyApplied || !reply.Applied {
			return ErrTerminalUnverified
		}
		return nil
	})
}
