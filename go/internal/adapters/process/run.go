//go:build darwin || linux

package process

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Runner executes bounded foreground captures in invocation-owned groups.
type Runner struct {
	underSupervisor bool
	// ReapWait bounds reaping a killed child or waiting for a recorded group
	// after its leader exits. Zero means one second.
	ReapWait time.Duration
	// RecordGroup receives zero before launch and the child's group ID after
	// launch. A recording error prevents launch or stops the started child.
	RecordGroup func(context.Context, int) error
}

// SupervisedProbes keeps bounded leaf probes inside a worker's outer owned
// group. A local timeout signals the exact leaf while the outer parent can
// still clean up the entire group if it loses the worker.
func SupervisedProbes() (Runner, error) {
	if !sys.OwnsProcessGroup() {
		return Runner{}, errors.New("probe worker does not own its process group")
	}
	return Runner{underSupervisor: true}, nil
}

// AbortSupervisedWorker stops only the group rooted at the current worker.
// The live leader pins the group ID, and an inherited group is refused.
func AbortSupervisedWorker() error {
	if !sys.OwnsProcessGroup() {
		return errors.New("probe worker does not own its process group")
	}
	return sys.KillChildGroup(os.Getpid())
}

var _ ports.Process = Runner{}

// ForegroundExit converts a completed foreground wait to the shell's exit
// status. An error without a completed wait returns the generic failure code.
func ForegroundExit(err error) int {
	if err == nil {
		return 0
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if code, ok := sys.ForegroundExitStatus(exit.ProcessState); ok {
			return code
		}
	}
	return 1
}

// NativeProcessStarts provides the local runtime observer with kernel evidence.
func (Runner) NativeProcessStarts(ctx context.Context, pids []int) ([]sys.ProcessStart, bool) {
	return sys.ReadProcessStarts(ctx, pids)
}

// NativeProcessName is native CommandRunner::process_name (process.rs): the
// command name exactly as `ps -o comm=` prints it. The production runner always
// answers natively, so it never falls back to ps (#7366, #7368).
func (Runner) NativeProcessName(ctx context.Context, pid int) (string, sys.ArgsStatus) {
	if ctx.Err() != nil {
		return "", sys.ArgsUnreadable
	}
	name, status := sys.ProcessCommName(pid)
	if ctx.Err() != nil {
		return "", sys.ArgsUnreadable
	}
	return name, status
}

// NativeProcessArgv is native CommandRunner::process_argv (process.rs): the
// argument vector `ps -o args=` joins with spaces, always answered natively.
func (Runner) NativeProcessArgv(ctx context.Context, pid int) ([]string, sys.ArgsStatus) {
	if ctx.Err() != nil {
		return nil, sys.ArgsUnreadable
	}
	argv, status := sys.ProcessArgv(pid)
	if ctx.Err() != nil {
		return nil, sys.ArgsUnreadable
	}
	return argv, status
}

// ErrOutputLimit means the child exceeded its byte budget on one stream.
var ErrOutputLimit = errors.New("child output limit exceeded")

// ErrChildCleanupUnconfirmed means a started child could not be reliably
// stopped or reaped. The original run and cleanup errors remain in the chain.
var ErrChildCleanupUnconfirmed = errors.New("child cleanup unconfirmed")

// ErrChildNotStarted classifies an operating-system refusal to start a child.
var ErrChildNotStarted = errors.New("child did not start")

// GroupGone reports that no process is left in the group that pid led.
func GroupGone(pid int) bool { return pid > 0 && sys.ChildGroupGone(pid) }

// After reaping the leader, only observe the group. Its ID may be reused.
func waitGroupGone(group int, within time.Duration) bool {
	if GroupGone(group) {
		return true
	}
	deadline := time.NewTimer(within)
	defer deadline.Stop()
	retry := time.NewTicker(25 * time.Millisecond)
	defer retry.Stop()
	for {
		select {
		case <-deadline.C:
			return GroupGone(group)
		case <-retry.C:
			if GroupGone(group) {
				return true
			}
		}
	}
}

// ExecPermissionErrno identifies the exact OS permission cause, if present.
func ExecPermissionErrno(err error) string {
	return sys.ExecPermissionErrno(err)
}

// childInput makes small requests and EOF available at exec, so a short-lived
// hook need not wait for a writer goroutine to be scheduled. An empty pipe
// holds at least POSIX's minimum PIPE_BUF. Stream larger requests after Start
// so a child that writes before reading cannot deadlock us.
func childInput(data []byte) (*os.File, *os.File, error) {
	const pipeMin = 512
	reader, writer, err := os.Pipe()
	if err != nil || len(data) > pipeMin {
		return reader, writer, err
	}
	_, err = writer.Write(data)
	if closeErr := writer.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = reader.Close()
		return nil, nil, err
	}
	return reader, nil, nil
}

func (r Runner) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	if !filepath.IsAbs(spec.Path) {
		return ports.Bounded{}, errors.New("child executable must be absolute")
	}
	if spec.Dir != "" && !filepath.IsAbs(spec.Dir) {
		return ports.Bounded{}, errors.New("child working directory must be absolute")
	}
	if spec.Timeout <= 0 || spec.MaxOut < 0 || spec.MaxStderr < 0 {
		return ports.Bounded{}, errors.New("child requires a positive timeout and a nonnegative output limit")
	}
	ctx, cancel := context.WithTimeout(ctx, spec.Timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return ports.Bounded{}, err
	}

	cmd := exec.Command(spec.Path, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	if cmd.Env == nil {
		cmd.Env = []string{}
	}
	if !r.underSupervisor {
		sys.OwnProcessGroup(cmd)
	}

	// With direct descriptors, Go does not create internal copy workers or
	// own the pipes. Keep the child unreaped until all pipe observations end.
	stdin, input, err := childInput(spec.Stdin)
	if err != nil {
		return ports.Bounded{}, err
	}
	if input != nil {
		defer input.Close()
	}
	defer stdin.Close()
	stdout, childOut, err := os.Pipe()
	if err != nil {
		return ports.Bounded{}, err
	}
	defer stdout.Close()
	defer childOut.Close()
	stderr, childErr, err := os.Pipe()
	if err != nil {
		return ports.Bounded{}, err
	}
	defer stderr.Close()
	defer childErr.Close()

	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, childOut, childErr
	if err := ctx.Err(); err != nil {
		return ports.Bounded{}, err
	}
	if r.RecordGroup != nil && !r.underSupervisor {
		if err := r.RecordGroup(ctx, 0); err != nil {
			return ports.Bounded{}, fmt.Errorf("%w: %w", ErrChildNotStarted, err)
		}
		if err := ctx.Err(); err != nil {
			return ports.Bounded{}, err
		}
	}
	if err := cmd.Start(); err != nil {
		return ports.Bounded{}, fmt.Errorf("start child: %w: %w", ErrChildNotStarted, err)
	}
	_ = stdin.Close()
	_ = childOut.Close()
	_ = childErr.Close()
	if r.RecordGroup != nil && !r.underSupervisor {
		if err := r.RecordGroup(ctx, cmd.Process.Pid); err != nil {
			return ports.Bounded{}, r.stop(cmd.Process, err)
		}
	}

	var inputDone <-chan struct{}
	if input != nil {
		done := make(chan struct{})
		inputDone = done
		go func() {
			defer close(done)
			defer input.Close()
			// A child may finish without reading all of its input.
			_, _ = io.Copy(input, bytes.NewReader(spec.Stdin))
		}()
	}
	out := readStream(stdout, "stdout", spec.MaxOut, nil, ctx)
	stderrLimit := spec.MaxStderr
	if stderrLimit == 0 {
		stderrLimit = spec.MaxOut
	}
	diagnostics := readStream(stderr, "stderr", stderrLimit, spec.ObserveStderr, ctx)
	var result ports.Bounded
	for out != nil || diagnostics != nil || inputDone != nil {
		select {
		case <-inputDone:
			inputDone = nil
		case <-ctx.Done():
			return ports.Bounded{}, r.stop(cmd.Process, ctx.Err())
		case stream := <-out:
			if stream.err != nil {
				return ports.Bounded{Truncated: errors.Is(stream.err, ErrOutputLimit)}, r.stop(cmd.Process, stream.err)
			}
			result.Stdout = stream.data
			out = nil
		case stream := <-diagnostics:
			if stream.err != nil {
				return ports.Bounded{Truncated: errors.Is(stream.err, ErrOutputLimit)}, r.stop(cmd.Process, stream.err)
			}
			result.Stderr = stream.data
			diagnostics = nil
		}
	}

	group := cmd.Process.Pid // WaitChildResult releases the process handle.
	value, signaled, err := sys.WaitChildResult(ctx, cmd.Process)
	result.ExitCode = value
	if signaled {
		result.ExitCode, result.Signal = -1, value
	}
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return ports.Bounded{}, r.stop(cmd.Process, err)
		}
		// A failed wait no longer proves ownership of the numeric group ID.
		_ = cmd.Process.Release()
		return ports.Bounded{}, fmt.Errorf("%w: wait for child: %w", ErrChildCleanupUnconfirmed, err)
	}
	// A completed leader may have left a descendant with closed streams.
	// Do not let a later step overwrite evidence for that group.
	if r.RecordGroup != nil && !r.underSupervisor && !waitGroupGone(group, cmp.Or(r.ReapWait, time.Second)) {
		return ports.Bounded{}, ErrChildCleanupUnconfirmed
	}
	return result, nil
}

type streamResult struct {
	data []byte
	err  error
}

func readStream(reader *os.File, name string, limit int, observe func([]byte), ctx context.Context) <-chan streamResult {
	done := make(chan streamResult, 1)
	go func() {
		capped := &io.LimitedReader{R: reader, N: int64(limit)}
		var source io.Reader = capped
		if observe != nil {
			source = observedStream{source: capped, ctx: ctx, observe: observe}
		}
		data, err := io.ReadAll(source)
		if err == nil && capped.N == 0 {
			var extra [1]byte
			n, readErr := reader.Read(extra[:])
			if n != 0 {
				err = ErrOutputLimit
			} else if readErr != io.EOF {
				err = readErr
			}
		}
		if err != nil {
			done <- streamResult{err: fmt.Errorf("%s: %w", name, err)}
			return
		}
		done <- streamResult{data: data}
	}()
	return done
}

// Observations run on the reader, never on the goroutine responsible for
// enforcing the deadline and reaping the child. Only in-budget bytes arrive.
type observedStream struct {
	source  io.Reader
	ctx     context.Context
	observe func([]byte)
}

func (s observedStream) Read(p []byte) (int, error) {
	n, err := s.source.Read(p)
	if n != 0 && s.ctx.Err() == nil {
		s.observe(p[:n:n])
	}
	return n, err
}

func (r Runner) stop(child *os.Process, cause error) error {
	pid := child.Pid
	var signalErr error
	if r.underSupervisor {
		signalErr = child.Kill()
		if errors.Is(signalErr, os.ErrProcessDone) {
			signalErr = nil
		}
	} else {
		signalErr = sys.KillChildGroup(pid)
	}
	ctx, cancel := context.WithTimeout(context.Background(), cmp.Or(r.ReapWait, time.Second))
	defer cancel()
	_, waitErr := sys.WaitChild(ctx, child)
	if errors.Is(waitErr, context.DeadlineExceeded) {
		// Keep a single reaper even if the exited child is not yet waitable.
		go func() { _, _ = child.Wait() }()
	} else if waitErr != nil {
		_ = child.Release()
	}
	// Darwin can deny a signal to a group containing only zombies.
	if !r.underSupervisor && waitErr == nil && errors.Is(signalErr, os.ErrPermission) && sys.ChildGroupGone(pid) {
		signalErr = nil
	}
	if cleanupErr := errors.Join(signalErr, waitErr); cleanupErr != nil {
		return errors.Join(cause, fmt.Errorf("%w: %w", ErrChildCleanupUnconfirmed, cleanupErr))
	}
	return cause
}
