package cli

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func runTimerManager(ctx context.Context, program string, args []string) error {
	if program == "systemctl" {
		var found bool
		program, found = invoke.FindExecutable(program, invoke.Getenv("PATH"))
		if !found {
			return errors.New("systemctl is unavailable")
		}
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return errors.New("timer manager needs a deadline")
	}
	result, err := (process.Runner{}).Run(ctx, ports.ProcessSpec{
		Path: program, Args: args, Env: os.Environ(), Timeout: time.Until(deadline), MaxOut: 8192,
	})
	if err != nil {
		return err
	}
	if result.ExitCode != 0 || result.Truncated {
		return errors.New("timer manager did not confirm the operation")
	}
	return nil
}
