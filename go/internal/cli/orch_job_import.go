package cli

import (
	"context"
	"io"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

func registerJobImportGrammar(group *commandSpec) {
	command := group.child("import")
	command.summary = "Preview adoption of an exact frozen legacy jobs file"
	command.options = []string{"file", "source-id", "digest", "yes"}
	receipt := group.child("import-receipt")
	receipt.summary = "Read an accepted adoption without repeating the write"
	receipt.operands = []operandSpec{required("source-id")}
	options = append(options,
		optionSpec{name: "source-id", value: true, help: "Fence this adoption by its exact source UUID"},
		optionSpec{name: "digest", value: true, help: "Require the frozen source's exact SHA-256 digest"},
	)
}

func orchJobImportCommand(inv invocation) bool {
	return len(inv.path) == 3 && inv.path[1] == "job" && (inv.path[2] == "import" || inv.path[2] == "import-receipt")
}

type jobImportPreview struct {
	SchemaVersion   int    `json:"schemaVersion"`
	SourceID        string `json:"sourceId"`
	SourceDigest    string `json:"sourceDigest"`
	Jobs            int    `json:"jobs"`
	RequiresConsent bool   `json:"requiresConsent"`
}

func (r jobImportPreview) JSON() any                { return r }
func (jobImportPreview) HumanStream() output.Stream { return output.Stdout }
func (jobImportPreview) Human(io.Writer) error      { return nil }
func (jobImportPreview) ExitStatus() int            { return 0 }

func (r jobImportPreview) print(w io.Writer) error {
	return clistyle.WriteDetail(w, outputTerminal(w), "Job adoption preview", []clistyle.DetailField{
		{Label: "source", Value: r.SourceID}, {Label: "jobs", Value: strconv.Itoa(r.Jobs)},
		{Label: "digest", Value: r.SourceDigest},
	})
}

type jobImportReceipt struct {
	SchemaVersion   int                        `json:"schemaVersion"`
	RequiresConsent *bool                      `json:"requiresConsent,omitzero"`
	Receipt         *core.OrchJobImportReceipt `json:"receipt"`
}

func (r jobImportReceipt) JSON() any                { return r }
func (jobImportReceipt) HumanStream() output.Stream { return output.Stdout }
func (jobImportReceipt) ExitStatus() int            { return 0 }

func (r jobImportReceipt) Human(w io.Writer) error {
	return clistyle.WriteDetail(w, outputTerminal(w), "Job adoption receipt", []clistyle.DetailField{
		{Label: "source", Value: r.Receipt.SourceID}, {Label: "digest", Value: r.Receipt.SourceDigest},
	})
}

func (app application) runOrchJobImport(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	if inv.path[2] == "import-receipt" {
		return publish(stdout, stderr, runJobImportReceipt(ctx, root, inv.operands[0]), inv.json)
	}
	for _, required := range []string{"file", "source-id", "digest"} {
		if !inv.has(required) {
			return publish(stdout, stderr, talkUsage("Missing required option '--"+required+"'."), inv.json)
		}
	}
	plan, failure := orchestration.ReadJobImportFile(inv.options["file"], inv.options["source-id"], inv.options["digest"])
	if failure != nil {
		return publish(stdout, stderr, jobImportFailure(failure), inv.json)
	}
	preview := jobImportPreview{
		SchemaVersion: 1, SourceID: plan.SourceID, SourceDigest: plan.SourceDigest, Jobs: len(plan.Jobs), RequiresConsent: true,
	}
	if !inv.json {
		if err := preview.print(stdout); err != nil {
			return publish(stdout, stderr, bindingFailure("OUTPUT_ERROR", "Could not print adoption preview.", 1), false)
		}
	}
	approved := inv.has("yes")
	if !approved && !inv.json {
		var err error
		approved, err = askOrchWriteConsent(app.stdin, stderr, "Adopt this exact frozen jobs source", "Not adopted.")
		if err != nil {
			return publish(stdout, stderr, bindingFailure("OUTPUT_ERROR", "Could not read adoption consent.", 1), false)
		}
	}
	if !approved {
		return publish(stdout, stderr, preview, inv.json)
	}
	report := withOrchStore(ctx, root, func(store orchStore, now uint64) output.Report {
		receipt, failure := plan.Apply(ctx, store, int64(now))
		if failure != nil {
			return jobImportFailure(failure)
		}
		requiresConsent := false
		return jobImportReceipt{SchemaVersion: 1, RequiresConsent: &requiresConsent, Receipt: &receipt}
	})
	return publish(stdout, stderr, report, inv.json)
}

func runJobImportReceipt(ctx context.Context, root home.Root, sourceID string) output.Report {
	if failure := orchestration.AdmitJobImportSource(sourceID); failure != nil {
		return jobImportFailure(failure)
	}
	return withOrchStore(ctx, root, func(store orchStore, _ uint64) output.Report {
		receipt, failure := orchestration.RecoverJobImport(ctx, store, sourceID)
		if failure != nil {
			return jobImportFailure(failure)
		}
		return jobImportReceipt{SchemaVersion: 1, Receipt: receipt}
	})
}

func jobImportFailure(failure *core.RequestFailure) *output.Failure {
	return bindingFailure(failure.Code, failure.Message, failure.Status)
}
