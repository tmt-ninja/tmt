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
	payload orderedCompleteObject
	failure *output.Failure
}

type guidedSetupAppliedReport struct {
	guidedSetupDocument
	AgentErrors []guidedSetupError `json:"agentErrors,omitempty"`
	Error       *guidedSetupError  `json:"error,omitempty"`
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
		notice.Status, notice.Reason = "skipped", "Remote is not ready; Colab needs Remote. Rerun: tmt setup --yes"
	default:
		return notice, false
	}
	return notice, true
}

func (p *guidedSetupExtensionProgress) settle(row guidedExtensionRow, outcome guidedSetupProductOutcome) (any, string, error) {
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
	skills, _ := outcome.payload.get("skills").(orderedCompleteObject)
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
	report := guidedSetupAppliedReport{guidedSetupDocument: newGuidedSetupDocument(plan, guidance), AgentErrors: agents.errors}
	report.Applied = true
	report.Skipped = append(report.Skipped, agents.skipped...)
	incomplete := len(agents.errors) != 0
	var progress guidedSetupExtensionProgress
	for _, row := range extensions {
		if notice, withheld := progress.withheld(row); withheld {
			report.Extensions = append(report.Extensions, notice)
			incomplete = incomplete || notice.Status == "skipped"
			continue
		}
		outcome := outcomes[row.product]
		if row.failure != nil {
			outcome = guidedSetupProductOutcome{failure: bindingFailure(row.failure.Code, row.failure.Message, row.failure.Status)}
		}
		projected, status, err := progress.settle(row, outcome)
		if err != nil {
			return guidedSetupAppliedReport{}, 0, err
		}
		report.Extensions = append(report.Extensions, projected)
		switch status {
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
