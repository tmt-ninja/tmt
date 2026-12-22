//go:build darwin || linux

package pty

import (
	"context"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// AuxiliaryOwner names the member incarnation to which the terminal belongs.
type AuxiliaryOwner struct {
	Identity  core.IdentityID
	Member    runtime.Incarnation
	CreatedMs uint64
}

type auxiliaryTerminal struct {
	owner AuxiliaryOwner
	shell *string
	image string
	// name is the display name TerminalRename set, nil while unnamed.
	name *string
}

// memberTerminal is native supervisor.rs member_terminal: an extra terminal
// of a member (a saved shell has no member process).
func (t *auxiliaryTerminal) memberTerminal() bool {
	return t != nil && t.owner.Member.PID != 0
}

// IsAuxiliaryID recognizes the native term_ socket identifier.
func IsAuxiliaryID(id string) bool {
	return isTerminalSocketID(id, "term_")
}

func IsSavedShellID(id string) bool { return isTerminalSocketID(id, "saved_") }

func isTerminalSocketID(id, prefix string) bool {
	digits, ok := strings.CutPrefix(id, prefix)
	return ok && len(digits) == 32 && !strings.ContainsFunc(digits, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f')
	})
}

func validAuxiliaryOwner(owner AuxiliaryOwner) bool {
	return validTerminalOwner(string(owner.Identity)) && owner.Member.Valid()
}

func validTerminalOwner(id string) bool {
	return core.ValidUUID(id) && id != "00000000-0000-0000-0000-000000000000"
}

// CheckTerminalLaunchDirectory preflights a terminal cwd before socket setup.
func CheckTerminalLaunchDirectory(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return os.ErrInvalid
	}
	return sys.CheckSearchAccess(path)
}

// ServeAuxiliary runs a shell in the member's launch directory. It owns only
// its own PTY child, and closes the endpoint when that child or its owner exits.
func ServeAuxiliary(ctx context.Context, root home.Root, id string, size ptyprotocol.Size, spec ports.ProcessSpec, owner AuxiliaryOwner, ready func(uint32) error) error {
	if !IsAuxiliaryID(id) || !validAuxiliaryOwner(owner) || !filepath.IsAbs(spec.Dir) {
		return os.ErrInvalid
	}
	return serveTerminal(ctx, root, id, size, spec, owner, ready)
}

// ServeSavedShell owns a standalone shell unrelated to any member process.
func ServeSavedShell(ctx context.Context, root home.Root, id string, size ptyprotocol.Size, spec ports.ProcessSpec, owner string, createdMs uint64, ready func(uint32) error) error {
	if !IsSavedShellID(id) || !validTerminalOwner(owner) || !filepath.IsAbs(spec.Dir) {
		return os.ErrInvalid
	}
	return serveTerminal(ctx, root, id, size, spec, AuxiliaryOwner{Identity: core.IdentityID(owner), CreatedMs: createdMs}, ready)
}

func serveTerminal(ctx context.Context, root home.Root, id string, size ptyprotocol.Size, spec ports.ProcessSpec, owner AuxiliaryOwner, ready func(uint32) error) error {
	terminal := auxiliaryTerminal{owner: owner,
		shell: terminalDisplayName(strings.TrimLeft(filepath.Base(spec.Path), "-")), image: auxiliaryShellImage(spec.Path)}
	return servePTY(ctx, root, id, size, spec, &terminal, ready)
}

// Observe the owner off the PTY loop. The cheap absence check runs every
// second. As in native terminal::member_alive, compare the start token at
// startup and every 30 seconds, retaining the terminal on unknown evidence.
func (t auxiliaryTerminal) watchOwner(ctx context.Context, gone chan<- struct{}) {
	member := t.owner.Member
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	observer := runtime.Observer{Process: process.Runner{}}
	var nextStartCheck time.Time
	for {
		if sys.ProcessGone(member.PID) {
			close(gone)
			return
		}
		now := time.Now()
		if !now.Before(nextStartCheck) {
			nextStartCheck = now.Add(30 * time.Second)
			seen, err := observer.Observe(ctx, member.PID)
			if err == nil {
				switch seen.Match(member) {
				case runtime.Gone:
					close(gone)
					return
				case runtime.Alive:
					member = seen.Incarnation // later checks compare live reads
				}
			}
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
	}
}

func (s *memberService) terminalDetails(detail, named bool) ptyprotocol.ControlReply {
	terminal := s.member.terminal
	reply := ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyTerminal,
		Owner: string(terminal.owner.Identity), CreatedMs: terminal.owner.CreatedMs}
	group, err := sys.PTYForegroundGroup(s.member.master)
	reply.Busy = err == nil && group > 0 && group != s.member.child.pid && s.state.ended == nil
	if detail {
		reply.Tag = ptyprotocol.ReplyTerminalDetail
		reply.ShellName = terminal.shell
		if reply.Busy {
			reply.ProgramName = terminalDisplayName(sys.ProcessName(group))
		}
		if named {
			reply.CustomName = terminal.name
		}
	}
	return reply
}

func terminalDisplayName(value string) *string {
	if name, ok := ptyprotocol.DisplayName(strings.ToValidUTF8(value, "�")); ok {
		return &name
	}
	return nil
}

// Resolve the expected image before launch. In macOS, /bin/sh dispatches to
// the selected shell; an unknown selector cannot authorize a command.
func auxiliaryShellImage(path string) string {
	image, err := filepath.EvalSymlinks(path)
	if err != nil {
		return ""
	}
	if goruntime.GOOS == "darwin" && image == "/bin/sh" {
		selected, err := filepath.EvalSymlinks("/private/var/select/sh")
		if err != nil || selected != "/bin/bash" && selected != "/bin/dash" && selected != "/bin/zsh" {
			return ""
		}
		return selected
	}
	return image
}

func (s *memberService) runTerminal(request ptyprotocol.Control, pending *[]byte) ptyprotocol.TerminalRunResult {
	terminal := s.member.terminal
	if terminal == nil || request.Owner != string(terminal.owner.Identity) ||
		request.MemberPID != uint64(terminal.owner.Member.PID) || request.MemberStart != terminal.owner.Member.Start {
		return ptyprotocol.TerminalRunStale
	}
	if s.state.ended != nil || s.closing {
		return ptyprotocol.TerminalRunEnded
	}
	group, err := sys.PTYForegroundGroup(s.member.master)
	child := s.member.child.pid
	if err != nil || group != child || terminal.image == "" ||
		sys.ProcessExecutable(child) != terminal.image || len(*pending) > 0 || s.inputInFlight {
		return ptyprotocol.TerminalRunBusy
	}
	line := request.Command
	if ptyprotocol.Staged(line) {
		staged, ok := s.member.stageScript(line)
		if !ok {
			// A shell that cannot run a script, or a script file that could
			// not be written: nothing was typed.
			return ptyprotocol.TerminalRunBusy
		}
		line = staged
	}
	bracketed := s.screen.Screen().Modes().BracketedPaste
	if bracketed {
		*pending = append(*pending, "\x1b[200~"...)
	}
	*pending = append(*pending, line...)
	if bracketed {
		*pending = append(*pending, "\x1b[201~"...)
	}
	*pending = append(*pending, '\r')
	return ptyprotocol.TerminalRunSubmitted
}

// posixShell is native supervisor.rs posix_shell: shells whose $(cat ...),
// && and eval run a submitted script as one unit.
func (t *auxiliaryTerminal) posixShell() bool {
	if t == nil || t.shell == nil {
		return false
	}
	switch *t.shell {
	case "sh", "bash", "dash", "zsh", "ksh", "mksh", "ash", "yash":
		return true
	}
	return false
}

// stageScript is native supervisor.rs stage_script: the script goes to the
// terminal's owner-only file, created fresh (an earlier script not read yet
// counts as busy), and the one typed line reads it, removes the file and
// runs it in the current shell, so no variable stays behind (#7254).
func (m *memberProcess) stageScript(script string) (string, bool) {
	if !m.terminal.posixShell() || m.socket == nil {
		return "", false
	}
	file, err := m.socket.dir.OpenFile(m.socket.scriptName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", false
	}
	_, err = file.WriteString(script)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = m.socket.dir.Remove(m.socket.scriptName)
		return "", false
	}
	path := filepath.Join(m.socket.dir.Name(), m.socket.scriptName)
	quoted := "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
	return ` eval "$(cat ` + quoted + ` && rm -f ` + quoted + `)"`, true
}
