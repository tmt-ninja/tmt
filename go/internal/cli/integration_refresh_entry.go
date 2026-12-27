package cli

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/config"
	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tick"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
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
		learnAfterUpgrade(context.Background(), root)
		if row := app.saveAfterUpgrade(context.Background(), root); row != nil {
			report.Integrations = append(report.Integrations, *row)
		}
	}
	if err := output.EncodeJSON(stdout, report, ""); err != nil {
		return 1
	}
	return 0
}

// The activated worker alone hands the clock to its installed launcher.
// A missing launcher can retire the old clock but cannot start a new one.
func (app application) moveToBackgroundClock(root home.Root) *install.IntegrationRefreshRow {
	var starter tick.Starter
	if installed, err := install.InspectNativeInstallation(app.hookFlusherExecutable); err == nil && !sandboxed() {
		starter = app.serviceStarter(installed.Launcher())
	}
	if err := starter.ReplaceOlder(root, Version); err != nil {
		return &install.IntegrationRefreshRow{Provider: "background clock", SettingsPath: root.Dir, Status: "skipped", Reason: "refresh_unavailable",
			Message: "The upgrade could not confirm a new background clock.", NextStep: new(flavor.Binary + " service status")}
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

// saveAfterUpgrade saves the workspace of each host once. Only a save that
// failed is reported, in a row that every release prints: the upgrade itself
// went well, and the earlier saved workspaces are still there.
func (app application) saveAfterUpgrade(ctx context.Context, root home.Root) *install.IntegrationRefreshRow {
	directory := filepath.Join(root.Dir, "workspace")
	if _, err := os.Lstat(directory); errors.Is(err, fs.ErrNotExist) {
		return nil // Nothing was ever saved here.
	}
	if enabled, err := config.WorkspaceCaptureEnabled(root); err == nil && !enabled {
		return nil
	}
	var unsaved []string
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// Opening the store brings it to this release; the captures only read it.
	store, err := storage.Open(ctx, root)
	if err == nil {
		err = store.Close()
	}
	if err == nil {
		if unsaved = workspace.CaptureAfterUpgrade(ctx, root, uint64(wallClock{}.NowMs()), app.workspaceCapture(root), process.Runner{}); len(unsaved) == 0 {
			return nil
		}
	}
	message := "the running workspace was not saved again after the upgrade"
	if len(unsaved) != 0 {
		message += " (" + strings.Join(unsaved[:min(len(unsaved), 5)], ", ") + ")"
	}
	return &install.IntegrationRefreshRow{Provider: "workspace snapshot", SettingsPath: directory, Status: "skipped", Reason: "refresh_unavailable",
		Message: message + "; the earlier saved ones are still there, and the next event saves it", NextStep: new(flavor.Binary + " workspace ls")}
}
