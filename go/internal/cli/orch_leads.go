package cli

import (
	"context"
	"io"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// leadView is one agent with a lead's rights and the squads that name it.
type leadView struct {
	IdentityID core.IdentityID `json:"identityId"`
	Name       core.Name       `json:"name"`
	Squads     []string        `json:"squads"`
}

type leadsReport struct {
	SchemaVersion         int        `json:"schemaVersion"`
	ConfigurationRevision uint64     `json:"configurationRevision"`
	Leads                 []leadView `json:"leads"`
}

func (r leadsReport) JSON() any                  { return r }
func (r leadsReport) HumanStream() output.Stream { return output.Stdout }
func (r leadsReport) ExitStatus() int            { return 0 }
func (r leadsReport) Human(w io.Writer) error {
	terminal := outputTerminal(w)
	if len(r.Leads) == 0 {
		return clistyle.WriteHint(w, terminal, "No agent is a lead.")
	}
	table := clistyle.NewTable(clistyle.ColumnName, clistyle.ColumnName)
	for _, lead := range r.Leads {
		squads := "leads no squad"
		if len(lead.Squads) > 0 {
			squads = "leads " + strings.Join(lead.Squads, ", ")
		}
		addOrchRow(table, string(lead.Name), squads)
	}
	return table.Write(w, terminal)
}

// currentLeads are the active agents with a lead's rights. A retired one has
// none, whatever the stored list says.
func currentLeads(ctx context.Context, store orchStore, now uint64) (leadsReport, *output.Failure) {
	view, problem := orchestration.ReadTalks(ctx, store, orchestration.TalkPageQuery{Limit: 1}, now)
	if problem != nil {
		return leadsReport{}, bindingFailure(problem.Code, problem.Message, problem.Status)
	}
	squads, err := store.SquadLeads(ctx)
	if err != nil {
		return leadsReport{}, bindingFailure("ORCH_STORAGE_UNAVAILABLE", "Could not read orchestration storage.", 1)
	}
	report := leadsReport{SchemaVersion: 1, ConfigurationRevision: view.ConfigurationRevision, Leads: []leadView{}}
	for _, lead := range view.Leads {
		if lead.Retired || lead.Name == nil {
			continue
		}
		report.Leads = append(report.Leads, leadView{lead.IdentityID, *lead.Name, append([]string{}, squads[lead.IdentityID]...)})
	}
	slices.SortFunc(report.Leads, func(a, b leadView) int { return strings.Compare(string(a.Name), string(b.Name)) })
	return report, nil
}

func runOrchLeads(ctx context.Context, root home.Root) output.Report {
	return withOrchStore(ctx, root, func(store orchStore, now uint64) output.Report {
		report, failure := currentLeads(ctx, store, now)
		if failure != nil {
			return failure
		}
		return report
	})
}

// squadsLosingLead names the squad leads that a new list leaves out: their
// squads would still name them, without their rights.
func squadsLosingLead(ctx context.Context, store orchStore, keep []core.IdentityID, now uint64) (string, *output.Failure) {
	current, failure := currentLeads(ctx, store, now)
	if failure != nil {
		return "", failure
	}
	var lose []string
	for _, lead := range current.Leads {
		if len(lead.Squads) > 0 && !slices.Contains(keep, lead.IdentityID) {
			lose = append(lose, string(lead.Name)+" (leads "+strings.Join(lead.Squads, ", ")+")")
		}
	}
	if len(lose) == 0 {
		return "", nil
	}
	return "These squad leads lose a lead's rights: " + strings.Join(lose, "; ") + ".", nil
}
