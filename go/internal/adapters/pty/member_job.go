//go:build darwin || linux

package pty

import (
	"context"
	"fmt"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func (s *memberService) paused() bool {
	if s.state.ended != nil {
		return false
	}
	child := s.member.child
	if child.stopped.Load() {
		return true
	}
	group, err := sys.PTYForegroundGroup(s.member.master)
	if err != nil || group <= 0 || group == child.pid {
		return false
	}
	ctx, cancel := context.WithTimeout(s.ctx, 50*time.Millisecond)
	defer cancel()
	observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, group)
	return err == nil && observed.State == runtime.Suspended
}

func (s *memberService) resume() ptyprotocol.ControlReply {
	if s.state.ended == nil {
		if err := s.member.child.signal(s.ctx, sys.PTYContinue); err != nil {
			return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyError, Text: fmt.Sprintf("the member could not be continued: %v", err)}
		}
	}
	return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyApplied, Applied: true}
}
