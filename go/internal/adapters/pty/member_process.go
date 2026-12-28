//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const memberHangupGrace = 2 * time.Second

type memberProcess struct {
	socket            *memberSocket
	terminal          *auxiliaryTerminal
	master            *os.File
	slave             sys.PTYSlave
	env               []string
	dir               string
	inputMu           sync.Mutex
	child             *memberChild
	closeTerminalOnce sync.Once
	closeTerminalErr  error
}

// startMemberProcess owns the socket before spawning the child. Only the
// waiter below reaps it. Program exit leaves the socket and lock available.
func startMemberProcess(ctx context.Context, root home.Root, id string, size ptyprotocol.Size, spec ports.ProcessSpec) (_ *memberProcess, err error) {
	if !filepath.IsAbs(spec.Path) || spec.Dir != "" && !filepath.IsAbs(spec.Dir) || len(spec.Stdin) != 0 {
		return nil, os.ErrInvalid
	}
	if _, err := ptyprotocol.NewSize(size.Cols, size.Rows); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	socket, err := openMemberSocket(root, id)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, socket.close())
		}
	}()
	master, slave, err := sys.OpenPTY(size.Cols, size.Rows)
	if err != nil {
		return nil, err
	}
	defer slave.Close()
	defer func() {
		if err != nil {
			err = errors.Join(err, master.Close())
		}
	}()
	saved, err := sys.SavePTYSlave(slave)
	if err != nil {
		return nil, err
	}
	member := &memberProcess{socket: socket, master: master, slave: saved, env: slices.Clone(spec.Env), dir: spec.Dir}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := member.startChild(slave, spec.Path, spec.Path, spec.Args); err != nil {
		return nil, err
	}
	return member, nil
}

func (m *memberProcess) startChild(slave *os.File, path, argv0 string, args []string) error {
	child := &exec.Cmd{Path: path, Args: append([]string{argv0}, args...), Dir: m.dir, Env: m.env}
	if err := sys.StartOnPTY(child, slave); err != nil {
		return err
	}
	owned := &memberChild{pid: child.Process.Pid, exited: make(chan struct{}), signals: make(chan memberSignal),
		started: time.Now(), headless: HeadlessProgram(args)}
	m.child = owned
	go owned.watch(m.master, child.Process)
	return nil
}

// close hangs up the terminal first, then cancels only the exact owned child
// if it has not reaped within the grace period.
func (m *memberProcess) close() error {
	return errors.Join(m.closeTerminal(), m.socket.close())
}

func (m *memberProcess) closeTerminal() error {
	m.closeTerminalOnce.Do(func() { m.closeTerminalErr = m.hangUpChild() })
	return m.closeTerminalErr
}

func (m *memberProcess) hangUpChild() error {
	child := m.child
	ctx, cancel := context.WithTimeout(context.Background(), memberHangupGrace)
	defer cancel()
	_ = child.signal(ctx, sys.PTYHangup)
	_ = child.signal(ctx, sys.PTYContinue)
	select {
	case <-child.exited:
		return errors.Join(child.waitErr, m.master.Close())
	case <-ctx.Done():
	}
	killCtx, stop := context.WithTimeout(context.Background(), memberHangupGrace)
	defer stop()
	_ = child.signal(killCtx, sys.PTYKill)
	terminalErr := m.master.Close()
	select {
	case <-child.exited:
		return errors.Join(child.waitErr, terminalErr)
	case <-killCtx.Done():
		return errors.Join(process.ErrChildCleanupUnconfirmed, terminalErr)
	}
}
