//go:build darwin || linux

package pty

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const AuxiliaryLimit = 8
const auxiliaryListBudget = 500 * time.Millisecond

var ErrAuxiliaryLimit = errors.New("the member already has eight terminals")

// AuxiliaryOpenUnconfirmed carries the identifier reserved before starting.
type AuxiliaryOpenUnconfirmed struct {
	ID    string
	Cause error
}

func (e *AuxiliaryOpenUnconfirmed) Error() string { return e.Cause.Error() }
func (e *AuxiliaryOpenUnconfirmed) Unwrap() error { return e.Cause }

// AuxiliaryTerminal is the admitted supervisor's display snapshot.
type AuxiliaryTerminal struct {
	ID        string
	Socket    string
	Busy      bool
	CreatedMs uint64
	Shell     *string
	Program   *string
	// Name is the terminal's display name, nil while unnamed.
	Name *string
}

// OpenAuxiliary serializes the roster check and startup across both the Go
// and native executables. An uncertain startup always keeps its reserved ID.
func OpenAuxiliary(ctx context.Context, root home.Root, executable string, owner AuxiliaryOwner, directory string, shell []string) (AuxiliaryTerminal, error) {
	if !filepath.IsAbs(executable) || !validAuxiliaryOwner(owner) || !filepath.IsAbs(directory) || len(shell) == 0 {
		return AuxiliaryTerminal{}, os.ErrInvalid
	}
	lock, err := lockAuxiliaryOpen(ctx, root, owner.Identity)
	if err != nil {
		return AuxiliaryTerminal{}, err
	}
	defer lock.Close()
	if len(ListAuxiliary(ctx, root, []core.IdentityID{owner.Identity})[owner.Identity]) >= AuxiliaryLimit {
		return AuxiliaryTerminal{}, ErrAuxiliaryLimit
	}
	var nonce [16]byte
	rand.Read(nonce[:])
	nonce[6] = nonce[6]&0x0f | 0x40
	nonce[8] = nonce[8]&0x3f | 0x80
	id := "term_" + hex.EncodeToString(nonce[:])
	socket := auxiliarySocket(root, id)
	if len(socket) > 100 {
		return AuxiliaryTerminal{}, os.ErrInvalid
	}
	logName := id + ".startup.log"
	ptyDir, log, err := createMemberStartupLog(root, logName)
	if err != nil {
		return AuxiliaryTerminal{}, err
	}
	defer ptyDir.Close()
	defer log.Close()
	logInfo, err := log.Stat()
	if err != nil {
		return AuxiliaryTerminal{}, err
	}
	createdMs := uint64(max(time.Now().UnixMilli(), 0))
	argv := append([]string{"__pty-serve", "--terminal-owner", string(owner.Identity),
		"--member-pid", strconv.Itoa(owner.Member.PID), "--member-start", owner.Member.Start,
		"--created-ms", strconv.FormatUint(createdMs, 10), "--terminal-directory", directory,
		filepath.Dir(socket), id, "80", "24"}, shell...)
	cmd := exec.Command(executable, argv...)
	cmd.Env = invoke.OverlayEnv(os.Environ(), []string{flavor.EnvHome + "=" + root.Dir})
	cmd.Stderr = log
	if err := startAcknowledgedMember(ctx, cmd); err != nil {
		return AuxiliaryTerminal{}, &AuxiliaryOpenUnconfirmed{id, fmt.Errorf("terminal startup is not confirmed: %w; diagnostics: %s", err, filepath.Join(filepath.Dir(socket), logName))}
	}
	defer func() { go func() { _ = cmd.Wait() }() }()
	probeCtx, cancel := context.WithTimeout(ctx, terminalBudget)
	defer cancel()
	terminal, confirmedOwner, err := askAuxiliary(probeCtx, socket, id, uint64(cmd.Process.Pid))
	if err != nil {
		return AuxiliaryTerminal{}, &AuxiliaryOpenUnconfirmed{id, err}
	}
	_ = removeMemberEntry(ptyDir, logName, logInfo)
	if confirmedOwner != owner.Identity {
		return AuxiliaryTerminal{}, &AuxiliaryOpenUnconfirmed{id, errors.New("the terminal did not name its owner")}
	}
	return terminal, nil
}

func lockAuxiliaryOpen(ctx context.Context, root home.Root, id core.IdentityID) (*os.File, error) {
	return lockPTYOperation(ctx, root, "open-"+strings.ReplaceAll(string(id), "-", "")+".lock", true)
}

func lockPTYOperation(ctx context.Context, root home.Root, name string, wait bool) (_ *os.File, err error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	dir, err := openMemberDirectory(root)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	handle, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	file, err := sys.OpenEntryNoFollow(handle, name, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = file.Close()
		}
	}()
	info, err := file.Stat()
	if err != nil || !privateMemberEntry(info, 0) {
		return nil, errors.Join(ErrTerminalUnverified, err)
	}
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		locked, err := sys.TryLockExclusive(file)
		if err != nil {
			return nil, err
		}
		if locked {
			current, err := dir.Lstat(name)
			if err != nil || !os.SameFile(info, current) {
				return nil, errors.Join(ErrTerminalUnverified, err)
			}
			return file, nil
		}
		if !wait {
			return nil, ErrMemberOccupied
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func auxiliarySocket(root home.Root, id string) string {
	return filepath.Join(root.Dir, "pty", id+".sock")
}

// ListAuxiliary asks the private sockets concurrently within one budget.
func ListAuxiliary(ctx context.Context, root home.Root, ids []core.IdentityID) map[core.IdentityID][]AuxiliaryTerminal {
	owned := make(map[core.IdentityID][]AuxiliaryTerminal, len(ids))
	for _, id := range ids {
		owned[id] = []AuxiliaryTerminal{}
	}
	if len(owned) == 0 {
		return owned
	}
	var results sync.Mutex
	scanAuxiliaries(ctx, root, func(terminal AuxiliaryTerminal, owner core.IdentityID, _ *TerminalConnection) {
		results.Lock()
		defer results.Unlock()
		if previous, ok := owned[owner]; ok {
			owned[owner] = append(previous, terminal)
		}
	})
	for _, terminals := range owned {
		slices.SortFunc(terminals, func(a, b AuxiliaryTerminal) int {
			if order := cmp.Compare(a.CreatedMs, b.CreatedMs); order != 0 {
				return order
			}
			return strings.Compare(a.ID, b.ID)
		})
	}
	return owned
}

// scanAuxiliaries probes every private terminal under a common read deadline.
// The callback may act only on the peer that made the ownership claim.
func scanAuxiliaries(ctx context.Context, root home.Root, visit func(AuxiliaryTerminal, core.IdentityID, *TerminalConnection)) {
	dir := filepath.Join(root.Dir, "pty")
	if !filepath.IsAbs(root.Dir) || !privateTerminalPath(dir, os.ModeDir) {
		return
	}
	probe, cancel := context.WithTimeout(ctx, auxiliaryListBudget)
	defer cancel()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var peers sync.WaitGroup
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".sock")
		if !ok || !IsAuxiliaryID(id) || entry.Type() != os.ModeSocket || probe.Err() != nil {
			continue
		}
		peers.Go(func() {
			socket := auxiliarySocket(root, id)
			if len(socket) > 100 {
				return
			}
			client, err := connectAuxiliary(probe, socket, 0)
			if err != nil {
				return
			}
			defer client.Close()
			terminal, owner, err := describeAuxiliary(probe, client, socket, id)
			if err == nil && owner != "" {
				visit(terminal, owner, client)
			}
		})
	}
	peers.Wait()
}

func askAuxiliary(ctx context.Context, socket, id string, supervisorPID uint64) (AuxiliaryTerminal, core.IdentityID, error) {
	if len(socket) > 100 {
		return AuxiliaryTerminal{}, "", os.ErrInvalid
	}
	client, err := connectAuxiliary(ctx, socket, supervisorPID)
	if err != nil {
		return AuxiliaryTerminal{}, "", err
	}
	defer client.Close()
	return describeAuxiliary(ctx, client, socket, id)
}

func describeAuxiliary(ctx context.Context, client *TerminalConnection, socket, id string) (AuxiliaryTerminal, core.IdentityID, error) {
	var answer ptyprotocol.ControlReply
	err := client.withDeadline(ctx, func() error {
		caps, err := client.control(ptyprotocol.Control{Tag: ptyprotocol.ControlCapabilities})
		if err != nil {
			return err
		}
		// Native pty/terminal.rs ask: the named details where the rename
		// capability is granted, else the details, else the owner.
		control := ptyprotocol.ControlTerminal
		if caps.Tag == ptyprotocol.ReplyCapabilities && caps.CapTermRename {
			control = ptyprotocol.ControlTerminalNamedDetail
		} else if caps.Tag == ptyprotocol.ReplyCapabilities && caps.CapTermDetail {
			control = ptyprotocol.ControlTerminalDetail
		}
		answer, err = client.control(ptyprotocol.Control{Tag: control})
		return err
	})
	if err != nil {
		return AuxiliaryTerminal{}, "", err
	}
	if answer.Tag != ptyprotocol.ReplyTerminal && answer.Tag != ptyprotocol.ReplyTerminalDetail {
		return AuxiliaryTerminal{}, "", nil
	}
	return AuxiliaryTerminal{ID: id, Socket: socket, Busy: answer.Busy, CreatedMs: answer.CreatedMs,
		Shell: answer.ShellName, Program: answer.ProgramName, Name: answer.CustomName}, core.IdentityID(answer.Owner), nil
}
