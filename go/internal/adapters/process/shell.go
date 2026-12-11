//go:build darwin || linux

package process

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

type ShellStream uint8

const (
	ShellStdout ShellStream = iota
	ShellStderr
)

const shellPollSlice = 50 * time.Millisecond

type ShellResult struct {
	Stdout, Stderr                 []byte
	ExitCode, Signal               *int32
	TimedOut, Truncated, Cancelled bool
}

type ShellObserver func(context.Context, ShellStream, []byte, time.Time) error

// ShellProgressError keeps publication failure distinct from cancellation so
// a caller can close the framed session after an incomplete output frame.
type ShellProgressError struct{ Cause error }

func (e *ShellProgressError) Error() string { return e.Cause.Error() }
func (e *ShellProgressError) Unwrap() error { return e.Cause }

// RunShell captures ordinary shell output under a shared byte limit. It owns
// the group until the sole wait and treats cancellation, timeout and truncation
// as distinct completed observations only after cleanup succeeds.
func RunShell(ctx context.Context, command, dir string, lifetime *os.File,
	timeout time.Duration, maxOutput int, publish ShellObserver) (ShellResult, error) {
	var result ShellResult
	if !filepath.IsAbs(dir) || timeout <= 0 || maxOutput < 0 {
		return result, ErrChildNotStarted
	}
	signals, reset := interrupt.NotifyTermination(ctx)
	defer reset()
	live, stop := watchShellLifeline(signals, lifetime)
	defer stop()
	if live.Err() != nil {
		result.Cancelled = true
		return result, nil
	}

	shell := os.Getenv("SHELL")
	if !filepath.IsAbs(shell) {
		shell = "/bin/sh"
	}
	cmd := exec.Command(shell, "-c", command)
	cmd.Dir = dir
	cmd.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return key == "TMUX" || key == "TMUX_PANE"
	})
	sys.OwnProcessGroup(cmd)
	out, childOut, err := os.Pipe()
	if err != nil {
		return result, fmt.Errorf("%w: %w", ErrChildNotStarted, err)
	}
	defer out.Close()
	defer childOut.Close()
	stderr, childErr, err := os.Pipe()
	if err != nil {
		return result, fmt.Errorf("%w: %w", ErrChildNotStarted, err)
	}
	defer stderr.Close()
	defer childErr.Close()
	cmd.Stdout, cmd.Stderr = childOut, childErr
	run, cancel := context.WithTimeout(live, timeout)
	defer cancel()
	if live.Err() != nil {
		result.Cancelled = true
		return result, nil
	}
	if err := cmd.Start(); err != nil {
		return result, fmt.Errorf("%w: %w", ErrChildNotStarted, err)
	}
	_ = childOut.Close()
	_ = childErr.Close()

	err = captureShell(run, [2]*os.File{out, stderr}, maxOutput, publish, &result)
	if live.Err() != nil || result.Truncated || run.Err() != nil || err != nil {
		result.Cancelled = live.Err() != nil
		result.TimedOut = !result.Cancelled && !result.Truncated && errors.Is(run.Err(), context.DeadlineExceeded)
		var progress *ShellProgressError
		if (result.Cancelled || result.TimedOut) && !errors.As(err, &progress) {
			err = nil
		}
		return result, (Runner{}).stop(cmd.Process, err)
	}
	exit, signaled, err := sys.WaitChildResult(run, cmd.Process)
	switch {
	case err == nil:
		value := int32(exit)
		if signaled {
			result.Signal = &value
		} else {
			result.ExitCode = &value
		}
		return result, nil
	case run.Err() != nil:
		result.Cancelled = live.Err() != nil
		result.TimedOut = !result.Cancelled
		return result, (Runner{}).stop(cmd.Process, nil)
	default:
		_ = cmd.Process.Release()
		return result, fmt.Errorf("%w: wait for shell: %w", ErrChildCleanupUnconfirmed, err)
	}
}

func captureShell(ctx context.Context, files [2]*os.File, remaining int,
	publish ShellObserver, result *ShellResult) error {
	deadline, _ := ctx.Deadline()
	var buf [8192]byte
	output := [2]*[]byte{&result.Stdout, &result.Stderr}
	for (files[0] != nil || files[1] != nil) && ctx.Err() == nil {
		ready, err := sys.ShellOutputReady(files[0], files[1], max(0, min(shellPollSlice, time.Until(deadline))))
		if errors.Is(err, sys.ErrStdioInterrupted) {
			continue
		}
		if err != nil {
			return err
		}
		for i, available := range ready {
			if !available {
				continue
			}
			n, retry, err := sys.StdioRead(files[i], buf[:])
			if err != nil {
				return err
			}
			if retry {
				continue
			}
			if n == 0 {
				files[i] = nil
				continue
			}
			count := min(n, remaining)
			*output[i] = append(*output[i], buf[:count]...)
			if count != 0 && publish != nil {
				if err := publish(ctx, ShellStream(i), buf[:count], deadline); err != nil {
					return &ShellProgressError{Cause: err}
				}
			}
			remaining -= count
			if count < n {
				result.Truncated = true
				return nil
			}
		}
	}
	return nil
}

func watchShellLifeline(ctx context.Context, file *os.File) (context.Context, func()) {
	live, cancel := context.WithCancel(ctx)
	if file == nil {
		return live, cancel
	}
	if sys.ShellLifelineClosed(file) {
		cancel()
		return live, cancel
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(shellPollSlice)
		defer ticker.Stop()
		for {
			select {
			case <-live.Done():
				return
			case <-ticker.C:
				if sys.ShellLifelineClosed(file) {
					cancel()
					return
				}
			}
		}
	}()
	return live, func() {
		cancel()
		<-done
	}
}
