package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tick"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

type clockOutputError struct{ error }

func (e clockOutputError) Unwrap() error { return e.error }

func publishTickFailure(stdout, stderr io.Writer, asJSON bool, err error) int {
	var outputErr clockOutputError
	if errors.As(err, &outputErr) {
		return publish(stdout, stderr, bindingFailure("TICK_IO", "Tick I/O failed: "+outputErr.Error(), 1), asJSON)
	}
	code, message, status := tick.Failure(err)
	return publish(stdout, stderr, bindingFailure(code, message, status), asJSON)
}

func runTick(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	executable, err := os.Executable()
	if err != nil {
		return publishTickFailure(stdout, stderr, inv.json, err)
	}
	ctx, stop := interrupt.NotifyTermination(ctx)
	defer stop()
	complete, err := tick.Run(ctx, root, tick.RunOptions{
		Executable: executable, Build: Version, Foreground: len(inv.path) == 2,
		WorkspaceCapture: api.SupportsOperation("workspace.capture"),
	}, func(report tick.MinuteReport) error {
		fields := []clistyle.DetailField{
			{Label: "accepted", Value: strconv.FormatUint(report.Jobs.Accepted, 10)},
			{Label: "recovered", Value: strconv.FormatUint(report.Jobs.Recovered, 10)},
			{Label: "held", Value: strconv.FormatUint(report.Jobs.Held, 10)},
			{Label: "complete", Value: strconv.FormatBool(report.Complete)},
			{Label: "Digest", Value: report.Digest.State},
		}
		return (clockReport{value: report, fields: fields}).write(stdout, inv.json)
	})
	if err != nil {
		return publishTickFailure(stdout, stderr, inv.json, err)
	}
	if !complete {
		return 1
	}
	return 0
}
