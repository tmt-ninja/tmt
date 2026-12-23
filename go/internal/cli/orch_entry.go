package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func registerOrchGrammar() {
	orch := grammar.child("orch")
	registerOverviewGrammar(orch)
	registerPlanGrammar(orch.child("plan"))
	registerJobsGrammar(orch.child("job"))
	registerJobWriteGrammar(orch.child("job"))
	registerJobSendGrammar(orch.child("job"))
	registerJobApproveGrammar(orch.child("job"))
	registerTalksGrammar(orch)
	registerConfigWriteGrammar(orch)
	why := orch.child("why")
	why.summary = "Read retained receiving decision facts"
	why.operands = []operandSpec{required("subject")}
	why.options = []string{"before", "limit"}
	options = append(options, optionSpec{name: "before", value: true, help: "Read event IDs below this cursor"})
}

type whyReport struct{ view orchestration.JournalView }

func (r whyReport) JSON() any                  { return r.view }
func (r whyReport) HumanStream() output.Stream { return output.Stdout }
func (r whyReport) ExitStatus() int            { return 0 }

func (r whyReport) Human(w io.Writer) error {
	terminal := outputTerminal(w)
	if len(r.view.Items) == 0 {
		return clistyle.WriteHint(w, terminal, "Nothing is recorded for this yet.")
	}
	table := clistyle.NewTable(clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnName)
	for _, entry := range r.view.Items {
		table.AddRow(clistyle.Cell{Text: journalStamp(entry.RecordedAtMs)}, clistyle.Cell{Text: string(entry.Action)},
			clistyle.Cell{Text: string(entry.Outcome)}, clistyle.Cell{Text: entry.Reason})
	}
	return table.Write(w, terminal)
}

func journalStamp(ms uint64) string {
	recorded := time.UnixMilli(int64(ms)).UTC()
	// Native's timestamp renderer accepts dates through year 9999.
	if recorded.Year() > 9999 {
		return "-"
	}
	fraction := strings.TrimRight(fmt.Sprintf("%03d", recorded.Nanosecond()/1_000_000), "0")
	if fraction == "" {
		fraction = "0"
	}
	return fmt.Sprintf("%s %d:%02d:%02d.%s +00:00:00",
		recorded.Format(time.DateOnly), recorded.Hour(), recorded.Minute(), recorded.Second(), fraction)
}

func runOrch(ctx context.Context, root home.Root, inv invocation) output.Report {
	switch {
	case len(inv.path) == 1:
		return runOrchOverview(ctx, root, inv)
	case slices.Equal(inv.path, []string{"orch", "preview"}):
		return runOrchPreview(ctx, root, inv)
	case slices.Equal(inv.path, []string{"orch", "why"}):
		return runOrchWhy(ctx, root, inv)
	case slices.Equal(inv.path, []string{"orch", "talks"}):
		return runOrchTalks(ctx, root, inv)
	case slices.Equal(inv.path, []string{"orch", "leads"}):
		return runOrchLeads(ctx, root)
	case slices.Equal(inv.path, []string{"orch", "route"}):
		command := flavor.Binary + " orch route"
		return talkUsage("error: '" + command + "' requires a subcommand but one was not provided\n" +
			"  [subcommands: allow]\n\nUsage: " + command + " [OPTIONS] <COMMAND>\n")
	case slices.Equal(inv.path, []string{"orch", "routes"}):
		return runOrchRoutes(ctx, root, inv)
	case slices.Equal(inv.path, []string{"orch", "job", "ls"}):
		return runOrchJobs(ctx, root, inv)
	case slices.Equal(inv.path, []string{"orch", "job", "show"}):
		return runOrchJob(ctx, root, inv)
	case slices.Equal(inv.path, []string{"orch", "plan"}):
		return orchPlanMissingSubcommand()
	case slices.Equal(inv.path, []string{"orch", "plan", "ls"}):
		return runOrchPlans(ctx, root, nil)
	case slices.Equal(inv.path, []string{"orch", "plan", "show"}):
		return runOrchPlans(ctx, root, &inv.operands[0])
	default:
		return bindingFailure("NOT_PORTED", fmt.Sprintf("Command '%s' is not yet ported.", strings.Join(inv.path, " ")), 2)
	}
}

func runOrchWhy(ctx context.Context, root home.Root, inv invocation) output.Report {
	subject := core.OrchJournalSubject{Kind: core.OrchSubjectIdentity, ID: inv.operands[0]}
	if strings.HasPrefix(subject.ID, "req_") {
		subject.Kind = core.OrchSubjectRequest
	} else if id, ok := strings.CutPrefix(subject.ID, "job:"); ok {
		subject = core.OrchJournalSubject{Kind: core.OrchSubjectJob, ID: id}
	}
	query := core.OrchJournalQuery{Subject: subject, Limit: orchestration.JournalDefaultLimit}
	if limit, problem := optionalDecimal(inv, "limit", 1, orchestration.JournalMaxLimit); problem != "" {
		return talkUsage(problem)
	} else if inv.has("limit") {
		query.Limit = uint16(limit)
	}
	if before, problem := optionalDecimal(inv, "before", 1, core.MaxJSSafeInteger); problem != "" {
		return talkUsage(problem)
	} else if inv.has("before") {
		query.Before = &before
	}
	if !orchestration.ValidWhy(query) {
		return bindingFailure("ORCH_INPUT_INVALID", "This needs the ID of a message, an agent or a job, for example req_… or job:<id>. "+strconv.Quote(inv.operands[0])+" is none of them.", 1)
	}

	return withOrchStore(ctx, root, func(reader orchStore, now uint64) output.Report {
		query.NowMs = now
		view, failure := orchestration.ReadWhy(ctx, reader, query)
		if failure != nil {
			return bindingFailure(failure.Code, failure.Message, failure.Status)
		}
		return whyReport{view: view}
	})
}

type orchStore interface {
	evaluatorReader
	ports.OrchReader
	ports.OrchTalkResumer
	ports.OrchConfigWriter
	ports.OrchJobWriter
	ports.Store
	SquadLeads(context.Context) (map[core.IdentityID][]string, error)
	MemberLeads(context.Context, core.IdentityID) (map[core.IdentityID]string, error)
}

func withOrchStore(ctx context.Context, root home.Root, run func(orchStore, uint64) output.Report) output.Report {
	return withOrchDatabase(ctx, root, func(db *storage.Storage, now uint64) output.Report {
		return run(db, now)
	})
}

func withOrchDatabase(ctx context.Context, root home.Root, run func(*storage.Storage, uint64) output.Report) output.Report {
	store, err := storage.Open(ctx, root)
	if err != nil {
		return storageAccessFailure(root, err, "No orchestration operation was performed.",
			bindingFailure("ORCH_STORAGE_UNAVAILABLE", "Could not open orchestration storage.", 1))
	}
	report := run(store, uint64(time.Now().UnixMilli()))
	if err := store.Close(); err != nil {
		if _, failed := report.(*output.Failure); !failed {
			return bindingFailure("CLEANUP_ERROR", "Could not clean up command resources. Effects may already have occurred.", 1)
		}
	}
	return report
}
