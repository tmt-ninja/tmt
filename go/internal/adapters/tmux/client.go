package tmux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// operationTimeout bounds each tmux command. Only a test build with the
// tmuxbudgetfixture tag changes it (operation_budget_fixture.go).
var operationTimeout = time.Second

// Client runs bounded tmux commands through the process port.
type Client struct {
	Process ports.Process
	Path    string // absolute path to the tmux client
	// Budget bounds each command, operationTimeout when zero. The start of a
	// member needs all its commands to answer: on a busy machine a longer wait
	// is better than a member that stays behind (#8844).
	Budget time.Duration
	// Slow, when set, names the last command that did not answer in time.
	Slow *string
}

// command is the bound of one tmux command, several that of a few in a row.
func (c Client) command() time.Duration { return max(c.Budget, operationTimeout) }
func (c Client) several() time.Duration { return max(3*c.Budget, 3*time.Second) }

// commandExit preserves a completed tmux status separately from runner failures.
type commandExit struct {
	op, diagnostic string
	status         int
	// signal is the signal that ended tmux, when status is -1.
	signal int
}

func (e *commandExit) Error() string {
	return fmt.Sprintf("tmux %s exited with status %d: %s", e.op, e.status, e.diagnostic)
}

// commandFailure is a tmux command that did not complete: native
// tmux/mod.rs run maps every runner failure (a spent deadline, a spawn or
// wait error, output over its bound) to TmuxError::command.
type commandFailure struct{ err error }

func (e *commandFailure) Error() string { return e.err.Error() }
func (e *commandFailure) Unwrap() error { return e.err }

// IsCommandFailure reports native TmuxFailure::Command, which a provider
// callback's caller snapshot retries (host.rs retryable_snapshot_error): the
// tmux command failed to run or complete, or exited non-zero. A refused
// selection or an invalid request is not a command failure.
func IsCommandFailure(err error) bool {
	var exit *commandExit
	var failure *commandFailure
	return errors.As(err, &exit) || errors.As(err, &failure)
}

// IsInterruptedProbe reports a tmux probe whose bounded execution failed.
// Native aborts its probe group on timeout, output limit, I/O failure or
// unconfirmed cleanup (process.rs:385–399).
func IsInterruptedProbe(err error) bool {
	var failure *commandFailure
	return errors.As(err, &failure) && !errors.Is(failure, process.ErrChildNotStarted)
}

func (c Client) run(ctx context.Context, socket string, limit int, input []byte, args ...string) (string, error) {
	if !validSocket(socket) {
		return "", errors.New("tmux socket must be an explicit absolute path")
	}
	return c.runCommand(ctx, limit, input, []string{"-u", "-S", socket}, args)
}

// runPaneRead allows tmux to select its default server only for these
// read-only pane queries. Callers anchor subsequent operations to its reply.
func (c Client) runPaneRead(ctx context.Context, socket string, limit int, args ...string) (string, error) {
	if socket != "" {
		return c.run(ctx, socket, limit, nil, args...)
	}
	inventory := len(args) == 4 && args[0] == "list-panes" && args[1] == "-a" && args[2] == "-F"
	display := len(args) == 5 && args[0] == "display-message" && args[1] == "-p" && args[2] == "-t"
	marked := len(args) == 6 && args[0] == "list-panes" && args[1] == "-a" &&
		args[2] == "-f" && args[3] == markedPaneFilter && args[4] == "-F"
	if !inventory && !display && !marked {
		return "", errors.New("tmux default selection is restricted to pane reads")
	}
	return c.runCommand(ctx, limit, nil, []string{"-u"}, args)
}

// clientEnvironment is this process's without the tmux it may run in.
func clientEnvironment() []string {
	var env []string
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "TMUX=") && !strings.HasPrefix(entry, "TMUX_PANE=") {
			env = append(env, entry)
		}
	}
	return env
}

func (c Client) runCommand(ctx context.Context, limit int, input []byte, prefix, args []string) (string, error) {
	return c.runCommandWithin(ctx, c.command(), limit, input, prefix, args)
}

// runCommandWithin is runCommand with its own bound, for the one command
// native gives more than operationTimeout (the required caller check).
func (c Client) runCommandWithin(ctx context.Context, timeout time.Duration, limit int, input []byte, prefix, args []string) (string, error) {
	if c.Process == nil || !filepath.IsAbs(c.Path) {
		return "", errors.New("tmux client requires a process runner and an absolute executable path")
	}
	if err := ctx.Err(); err != nil {
		return "", &commandFailure{err}
	}
	env := clientEnvironment()
	command := append(prefix, args...)
	if err := invoke.CheckTmuxTestSocket(command, env); err != nil {
		return "", err
	}
	result, err := c.Process.Run(ctx, ports.ProcessSpec{
		Path: c.Path, Args: command, Env: env,
		Stdin: input, Timeout: timeout, MaxOut: limit,
	})
	if err != nil {
		if c.Slow != nil && errors.Is(err, context.DeadlineExceeded) {
			*c.Slow = args[0]
		}
		return "", &commandFailure{fmt.Errorf("tmux %s: %w", args[0], err)}
	}
	if result.Truncated {
		return "", &commandFailure{fmt.Errorf("tmux %s exceeded its output limit: %w", args[0], process.ErrOutputLimit)}
	}
	if result.ExitCode != 0 {
		return "", &commandExit{op: args[0], diagnostic: strings.TrimSpace(string(result.Stderr)), status: result.ExitCode,
			signal: result.Signal}
	}
	return string(result.Stdout), nil
}

func validPane(id string) bool {
	return strings.HasPrefix(id, "%") && decimal(id[1:])
}

func decimal(value string) bool {
	return value != "" && strings.IndexFunc(value, func(r rune) bool { return r < '0' || r > '9' }) == -1
}

func validSocket(socket string) bool {
	return filepath.IsAbs(socket) && !strings.ContainsRune(socket, 0)
}
