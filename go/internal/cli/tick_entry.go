package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tick"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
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

func (app application) runTick(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	executable, err := os.Executable()
	if err != nil {
		return publishTickFailure(stdout, stderr, inv.json, err)
	}
	ctx, stop := interrupt.NotifyTermination(ctx)
	defer stop()
	options := app.clockOptions(root, executable)
	options.Foreground = len(inv.path) == 2
	complete, err := tick.Run(ctx, root, options, func(report tick.MinuteReport) error {
		fields := []clistyle.DetailField{
			{Label: "accepted", Value: strconv.FormatUint(report.Jobs.Accepted, 10)},
			{Label: "recovered", Value: strconv.FormatUint(report.Jobs.Recovered, 10)},
			{Label: "held", Value: strconv.FormatUint(report.Jobs.Held, 10)},
			{Label: "checks", Value: fmt.Sprintf("%d ok, %d alert, %d error, %d deferred",
				report.Checks.OK, report.Checks.Alerts, report.Checks.Errors, report.Checks.Deferred)},
			{Label: "complete", Value: strconv.FormatBool(report.Complete)},
			{Label: "Digest", Value: report.Digest.Text()},
		}
		if report.IdleScan != nil {
			fields = append(fields, clistyle.DetailField{Label: "idle scan", Value: report.IdleScan.Text()})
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

// clockOptions is what every clock runs, however it was started.
func (app application) clockOptions(root home.Root, executable string) tick.RunOptions {
	// A release folder has only its own program; extensions are beside the launcher.
	launcher := executable
	if installed, err := install.InspectNativeInstallation(executable); err == nil {
		launcher = installed.Launcher()
	}
	return tick.RunOptions{
		Executable: executable, Extensions: filepath.Dir(launcher), Build: Version,
		WorkspaceCapture: api.SupportsOperation("workspace.capture"),
		Checks:           func(store *storage.Storage) tick.CheckLane { return app.checkRuns(root, store) },
		Started:          func(ctx context.Context, store *storage.Storage) { learnRunningOptions(ctx, root, store) },
		SendTimer: func(ctx context.Context, store *storage.Storage, timer storage.DigestTimer) (core.DispatchAcceptance, error) {
			delivery := app.apiDispatchDelivery(root)
			settings, err := delivery.Settings()
			if err != nil {
				return "", err
			}
			service := storage.NewRequestService(store, wallClock{})
			item, err := service.SendDigestTimer(ctx, timer, settings.RetentionDays)
			if err == nil && item.Acceptance == core.DispatchQueued {
				delivery.Wake(ctx, store, service, item, core.DirectDispatchWake{SenderName: "anonymous", Message: timer.Rule.Output.Prompt}, core.RequestDeliveryRequest, settings.PasteDelay)
			}
			return item.Acceptance, err
		},
	}
}
