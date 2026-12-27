package cli

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type guidedSetupAgentOutcome struct {
	skipped []string
	errors  []guidedSetupError
}

// A successful producer supplies its native-ordered payload, including an
// ordered skills object. A failure carries its original diagnostic and status.
type guidedSetupProductOutcome struct {
	notice  *guidedSetupAppliedExtensionNotice
	payload orderedDocument
	failure *output.Failure
}

type guidedSetupAppliedReport struct {
	guidedSetupDocument
	AgentErrors []guidedSetupError `json:"agentErrors,omitempty"`
	Error       *guidedSetupError  `json:"error,omitempty"`
	confirmed   map[string]string
	ready       int
	deferPage   bool
}

type guidedSetupAppliedExtensionNotice struct {
	Extension string            `json:"extension"`
	Selected  bool              `json:"selected"`
	Status    string            `json:"status"`
	Reason    string            `json:"reason,omitempty"`
	Error     *guidedSetupError `json:"error,omitempty"`
	Retry     string            `json:"retry,omitempty"`
}

type guidedSetupExtensionProgress struct {
	remoteReady bool
	interrupted bool
}

// withheld is also the admission check before a later caller runs a product.
func (p guidedSetupExtensionProgress) withheld(row guidedExtensionRow) (guidedSetupAppliedExtensionNotice, bool) {
	notice := guidedSetupAppliedExtensionNotice{Extension: row.product, Selected: row.selected}
	switch {
	case !row.selected:
		notice.Status = "not_selected"
	case p.interrupted:
		notice.Status, notice.Reason = "skipped", "Setup was interrupted. Rerun: tmt setup --yes"
	case !p.remoteReady && slices.ContainsFunc(officialExtensions, func(product extensionProduct) bool {
		return product.name == row.product && slices.Contains(product.dependencies, "remote")
	}):
		notice.Status, notice.Reason = "skipped", "The page extension requires Remote. Remote is not ready. Rerun: tmt setup --yes"
	default:
		return notice, false
	}
	return notice, true
}

func (p *guidedSetupExtensionProgress) settle(row guidedExtensionRow, outcome guidedSetupProductOutcome) (any, string, error) {
	if outcome.notice != nil {
		return *outcome.notice, outcome.notice.Status, nil
	}
	if failure := outcome.failure; failure != nil {
		status := "failed"
		if failure.Status == 130 {
			status, p.interrupted = "interrupted", true
		}
		return guidedSetupAppliedExtensionNotice{
			Extension: row.product, Selected: true, Status: status, Retry: "tmt setup --yes",
			Error: &guidedSetupError{Code: failure.Code, Message: failure.Message, Reason: failure.Reason,
				Current: failure.MetadataCurrent, Suggestion: failure.Suggestion},
		}, status, nil
	}
	changed, ok := outcome.payload.get("changed").(bool)
	if !ok || outcome.payload.get("extension") != row.product {
		return nil, "", fmt.Errorf("invalid guided setup outcome for %s", row.product)
	}
	skills, _ := outcome.payload.get("skills").(orderedDocument)
	status := "current"
	switch {
	case skills.get("status") == "warning":
		status = "needs_attention"
	case changed:
		status = "installed"
	}
	payload := slices.Clone(outcome.payload).set("selected", true).set("status", status)
	encoded, err := jsonv2.Marshal(payload)
	if err != nil {
		return nil, "", err
	}
	if row.product == "remote" {
		p.remoteReady = true
	}
	return json.RawMessage(encoded), status, nil
}

// guidedSetupAppliedDocument only folds completed outcomes. It never invokes
// an installer, publisher, or adoption step.
func guidedSetupAppliedDocument(plan install.GuidedSetupHooks, extensions guidedExtensionPlan, agents guidedSetupAgentOutcome,
	outcomes map[string]guidedSetupProductOutcome, guidance []extensionAction,
) (guidedSetupAppliedReport, int, error) {
	return collectGuidedSetupApplied(plan, extensions, agents, guidance,
		func(product string) guidedSetupProductOutcome { return outcomes[product] }, nil)
}

func collectGuidedSetupApplied(plan install.GuidedSetupHooks, extensions guidedExtensionPlan, agents guidedSetupAgentOutcome,
	guidance []extensionAction, resolve func(string) guidedSetupProductOutcome,
	write func(product, status, reason string, outcome guidedSetupProductOutcome) error,
) (guidedSetupAppliedReport, int, error) {
	report := guidedSetupAppliedReport{
		guidedSetupDocument: newGuidedSetupDocument(plan, guidance),
		AgentErrors:         agents.errors, confirmed: make(map[string]string),
	}
	report.Applied = true
	report.Skipped = append(report.Skipped, agents.skipped...)
	incomplete := len(agents.errors) != 0
	var progress guidedSetupExtensionProgress
	for _, row := range extensions {
		if notice, withheld := progress.withheld(row); withheld {
			report.Extensions = append(report.Extensions, notice)
			if notice.Status == "skipped" {
				incomplete = true
				if write != nil {
					if err := write(row.product, notice.Status, notice.Reason, guidedSetupProductOutcome{}); err != nil {
						return guidedSetupAppliedReport{}, 0, err
					}
				}
			}
			continue
		}
		var outcome guidedSetupProductOutcome
		if row.failure != nil {
			outcome.failure = bindingFailure(row.failure.Code, row.failure.Message, row.failure.Status)
		} else {
			outcome = resolve(row.product)
		}
		projected, status, err := progress.settle(row, outcome)
		if err != nil {
			return guidedSetupAppliedReport{}, 0, err
		}
		report.Extensions = append(report.Extensions, projected)
		if write != nil {
			reason := ""
			if outcome.notice != nil {
				reason = outcome.notice.Reason
			}
			if err := write(row.product, status, reason, outcome); err != nil {
				return guidedSetupAppliedReport{}, 0, err
			}
		}
		switch status {
		case "unpublished", "deferred":
			report.deferPage = true
		case "installed", "current":
			report.ready++
			if version, ok := outcome.payload.get("version").(string); status == "installed" && ok {
				report.confirmed[row.product] = version
			}
		case "failed", "interrupted", "needs_attention":
			incomplete = true
		}
	}
	if incomplete {
		report.Error = &guidedSetupError{
			Code: "SETUP_INCOMPLETE", Message: "Some setup items need attention. Completed items were kept. Rerun: tmt setup --yes",
		}
		if progress.interrupted {
			return report, 130, nil
		}
		return report, 1, nil
	}
	return report, 0, nil
}
