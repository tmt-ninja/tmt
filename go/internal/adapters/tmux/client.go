package tmux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const operationTimeout = time.Second

// Client runs bounded tmux commands through the process port.
type Client struct {
	Process ports.Process
	Path    string // absolute path to the tmux client
}

// commandExit preserves a completed tmux status separately from runner failures.
type commandExit struct {
	op, diagnostic string
	status         int
}

func (e *commandExit) Error() string {
	return fmt.Sprintf("tmux %s exited with status %d: %s", e.op, e.status, e.diagnostic)
}

// IsCommandExit reports a tmux command that ran and exited non-zero, native
// TmuxFailure::Command, which a provider callback's caller snapshot retries.
func IsCommandExit(err error) bool {
	var exit *commandExit
	return errors.As(err, &exit)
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

func (c Client) runCommand(ctx context.Context, limit int, input []byte, prefix, args []string) (string, error) {
	if c.Process == nil || !filepath.IsAbs(c.Path) {
		return "", errors.New("tmux client requires a process runner and an absolute executable path")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var env []string
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "TMUX=") && !strings.HasPrefix(entry, "TMUX_PANE=") {
			env = append(env, entry)
		}
	}
	command := append(prefix, args...)
	if err := invoke.CheckTmuxTestSocket(command, env); err != nil {
		return "", err
	}
	result, err := c.Process.Run(ctx, ports.ProcessSpec{
		Path: c.Path, Args: command, Env: env,
		Stdin: input, Timeout: operationTimeout, MaxOut: limit,
	})
	if err != nil {
		return "", fmt.Errorf("tmux %s: %w", args[0], err)
	}
	if result.Truncated {
		return "", fmt.Errorf("tmux %s exceeded its output limit", args[0])
	}
	if result.ExitCode != 0 {
		return "", &commandExit{op: args[0], diagnostic: strings.TrimSpace(string(result.Stderr)), status: result.ExitCode}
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
