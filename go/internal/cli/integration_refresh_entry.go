package cli

import (
	"encoding/json"
	"io"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
)

func (app application) runIntegrationRefresh(stdout io.Writer) int {
	root, failure := app.activatedWorkerRoot(true, "INTERNAL_ERROR")
	var report install.IntegrationRefreshReport
	if failure != nil {
		report = install.IntegrationRefreshUnavailable(failure.Message)
	} else {
		report = install.RefreshRecordedIntegrations(root, app.hookFlusherExecutable)
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(report); err != nil {
		return 1
	}
	return 0
}
