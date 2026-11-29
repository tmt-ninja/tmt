//go:build darwin || linux

package pty

import (
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

// memberState belongs to the service loop. A child exit leaves the same
// member PID and binding marker available to a new inspector.
type memberState struct {
	panePID  uint32
	key      string
	marker   string
	lastKey  time.Time
	ended    *ptyprotocol.Exit
	shell    bool
	replaced *memberBinding
}

type memberBinding struct {
	panePID     uint32
	key, marker string
}

func (s *memberState) bindingControl(control ptyprotocol.Control) (ptyprotocol.ControlReply, bool) {
	switch control.Tag {
	case ptyprotocol.ControlInspect:
		reply := ptyprotocol.ControlReply{
			Tag:           ptyprotocol.ReplyState,
			SupervisorPID: uint32(os.Getpid()),
			PanePID:       s.panePID,
			Ended:         s.ended,
			Shell:         s.shell,
			Relaunching:   s.replaced != nil,
		}
		if s.key != "" {
			marker := s.marker
			reply.Marker = &marker
		}
		if !s.lastKey.IsZero() {
			idle := uint64(time.Since(s.lastKey).Milliseconds())
			reply.KeyIdleMs = &idle
		}
		return reply, true
	case ptyprotocol.ControlPublish, ptyprotocol.ControlPublishIf:
		matches := control.PanePID == s.panePID
		if control.Tag == ptyprotocol.ControlPublishIf {
			switch {
			case s.key == "":
				matches = matches && control.ExpectedKey == nil
			case s.key != control.Key:
				matches = matches && control.ExpectedKey != nil && *control.ExpectedKey == s.key
			}
		}
		if matches {
			s.key, s.marker = control.Key, control.Marker
			s.replaced = nil
		}
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyApplied, Applied: matches}, true
	case ptyprotocol.ControlClear:
		matches := s.key != "" && s.key == control.Key
		if matches {
			s.key, s.marker = "", ""
		}
		if s.replaced != nil && s.replaced.key == control.Key {
			s.replaced.key, s.replaced.marker = "", ""
			matches = true
		}
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyApplied, Applied: matches}, true
	default:
		return ptyprotocol.ControlReply{}, false
	}
}
