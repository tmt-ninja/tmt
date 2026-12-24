package invoke

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Bounded, waited byte capture of one child: a port of tmt-invoke
// process.rs. Nonzero exits are data. A started failure in a new group
// terminates and reaps that group within a one-second cleanup budget; an
// inherited group leaves cleanup to the caller. Termination establishes no
// rollback and never retries.

const (
	pulse   = 20 * time.Millisecond
	cleanup = time.Second
)

// ProcessGroup selects the owner of termination after a started failure.
type ProcessGroup uint8

const (
	// NewGroup starts a fresh group that Run terminates and reaps on failure.
	NewGroup ProcessGroup = iota
	// InheritCallerGroup stays in the caller's group; the caller supervises.
	InheritCallerGroup
)

// EnvironmentKind is how a child's environment is derived.
type EnvironmentKind uint8

const (
	// InheritEnvironment keeps the caller's complete environment.
	InheritEnvironment EnvironmentKind = iota
	// InheritWith adds or replaces child-only values.
	InheritWith
	// ClearAllowlist copies only the named variables from the caller.
	ClearAllowlist
)

// Environment is a child's environment policy.
type Environment struct {
	Kind   EnvironmentKind
	Values [][2]string
	Names  []string
}

// LaunchOptions are applied to the child before exec.
type LaunchOptions struct {
	// Lifetime is a borrowed lease retained by the child across exec. This
	// fences a successor even if the supervising process dies during a call.
	// The fence covers that call only: a Core child runs RetainForCallOnly
	// before it starts anything, so a process it leaves running never holds it.
	Lifetime *os.File
	// Dir is an absolute working directory, or "" to inherit.
	Dir         string
	Environment Environment
	Group       ProcessGroup
}

// RetainForCallOnly keeps every descriptor this process inherited above
// stderr, including a Lifetime lease, open for its own run while no process
// it starts inherits one. The CLI entry calls it before anything else.
func RetainForCallOnly() { sys.CloseInheritedOnExec() }

// Request is one bounded invocation.
type Request struct {
	Program  string
	Args     []string
	Input    []byte
	Deadline time.Time
	// MaxStreamBytes bounds stdout and stderr each; zero permits no output.
	MaxStreamBytes int
	Launch         LaunchOptions
}

// ExitStatus is a reaped child's exit code or terminating signal.
type ExitStatus struct {
	Code     int
	Signal   int
	Signaled bool
}

// Success is a zero exit without a signal.
func (s ExitStatus) Success() bool { return !s.Signaled && s.Code == 0 }

// Output is a completed child.
type Output struct {
	Status ExitStatus
	Stdout []byte
	Stderr []byte
}

// FailureKind classifies an invocation failure.
type FailureKind uint8

const (
	FailureSpawn FailureKind = iota
	FailureDeadline
	FailureInterrupted
	FailureOutputLimit
	FailureIO
)

// Stream names a captured stream.
type Stream uint8

const (
	Stdout Stream = iota
	Stderr
)

// Phase names where an I/O failure happened.
type Phase uint8

const (
	PhaseOpenPipes Phase = iota
	PhaseCommunicate
	PhaseWait
)

// CleanupState reports what happened to a started child after a failure.
type CleanupState uint8

const (
	CleanupNotStarted CleanupState = iota
	CleanupConfirmed
	// CleanupCallerOwned: the child started in an inherited group.
	CleanupCallerOwned
	CleanupUnconfirmed
)

// Error is an invocation failure.
type Error struct {
	Kind FailureKind
	// Stream is set for FailureOutputLimit, Phase for FailureIO.
	Stream     Stream
	Phase      Phase
	Cause      error
	Cleanup    CleanupState
	CleanupErr error
	// Ended is set when a killed child took longer than the cleanup budget to
	// end. It reaps that child if it has ended by now and reports whether its
	// cleanup is confirmed after all. One caller at a time may ask.
	Ended func() bool
}

func (e *Error) Error() string {
	text := "Invocation failed: " + e.kindText()
	if e.Cleanup == CleanupUnconfirmed {
		text += " (cleanup unconfirmed; outcome unknown)"
	}
	return text
}

func (e *Error) Unwrap() error { return e.Cause }

func (e *Error) kindText() string {
	switch e.Kind {
	case FailureSpawn:
		return "Spawn"
	case FailureDeadline:
		return "Deadline"
	case FailureInterrupted:
		return "Interrupted"
	case FailureOutputLimit:
		return fmt.Sprintf("OutputLimit(%s)", [...]string{"Stdout", "Stderr"}[e.Stream])
	}
	return fmt.Sprintf("Io(%s)", [...]string{"OpenPipes", "Communicate", "Wait"}[e.Phase])
}

func failure(kind FailureKind, cause error) *Error { return &Error{Kind: kind, Cause: cause} }

// budget is the time left before the deadline, or the reason none is left.
func budget(deadline time.Time, stopped bool) (time.Duration, *Error) {
	if stopped {
		return 0, failure(FailureInterrupted, nil)
	}
	left := time.Until(deadline)
	if left <= 0 {
		return 0, failure(FailureDeadline, nil)
	}
	return left, nil
}

// Run captures one child. stop, when not nil, interrupts the invocation.
func Run(request Request, stop func() bool) (*Output, *Error) {
	stopped := func() bool { return stop != nil && stop() }
	if _, err := budget(request.Deadline, stopped()); err != nil {
		return nil, err
	}
	c, err := startChild(request.Program, request.Args, request.Launch)
	if err != nil {
		return nil, err
	}
	output, err := c.observe(request.Input, request.Deadline, request.MaxStreamBytes, stopped)
	if err != nil {
		c.cleanup(err, cleanup)
		return nil, err
	}
	return output, nil
}

// child is a started process and the parent's ends of its pipes.
type child struct {
	cmd    *exec.Cmd
	stdin  *os.File
	stdout *os.File
	stderr *os.File
	group  ProcessGroup
	reaped bool
	// terminating is set by Terminate until its second group signal is sent.
	terminating bool
}

// terminateStragglers sends one more SIGTERM to an owned group whose leader
// has exited while a member still holds a pipe. A shell can fork a child just
// after it received the group's first signal; that child never got it
// (#8542). Only the unreaped leader keeps the group ID from being reused.
func (c *child) terminateStragglers() {
	if !c.terminating || c.group != NewGroup || c.reaped || !sys.ChildExitedUnreaped(c.cmd.Process.Pid) {
		return
	}
	c.terminating = false
	_ = sys.TerminateChildGroup(c.cmd.Process.Pid)
}

func environment(policy Environment) []string {
	switch policy.Kind {
	case InheritWith:
		values := make([]string, 0, len(policy.Values))
		for _, pair := range policy.Values {
			values = append(values, pair[0]+"="+pair[1])
		}
		return OverlayEnv(os.Environ(), values)
	case ClearAllowlist:
		var env []string
		for _, name := range policy.Names {
			if value, ok := LookupEnv(name); ok {
				env = append(env, name+"="+value)
			}
		}
		return append([]string{}, env...)
	}
	return nil
}

// startChild starts program with its three streams piped to the parent.
func startChild(program string, args []string, launch LaunchOptions) (*child, *Error) {
	cmd := exec.Command(program, args...)
	if launch.Lifetime != nil {
		cmd.ExtraFiles = []*os.File{launch.Lifetime}
	}
	if launch.Dir != "" {
		if !filepath.IsAbs(launch.Dir) {
			return nil, failure(FailureSpawn, errors.New("child working directory must be absolute"))
		}
		cmd.Dir = launch.Dir
	}
	if env := environment(launch.Environment); env != nil || launch.Environment.Kind == ClearAllowlist {
		cmd.Env = env
		if cmd.Env == nil {
			cmd.Env = []string{}
		}
	}
	if launch.Group == NewGroup {
		sys.OwnProcessGroup(cmd)
	}
	var parent, childEnds []*os.File
	closeAll := func(files []*os.File) {
		for _, f := range files {
			_ = f.Close()
		}
	}
	for i := 0; i < 3; i++ {
		r, w, err := os.Pipe()
		if err != nil {
			closeAll(parent)
			closeAll(childEnds)
			return nil, failure(FailureSpawn, err)
		}
		if i == 0 {
			parent, childEnds = append(parent, w), append(childEnds, r)
		} else {
			parent, childEnds = append(parent, r), append(childEnds, w)
		}
	}
	// A writable pipe may have room for only part of a request. Never
	// block inside a transfer while the other pipes need draining.
	for _, f := range parent {
		if err := sys.NonblockingPipe(f); err != nil {
			closeAll(parent)
			closeAll(childEnds)
			return nil, &Error{Kind: FailureIO, Phase: PhaseOpenPipes, Cause: err}
		}
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = childEnds[0], childEnds[1], childEnds[2]
	err := cmd.Start()
	closeAll(childEnds)
	if err != nil {
		closeAll(parent)
		return nil, failure(FailureSpawn, err)
	}
	return &child{cmd: cmd, stdin: parent[0], stdout: parent[1], stderr: parent[2], group: launch.Group}, nil
}

// waitPipes bounds only the time to recheck cancellation. A ready pipe
// wakes the caller immediately, even when all other streams are quiet.
func waitPipes(stdin, stdout, stderr *os.File, left time.Duration) (sys.PipeReadiness, *Error) {
	ready, err := sys.PollChildPipes(stdin, stdout, stderr, min(left, pulse))
	if err != nil && !errors.Is(err, sys.ErrStdioInterrupted) {
		return ready, ioFailure(err)
	}
	return ready, nil
}

// capped is one stream's bounded capture.
type capped struct {
	file     *os.File
	bytes    []byte
	limit    int
	exceeded bool
	err      error
}

// read drains one ready chunk so neither busy output starves the other.
func (c *capped) read(buffer []byte) {
	n, retry, err := sys.StdioRead(c.file, buffer)
	if retry {
		return
	}
	if n > 0 {
		if n > c.limit-len(c.bytes) {
			c.exceeded = true
			return
		}
		c.bytes = append(c.bytes, buffer[:n]...)
	}
	switch {
	case err != nil:
		c.err, c.file = err, nil
	case n == 0:
		c.file = nil
	}
}

// observe writes the input and reads both streams to their end in one
// readiness loop, then waits for the child, all within the deadline.
func (c *child) observe(input []byte, deadline time.Time, limit int, stopped func() bool) (*Output, *Error) {
	out := &capped{file: c.stdout, limit: limit}
	errs := &capped{file: c.stderr, limit: limit}
	buffer := make([]byte, 64*1024)
	stdin := c.stdin
	if stdin != nil && len(input) == 0 {
		_ = stdin.Close()
		stdin = nil
	}
	for stdin != nil || out.file != nil || errs.file != nil {
		left, err := budget(deadline, stopped())
		if err != nil {
			return nil, err
		}
		ready, err := waitPipes(stdin, out.file, errs.file, left)
		if err != nil {
			return nil, err
		}
		c.terminateStragglers()
		if ready.Stdin {
			n, _, writeErr := sys.StdioWrite(stdin, input)
			input = input[n:]
			// A child that stops reading is not an error: the write ends with it.
			if writeErr != nil || len(input) == 0 {
				_ = stdin.Close()
				stdin = nil
			}
		}
		if ready.Stdout {
			out.read(buffer)
		}
		if ready.Stderr {
			errs.read(buffer)
		}
		if out.exceeded || errs.exceeded {
			stream := Stdout
			if !out.exceeded {
				stream = Stderr
			}
			return nil, &Error{Kind: FailureOutputLimit, Stream: stream, Cause: errors.New("output bound exceeded")}
		}
	}
	_ = c.stdout.Close()
	_ = c.stderr.Close()
	if out.err != nil || errs.err != nil {
		return nil, &Error{Kind: FailureIO, Phase: PhaseCommunicate, Cause: errors.Join(out.err, errs.err)}
	}
	for {
		left, err := budget(deadline, stopped())
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), min(left, pulse))
		value, signaled, waitErr := sys.WaitChildResult(ctx, c.cmd.Process)
		cancel()
		if waitErr == nil {
			c.reaped = true
			status := ExitStatus{Code: value}
			if signaled {
				status = ExitStatus{Signal: value, Signaled: true}
			}
			return &Output{Status: status, Stdout: out.bytes, Stderr: errs.bytes}, nil
		}
		if !errors.Is(waitErr, context.DeadlineExceeded) {
			return nil, &Error{Kind: FailureIO, Phase: PhaseWait, Cause: waitErr}
		}
	}
}

// cleanup kills an owned group and confirms its end within the budget; an
// inherited group is the caller's. It records on failed what it could confirm,
// and failed.Ended can still confirm what a slow machine ends later.
func (c *child) cleanup(failed *Error, budget time.Duration) {
	_ = c.stdin.Close()
	_ = c.stdout.Close()
	_ = c.stderr.Close()
	if c.reaped {
		failed.Cleanup = CleanupConfirmed
		return
	}
	pid := c.cmd.Process.Pid
	if c.group == InheritCallerGroup {
		_ = c.cmd.Process.Release()
		failed.Cleanup = CleanupCallerOwned
		return
	}
	killErr := sys.KillChildGroup(pid)
	if err := c.confirmEnd(pid, killErr, budget); err != nil {
		failed.Cleanup, failed.CleanupErr = CleanupUnconfirmed, err
		failed.Ended = func() bool { return c.confirmEnd(pid, killErr, pulse) == nil }
		return
	}
	failed.Cleanup = CleanupConfirmed
}

// confirmEnd reaps the leader of a killed group and judges the group. Darwin
// denies a signal to a group that has only zombies, and still shows such a
// group for some milliseconds after its leader was reaped.
func (c *child) confirmEnd(pid int, killErr error, budget time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	if !c.reaped {
		if _, _, err := sys.WaitChildResult(ctx, c.cmd.Process); errors.Is(err, context.DeadlineExceeded) {
			return errors.New("child could not be reaped")
		} else if err != nil {
			return err
		}
		c.reaped = true
	}
	for killErr != nil && !(errors.Is(killErr, fs.ErrPermission) && sys.ChildGroupGone(pid)) {
		if !errors.Is(killErr, fs.ErrPermission) || ctx.Err() != nil {
			return killErr
		}
		time.Sleep(time.Millisecond)
	}
	return nil
}
