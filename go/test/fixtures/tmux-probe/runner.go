package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type observedRunner struct {
	process.Runner
	root, socket, tmuxPath string
	count                  int
	diagnostic             bool
	last                   object
}

func (r *observedRunner) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	if spec.Path == r.tmuxPath {
		socket := r.socket
		explicit := false
		for index, arg := range spec.Args {
			if arg == "-S" && index+1 < len(spec.Args) {
				socket = spec.Args[index+1]
				explicit = true
				break
			}
			if !strings.HasPrefix(arg, "-") {
				break
			}
		}
		if err := verifySocket(socket, r.root); err != nil {
			return ports.Bounded{}, err
		}
		// The TS fixture wrapper already pins bare tmux reads to its -S
		// socket. Pin here as well before dropping inherited caller claims.
		if !explicit {
			spec.Args = append([]string{"-S", socket}, spec.Args...)
		}
		var env []string
		for _, entry := range spec.Env {
			if !strings.HasPrefix(entry, "TMUX=") && !strings.HasPrefix(entry, "TMUX_PANE=") {
				env = append(env, entry)
			}
		}
		spec.Env = env
	}
	r.count++
	started := time.Now()
	out, err := r.Runner.Run(ctx, spec)
	if r.diagnostic {
		r.last = commandDiagnostic(spec, started, out, err)
	}
	return out, err
}

func verifySocket(socket, root string) error {
	if !filepath.IsAbs(socket) || !filepath.IsAbs(root) || filepath.Clean(socket) != socket ||
		!strings.HasPrefix(filepath.Base(socket), "tmt-e2e-") {
		return errors.New("tmux probe requires a private E2E socket")
	}
	directory := filepath.Dir(socket)
	if filepath.Base(directory) != "tmux-"+strconv.Itoa(os.Getuid()) {
		return errors.New("tmux probe refused an unowned socket directory")
	}
	privateRoot := filepath.Dir(directory)
	if !strings.HasPrefix(filepath.Base(privateRoot), "te2e-") || filepath.Dir(privateRoot) != filepath.Dir(root) {
		return errors.New("tmux probe refused a socket outside the fixture namespace")
	}
	// A dead peer's paths can be absent; reject existing symlinks before
	// dispatch, and rely on the E2E wrapper's exact socket registry too.
	for _, path := range []string{privateRoot, directory, socket} {
		info, err := os.Lstat(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			return errors.New("tmux probe refused a symlink socket path")
		}
	}
	return nil
}

func commandDiagnostic(spec ports.ProcessSpec, started time.Time, out ports.Bounded, err error) object {
	var failure, code, signal, rawError any
	available := err == nil || out.Stdout != nil || out.Stderr != nil
	if err == nil && out.Signal > 0 {
		failure, signal = "exit", out.Signal
	} else if err == nil && out.ExitCode != 0 {
		failure, code = "exit", out.ExitCode
	} else if err != nil {
		switch {
		case errors.Is(err, process.ErrChildNotStarted):
			failure = "spawn"
		case errors.Is(err, context.DeadlineExceeded):
			failure = "timeout"
		case errors.Is(err, process.ErrOutputLimit):
			failure = "output_limit"
		default:
			failure = "io"
		}
		if number, _, ok := process.ErrorNumber(err); ok {
			rawError = number
		}
	}
	argsTruncated := len(spec.Args) > 16
	args := make([]string, 0, min(16, len(spec.Args)))
	for _, arg := range spec.Args[:min(16, len(spec.Args))] {
		argsTruncated = argsTruncated || len(arg) > 256
		args = append(args, bounded(arg, 256))
	}
	stdout, stderr := string(out.Stdout), string(out.Stderr)
	return object{"program": bounded(spec.Path, 256), "args": args, "argsTruncated": argsTruncated,
		"budgetMs": float64(spec.Timeout) / float64(time.Millisecond), "elapsedMs": float64(time.Since(started)) / float64(time.Millisecond),
		"outputLimitBytes": spec.MaxOut, "commandFailure": failure, "exitCode": code, "signal": signal, "rawOsError": rawError,
		"cleanupFailed": errors.Is(err, process.ErrChildCleanupUnconfirmed), "outputAvailable": available,
		"stdout": bounded(stdout, 4096), "stderr": bounded(stderr, 4096),
		"stdoutBytes": len(stdout), "stderrBytes": len(stderr), "outputTruncated": len(stdout) > 4096 || len(stderr) > 4096}
}

func bounded(text string, limit int) string {
	return strings.ToValidUTF8(text[:min(limit, len(text))], "\uFFFD")
}
