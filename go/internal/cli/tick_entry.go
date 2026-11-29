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

var errTickOutput = errors.New("Could not write clock output.")

func runTick(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		code, message, status := tick.Failure(err)
		return publish(stdout, stderr, bindingFailure(code, message, status), inv.json)
	}
	executable, err := os.Executable()
	if err != nil {
		return fail(err)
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
		if publish(stdout, stderr, clockReport{value: report, fields: fields}, inv.json) != 0 {
			return errTickOutput
		}
		return nil
	})
	if errors.Is(err, errTickOutput) {
		return 1
	}
	if err != nil {
		return fail(err)
	}
	if !complete {
		return 1
	}
	return 0
}
