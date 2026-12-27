//go:build darwin || linux

package pty

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func (s *memberService) ended(exit ptyprotocol.Exit) {
	state := &s.state
	if replaced := state.replaced; replaced != nil {
		state.panePID, state.key, state.marker = replaced.panePID, replaced.key, replaced.marker
		state.replaced = nil
	}
	state.ended, state.shell = &exit, false
}

func (s *memberService) relaunch(kind ptyprotocol.RelaunchKind, program []string) ptyprotocol.ControlReply {
	refuse := func(text string) ptyprotocol.ControlReply {
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyError, Text: text}
	}
	state := &s.state
	if state.ended == nil {
		if state.shell {
			return refuse("the shell is still running; exit it first")
		}
		return refuse(programStillRunning)
	}
	if len(program) == 0 || program[0] == "" {
		return refuse("a relaunch needs a program")
	}
	wasHeadless := s.member.child.headless
	if err := s.member.reopenChild(s.size, program); err != nil {
		text := fmt.Sprintf("the program could not start: %v", err)
		for len(text) > 200 {
			_, width := utf8.DecodeLastRuneInString(text)
			text = text[:len(text)-width]
		}
		return refuse(text)
	}
	state.ended = nil
	state.shell = kind == ptyprotocol.RelaunchShell
	if !state.shell {
		state.replaced = &memberBinding{panePID: state.panePID, key: state.key, marker: state.marker}
		state.panePID, state.key, state.marker = uint32(s.member.child.pid), "", ""
		s.launchReady, s.launcherListening = false, false
	}
	if wasHeadless && !s.member.child.headless {
		// The headless agent wrote there that this terminal only shows.
		blank := clearRows(s.size.Rows)
		s.screen.Feed(blank)
		s.broadcast(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerOutput, Data: blank})
	}
	s.startOutput()
	return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyApplied, Applied: true}
}

// shellProcess is the shell this supervisor started on its kept terminal and
// still runs, or zero. The member's own state keeps naming its last program.
func (s *memberService) shellProcess() uint32 {
	if child := s.member.child; s.state.shell && s.state.ended == nil && s.state.replaced == nil && !child.reaped() {
		return uint32(child.pid)
	}
	return 0
}

// shellPublication is the one rule by which the shell of a kept terminal
// becomes its member's program: the publication names the shell this
// supervisor started and still runs, replaces exactly the current binding,
// and is for the same member. The service loop decides it at the write, so
// an ended shell, or one replaced since the caller looked, is refused.
func (s *memberService) shellPublication(request ptyprotocol.Control) bool {
	state, shell := &s.state, s.shellProcess()
	return request.Tag == ptyprotocol.ControlPublishIf && shell != 0 && request.PanePID == shell &&
		state.key != "" && request.ExpectedKey != nil && *request.ExpectedKey == state.key &&
		sameMarkedMember(state.marker, request.Marker)
}

func sameMarkedMember(current, next string) bool {
	old, err := terminalMarker(&current)
	if err != nil || old == nil {
		return false
	}
	fresh, err := terminalMarker(&next)
	return err == nil && fresh != nil && fresh.IdentityID == old.IdentityID && fresh.ServerID == old.ServerID
}

func (m *memberProcess) reopenChild(size ptyprotocol.Size, program []string) error {
	path, err := m.programPath(program[0])
	if err != nil {
		return err
	}
	m.inputMu.Lock()
	defer m.inputMu.Unlock()
	slave, err := m.slave.Open()
	if err != nil {
		return err
	}
	defer slave.Close()
	if err := m.master.SetDeadline(time.Time{}); err != nil {
		return err
	}
	if err := sys.ResizePTY(m.master, size.Cols, size.Rows); err != nil {
		return err
	}
	return m.startChild(slave, path, program[0], program[1:])
}

func (m *memberProcess) programPath(name string) (string, error) {
	if strings.ContainsRune(name, '/') {
		return name, nil
	}
	env := m.env
	if env == nil {
		env = os.Environ()
	}
	search := "/bin:/usr/bin"
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, "PATH="); ok {
			search = value
		}
	}
	if m.dir != "" {
		entries := strings.Split(search, string(os.PathListSeparator))
		for i, entry := range entries {
			if !filepath.IsAbs(entry) {
				entries[i] = m.dir + string(os.PathSeparator) + entry
			}
		}
		search = strings.Join(entries, string(os.PathListSeparator))
	}
	path, found := invoke.FindExecutable(name, search)
	if !found {
		return "", errors.New("executable not found")
	}
	return path, nil
}
