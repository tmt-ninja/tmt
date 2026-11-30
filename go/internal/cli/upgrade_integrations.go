package cli

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Run the elected release's worker once. The child can have committed
// settings before the caller loses its report, so neither failure retries it.
func runUpgradeIntegrations(ctx context.Context, runner ports.Process, root home.Root, active string) install.IntegrationRefreshReport {
	out, err := runner.Run(ctx, ports.ProcessSpec{
		Path: active, Args: []string{"__native-refresh-integrations", "--json"},
		Env: home.CompanionEnv(os.Environ(), root), Timeout: 30 * time.Second, MaxOut: 4 << 20,
	})
	if err != nil || out.Truncated || out.ExitCode != 0 || len(out.Stderr) != 0 {
		return install.IntegrationRefreshUnavailable("The new executable did not confirm integration refresh; provider settings may already have been updated. Review setup before retrying.")
	}
	report, ok := parseIntegrationRefresh(out.Stdout)
	if !ok {
		return install.IntegrationRefreshUnavailable("The new executable returned an invalid integration report; provider settings may already have been updated. Review setup before retrying.")
	}
	return report
}

func parseIntegrationRefresh(data []byte) (install.IntegrationRefreshReport, bool) {
	var empty, report install.IntegrationRefreshReport
	var document map[string]jsontext.Value
	var rows []map[string]jsontext.Value
	if json.Unmarshal(data, &document) != nil || len(document) != 2 ||
		document["integrations"].Kind() != '[' || json.Unmarshal(document["integrations"], &rows) != nil ||
		len(rows) > 64 || json.Unmarshal(data, &report, json.RejectUnknownMembers(true)) != nil {
		return empty, false
	}
	if document["error"].Kind() != 'n' {
		var failure map[string]jsontext.Value
		if document["error"].Kind() != '{' || json.Unmarshal(document["error"], &failure) != nil ||
			len(failure) != 3 || !integrationStringFields(failure, "reason", "message", "nextStep") ||
			!validIntegrationReason(report.Error.Reason) ||
			utf8.RuneCountInString(report.Error.Message) > 2048 || len(report.Error.NextStep) > 128 {
			return empty, false
		}
	}
	for i, fields := range rows {
		if len(fields) != 6 || !integrationStringFields(fields, "provider", "settingsPath", "status", "reason", "message") ||
			fields["nextStep"].Kind() != 'n' && fields["nextStep"].Kind() != '"' {
			return empty, false
		}
		row := report.Integrations[i]
		if _, valid := integrationStatusLabel(row.Status); !valid || !validIntegrationReason(row.Reason) ||
			len(row.Provider) > 64 || !filepath.IsAbs(row.SettingsPath) || len(row.SettingsPath) > 16_384 ||
			utf8.RuneCountInString(row.Message) > 2048 || row.NextStep != nil && len(*row.NextStep) > 128 {
			return empty, false
		}
	}
	return report, true
}

func integrationStringFields(fields map[string]jsontext.Value, required ...string) bool {
	for _, field := range required {
		if fields[field].Kind() != '"' {
			return false
		}
	}
	return true
}

func validIntegrationReason(reason string) bool {
	switch reason {
	case "refresh_unavailable", "current", "refreshed", "invalid_record", "unsupported_driver",
		"missing_settings", "settings_unavailable", "unowned_settings", "invalid_settings", "edited_hook", "publication_failed":
		return true
	default:
		return false
	}
}

func integrationStatusLabel(status string) (string, bool) {
	switch status {
	case "unchanged", "updated", "skipped":
		return status, true
	case "needsApproval":
		return "needs approval", true
	default:
		return "", false
	}
}

func writeUpgradeIntegrations(w io.Writer, terminal clistyle.Terminal, report *install.IntegrationRefreshReport) error {
	if report == nil || len(report.Integrations) == 0 {
		return nil
	}
	table := clistyle.NewTable(clistyle.ColumnName, clistyle.ColumnFixed)
	for _, row := range report.Integrations {
		status, _ := integrationStatusLabel(row.Status)
		table.AddRow(clistyle.Cell{Text: row.Provider + " integration"}, clistyle.Cell{Text: status})
	}
	return table.Write(w, terminal)
}

func upgradeIntegrationHints(report *install.IntegrationRefreshReport) []string {
	if report == nil {
		return nil
	}
	var hints []string
	for _, row := range report.Integrations {
		if row.NextStep != nil {
			hints = append(hints, fmt.Sprintf("%s integration (%s): %s; run %s", row.Provider, row.SettingsPath, row.Message, *row.NextStep))
		}
	}
	if report.Error != nil {
		hints = append(hints, fmt.Sprintf("Driver integrations: %s; run %s", report.Error.Message, report.Error.NextStep))
	}
	return hints
}
