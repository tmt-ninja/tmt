//go:build unix

// Command provider-script-fixture is a provider-shaped parent for model-free
// interpreted acceptance peers, ported from native's
// tmt-adapters/examples/provider-script-fixture.rs. It runs the absolute
// TMT_TEST_PROVIDER_INTERPRETER with the literal arguments left after the
// managed launch options, forwards catchable TERM/INT/HUP to it, reaps it
// and exits with its status (128+signal when a signal ended it). The
// acceptance world owns cleanup after uncatchable parent death and must
// assert that no child remains; this fixture cannot catch KILL.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/test/fixtures/internal/launchopts"
)

func main() {
	code, err := launch(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "provider-script-fixture: %v\n", err)
		os.Exit(1)
	}
	os.Exit(code)
}

func launch(args []string) (int, error) {
	interpreter := os.Getenv("TMT_TEST_PROVIDER_INTERPRETER")
	if interpreter == "" {
		return 0, errors.New("TMT_TEST_PROVIDER_INTERPRETER must name an absolute interpreter")
	}
	if !filepath.IsAbs(interpreter) {
		return 0, errors.New("TMT_TEST_PROVIDER_INTERPRETER must be absolute")
	}
	args, err := launchopts.Scripted(args)
	if err != nil {
		return 0, err
	}
	command := exec.Command(interpreter, args...)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	return run(command)
}

// run starts command and forwards TERM, INT and HUP to it until it is
// reaped. The signals are held from before the start, so one that arrives
// while the child starts is forwarded once its PID is known.
func run(command *exec.Cmd) (int, error) {
	held := process.HoldChildSignals(os.Interrupt)
	defer held.Release()
	if err := command.Start(); err != nil {
		return 0, err
	}
	held.Forward(command.Process)
	err := command.Wait()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return 0, err
	}
	return process.ForegroundExit(err), nil
}
