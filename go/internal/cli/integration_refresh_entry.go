package cli

import (
	"context"
	"io"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tick"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

func (app application) runIntegrationRefresh(stdout io.Writer) int {
	root, failure := app.quietCutover().activatedWorkerRoot(true, "INTERNAL_ERROR")
	var report install.IntegrationRefreshReport
	if failure != nil {
		report = install.IntegrationRefreshUnavailable(failure.Message)
	} else {
		report = install.RefreshRecordedIntegrations(root, app.hookFlusherExecutable)
		if row := app.moveToBackgroundClock(root); row != nil {
			report.Integrations = append(report.Integrations, *row)
		}
	}
	if err := output.EncodeJSON(stdout, report, ""); err != nil {
		return 1
	}
	return 0
}

// moveToBackgroundClock runs in the new release: a background clock of another
// build ends, so the next use starts this one, and the minute timer of earlier
// releases goes away. Its row travels in the report that every release prints.
func (app application) moveToBackgroundClock(root home.Root) *install.IntegrationRefreshRow {
	if status, err := tick.Status(root, uint64(time.Now().UnixMilli())); err == nil && status.Holder != nil && status.Holder.Build != Version {
		_ = tick.EndBackgroundClock(root)
	}
	userHome, err := processHome()
	if err != nil || app.timerManager == nil {
		return nil
	}
	path, err := tick.RemoveOldTimer(context.Background(), root, userHome, invoke.LookupEnv, app.timerManager)
	if path == "" {
		return nil
	}
	row := &install.IntegrationRefreshRow{Provider: "minute timer", SettingsPath: path, Status: "updated", Reason: "refreshed",
		Message: "TMT removed its old minute timer, because the background clock now starts by itself", NextStep: new(flavor.Binary + " service status")}
	if err != nil {
		row.Status, row.Reason = "skipped", "unowned_settings"
		row.Message = "the old minute timer was changed or could not be stopped, so TMT left it; remove it yourself"
	}
	return row
}
