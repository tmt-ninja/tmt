//go:build darwin || linux

package pty

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// StartedMember identifies the binding acknowledged by the new supervisor.
type StartedMember struct {
	IdentityID     core.IdentityID
	BindingID      core.BindingID
	Pane           string
	Name           core.Name
	Socket         string
	CleanupWarning string
}

type LaunchNotStarted struct{ Cause error }

func (e *LaunchNotStarted) Error() string { return "no member was launched: " + e.Cause.Error() }
func (e *LaunchNotStarted) Unwrap() error { return e.Cause }

type LaunchUnconfirmed struct {
	Pane  string
	Cause error
}

func (e *LaunchUnconfirmed) Error() string {
	return fmt.Sprintf("launch in %s is not confirmed: %v", e.Pane, e.Cause)
}

func (e *LaunchUnconfirmed) Unwrap() error { return e.Cause }

type LaunchExited struct {
	Status ptyprotocol.Exit
	Output string
}

func (e *LaunchExited) Error() string {
	return fmt.Sprintf("command exited during startup (%v): %s", e.Status, e.Output)
}

// StartMember launches a detached supervisor for the supplied Core re-entry
// arguments and waits for its exact committed marker or known startup exit.
func StartMember(ctx context.Context, root home.Root, executable string, args []string, dir string) (StartedMember, error) {
	var nonce [16]byte
	rand.Read(nonce[:])
	nonce[6] = nonce[6]&0x0f | 0x40
	nonce[8] = nonce[8]&0x3f | 0x80
	pane := "pty_" + hex.EncodeToString(nonce[:])
	directory := filepath.Join(root.Dir, "pty")
	socket := filepath.Join(directory, pane+".sock")
	var empty StartedMember
	if !filepath.IsAbs(executable) || !exactMemberPath(root, pane, socket) {
		return empty, &LaunchNotStarted{Cause: os.ErrInvalid}
	}
	logName := pane + ".startup.log"
	memberDir, log, err := createMemberStartupLog(root, logName)
	if err != nil {
		return empty, &LaunchNotStarted{Cause: err}
	}
	defer memberDir.Close()
	defer log.Close()
	logInfo, err := log.Stat()
	if err != nil {
		return empty, &LaunchNotStarted{Cause: err}
	}
	argv := append([]string{"__pty-serve", directory, pane, "80", "24", executable}, args...)
	cmd := exec.Command(executable, argv...)
	cmd.Dir = dir
	cmd.Env = invoke.OverlayEnv(os.Environ(), []string{flavor.EnvHome + "=" + root.Dir})
	cmd.Stderr = log
	if err := startAcknowledgedMember(ctx, cmd); err != nil {
		logPath := filepath.Join(directory, logName)
		return empty, &LaunchUnconfirmed{Pane: pane, Cause: fmt.Errorf("supervisor startup is not confirmed: %w; diagnostics: %s", err, logPath)}
	}
	// Keep the PID unreaped until the exact peer has delivered the result.
	// A background waiter then owns it without limiting supervisor lifetime.
	defer func() { go func() { _ = cmd.Wait() }() }()
	result, err := awaitMemberLaunch(ctx, root, pane, uint64(cmd.Process.Pid), true)
	if err != nil {
		return empty, &LaunchUnconfirmed{Pane: pane, Cause: err}
	}
	if result.Exited != nil {
		_ = removeMemberEntry(memberDir, logName, logInfo)
		return empty, &LaunchExited{Status: *result.Exited, Output: result.Output}
	}
	marker, err := terminalMarker(&result.Marker)
	if err != nil || !core.ValidUUID(string(marker.IdentityID)) || !core.ValidUUID(string(marker.BindingID)) || marker.Name == "" {
		return empty, &LaunchUnconfirmed{Pane: pane, Cause: ErrTerminalUnverified}
	}
	started := StartedMember{IdentityID: marker.IdentityID, BindingID: marker.BindingID, Pane: pane, Name: marker.Name, Socket: socket}
	if err := removeMemberEntry(memberDir, logName, logInfo); err != nil {
		started.CleanupWarning = fmt.Sprintf("could not remove startup diagnostics %s: %v", filepath.Join(directory, logName), err)
	}
	return started, nil
}

func createMemberStartupLog(root home.Root, name string) (*os.Root, *os.File, error) {
	dir, err := openMemberDirectory(root)
	if err != nil {
		return nil, nil, err
	}
	log, err := dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		dir.Close()
		return nil, nil, err
	}
	return dir, log, nil
}

// startAcknowledgedMember ports process/detached.rs::start_line. No waiter or
// PID release can race the unacknowledged child's bounded kill-and-reap path.
func startAcknowledgedMember(ctx context.Context, cmd *exec.Cmd) error {
	startup, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := startup.Err(); err != nil {
		return err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer reader.Close()
	defer writer.Close()
	deadline, _ := startup.Deadline()
	if err := reader.SetReadDeadline(deadline); err != nil {
		return err
	}
	stop := context.AfterFunc(startup, func() { _ = reader.SetReadDeadline(time.Now()) })
	defer stop()
	cmd.Stdout = writer
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = writer.Close()
	if err := readMemberReady(reader); err != nil {
		_ = sys.KillChildGroup(cmd.Process.Pid)
		_ = cmd.Process.Kill()
		cleanup, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if _, waitErr := sys.WaitChild(cleanup, cmd.Process); waitErr != nil {
			go func() { _ = cmd.Wait() }()
			return errors.Join(err, fmt.Errorf("supervisor cleanup unavailable: %w", waitErr))
		}
		return err
	}
	return nil
}

func readMemberReady(reader io.Reader) error {
	const prefix = "ready "
	var line [64]byte
	for i := range line {
		if _, err := io.ReadFull(reader, line[i:i+1]); err != nil {
			return err
		}
		if i < len(prefix) && line[i] != prefix[i] {
			break
		}
		if line[i] == '\n' {
			value := strings.TrimSpace(string(line[len(prefix):i]))
			pid, err := strconv.ParseUint(value, 10, 32)
			if err == nil && pid > 0 {
				return nil
			}
			break
		}
	}
	return errors.New("the supervisor returned invalid readiness")
}
