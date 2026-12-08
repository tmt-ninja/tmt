package cli

import (
	"io"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

func (app application) runIntegrationRefresh(stdout io.Writer) int {
	root, failure := app.quietCutover().activatedWorkerRoot(true, "INTERNAL_ERROR")
	var report install.IntegrationRefreshReport
	if failure != nil {
		report = install.IntegrationRefreshUnavailable(failure.Message)
	} else {
		report = install.RefreshRecordedIntegrations(root, app.hookFlusherExecutable)
	}
	if err := output.EncodeJSON(stdout, report, ""); err != nil {
		return 1
	}
	return 0
}
