package install

import (
	"fmt"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

type IntegrationRefreshReport struct {
	Integrations []IntegrationRefreshRow  `json:"integrations"`
	Error        *IntegrationRefreshError `json:"error"`
}

type IntegrationRefreshRow struct {
	Provider     string  `json:"provider"`
	SettingsPath string  `json:"settingsPath"`
	Status       string  `json:"status"`
	Reason       string  `json:"reason"`
	Message      string  `json:"message"`
	NextStep     *string `json:"nextStep"`
}

type IntegrationRefreshError struct {
	Reason   string `json:"reason"`
	Message  string `json:"message"`
	NextStep string `json:"nextStep"`
}

func unavailableIntegrationRefresh(reason, message string) IntegrationRefreshReport {
	return IntegrationRefreshReport{
		Integrations: []IntegrationRefreshRow{},
		Error: &IntegrationRefreshError{
			Reason: reason, Message: boundedIntegrationMessage(message), NextStep: flavor.Binary + " setup",
		},
	}
}

func IntegrationRefreshUnavailable(message string) IntegrationRefreshReport {
	return unavailableIntegrationRefresh("refresh_unavailable", message)
}

func boundedIntegrationMessage(message string) string {
	count := 0
	for i := range message {
		if count == 2048 {
			return message[:i]
		}
		count++
	}
	return message
}

// RefreshRecordedIntegrations is the active managed release's worker. It
// discovers no new setup scope and reports independent failures per provider.
func RefreshRecordedIntegrations(root home.Root, executable string) IntegrationRefreshReport {
	report := IntegrationRefreshReport{Integrations: []IntegrationRefreshRow{}}
	if err := withActiveNativeRelease(executable, func() error {
		plans, err := PlanRecordedIntegrations(root)
		if err != nil {
			report = unavailableIntegrationRefresh("invalid_record", err.Error())
			return nil
		}
		for _, plan := range plans {
			report.Integrations = append(report.Integrations, refreshRecordedIntegration(root, plan))
		}
		return nil
	}); err != nil {
		return IntegrationRefreshUnavailable(err.Error())
	}
	return report
}

func refreshRecordedIntegration(root home.Root, plan RecordedIntegrationPlan) IntegrationRefreshRow {
	row := IntegrationRefreshRow{Provider: plan.consent.Driver, SettingsPath: plan.consent.Settings}
	if refusal := plan.refusal; refusal != nil {
		row.Status, row.Reason = string(refusal.Status), refusal.Reason
		row.Message, row.NextStep = boundedIntegrationMessage(refusal.Message), &refusal.NextStep
		return row
	}
	changed, err := ApplyRecordedIntegration(root, plan)
	if err == nil {
		var modChanged bool
		modChanged, err = refreshRecordedProviderMod(plan)
		if err != nil {
			err = fmt.Errorf("The %s mod could not be refreshed: %w", plan.consent.Driver, err)
		}
		changed = changed || modChanged
	}
	switch {
	case err != nil:
		next := flavor.Binary + " setup " + row.Provider
		row.Status, row.Reason, row.Message, row.NextStep = "skipped", "publication_failed", boundedIntegrationMessage(err.Error()), &next
	case changed:
		row.Status, row.Reason = "updated", "refreshed"
	default:
		row.Status, row.Reason = "unchanged", "current"
	}
	return row
}

// Native provider_mod::pending_refresh refreshes or removes an installed mod.
// In particular, an absent mod never grants upgrade permission to install it.
func refreshRecordedProviderMod(plan RecordedIntegrationPlan) (bool, error) {
	if plan.consent.Driver != "claude" {
		return false, nil
	}
	provider := plan.file.provider
	provider.directory = filepath.Join(filepath.Dir(provider.settings), "skills")
	mod, err := claudeAllowanceMod(provider)
	if err != nil {
		return false, err
	}
	mod.strictTree = true
	if err := requireUnlinkedSetupPath(filepath.Dir(mod.target)); err != nil {
		return false, err
	}
	state, err := mod.state()
	if err != nil || state == modAbsent || state == modForeign {
		return false, err
	}
	if !plan.usage {
		return true, mod.removeClaudeSetup()
	}
	if state == modStale {
		return true, mod.publish(modStale)
	}
	return false, nil
}
