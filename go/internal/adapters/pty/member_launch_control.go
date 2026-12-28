//go:build darwin || linux

package pty

import (
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func (s *memberService) launchControl(client *memberClient, request ptyprotocol.Control, pending *[]byte) (ptyprotocol.ControlReply, bool) {
	if s.state.ended != nil && (request.Tag == ptyprotocol.ControlAwaitLaunch || request.Tag == ptyprotocol.ControlWaitLauncher) {
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyError, Text: "the program has ended"}, true
	}
	switch request.Tag {
	case ptyprotocol.ControlWaitLauncher:
		if !s.launcherListening {
			client.waitLauncher = true
			return ptyprotocol.ControlReply{}, false
		}
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyApplied, Applied: true}, true
	case ptyprotocol.ControlAwaitLaunch:
		s.launcherListening = true
		for peer := range s.clients {
			if peer.waitLauncher {
				peer.waitLauncher = false
				s.queueControl(peer, ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyApplied, Applied: true})
			}
		}
		if !s.launchReady {
			client.waitLaunch = true
			return ptyprotocol.ControlReply{}, false
		}
		return s.launched(), true
	case ptyprotocol.ControlLaunchReady:
		matches := request.PanePID == s.state.panePID
		if matches {
			if !s.launchReady {
				s.member.child.started = time.Now()
			}
			s.launchReady = true
			for peer := range s.clients {
				if peer.waitLaunch {
					peer.waitLaunch = false
					s.queueControl(peer, s.launched())
				}
			}
		}
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyApplied, Applied: matches}, true
	default:
		return s.control(request, pending), true
	}
}

func (s *memberService) launched() ptyprotocol.ControlReply {
	if s.state.key == "" {
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyError, Text: "the launch has no committed binding marker"}
	}
	return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyLaunched, Text: s.state.marker}
}

func (s *memberService) queueControl(client *memberClient, reply ptyprotocol.ControlReply) {
	s.queue(client, ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerControl, Control: &reply})
}
