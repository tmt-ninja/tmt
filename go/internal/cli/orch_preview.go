package cli

import (
	"context"
	"io"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type previewReport struct{ view orchestration.PreviewView }

func (r previewReport) JSON() any                  { return r.view }
func (r previewReport) HumanStream() output.Stream { return output.Stdout }
func (r previewReport) ExitStatus() int            { return 0 }

func (r previewReport) Human(w io.Writer) error {
	if err := writeOrchLine(w, "Only a preview, nothing is saved. "+changedMembers(r.view.After, r.view.Changes)); err != nil {
		return err
	}
	return (overviewReport{view: r.view.After}).Human(w)
}

func runOrchPreview(ctx context.Context, root home.Root, inv invocation) output.Report {
	query, failure := orchOverviewQuery(inv)
	if failure != nil {
		return failure
	}
	plan, problem := orchestration.ReadCandidateFile(inv.options["file"])
	if problem != nil {
		failure := orchInputFailure(problem)
		if lacksPlanVersion(problem) {
			failure.Message += " This command shows the effect of a changed plan, so the file must say which one and which version. " +
				"The present plans with their id and revision: " + flavor.Binary + " orch plan ls --json. " +
				"For a new plan, this shows the effect and saves nothing: " +
				clistyle.ShellLine([]string{flavor.Binary, "orch", "plan", "add", "--file", inv.options["file"]})
		}
		return failure
	}
	return withOrchStore(ctx, root, func(reader orchStore, now uint64) output.Report {
		view, failure := orchestration.ReadPreview(ctx, reader, query, plan, now)
		if failure != nil {
			return orchInputFailure(failure)
		}
		return previewReport{view: view}
	})
}
