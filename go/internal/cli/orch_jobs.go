package cli

import (
	"context"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	json "encoding/json/v2"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func registerJobsGrammar(group *commandSpec) {
	list := group.child("ls")
	list.summary = "List jobs, their next slots and recorded outcomes"
	list.aliases = []string{"list"}
	list.options = []string{"owner", "squad-room", "cursor", "limit"}
	show := group.child("show")
	show.summary = "Read a job and its exact message"
	show.operands = []operandSpec{required("job")}
	options = append(options,
		optionSpec{name: "owner", value: true, help: "Filter by an exact current owner name or UUID"},
		optionSpec{name: "squad-room", value: true, help: "Filter by the explicit squad room UUID"},
		optionSpec{name: "cursor", value: true, help: "Continue the same filtered page"},
	)
}

type jobsReport struct{ view orchestration.JobListView }

func (r jobsReport) JSON() any                  { return r.view }
func (r jobsReport) HumanStream() output.Stream { return output.Stdout }
func (r jobsReport) ExitStatus() int            { return 0 }

func (r jobsReport) Human(w io.Writer) error {
	term := outputTerminal(w)
	if len(r.view.Jobs) == 0 {
		return clistyle.WriteHint(w, term, "No jobs yet. Add one with "+flavor.Binary+" ops squad cron add")
	}
	table := clistyle.NewTable(clistyle.ColumnFixed, clistyle.ColumnName, clistyle.ColumnFixed, clistyle.ColumnName)
	for _, row := range r.view.Jobs {
		owner, title, state := "no owner", "", row.State
		if row.Target.IdentityName != nil {
			owner = string(*row.Target.IdentityName)
		}
		if row.Title != nil {
			title = *row.Title
		}
		if state == "no_owner" {
			state = "does not run"
		}
		if state == "on" && row.Approved != nil && !*row.Approved && r.view.ApprovalRequired {
			state = "not approved"
		}
		addOrchRow(table, row.DisplayID, owner, strings.ReplaceAll(state, "_", " "), title)
	}
	if err := table.Write(w, term); err != nil {
		return err
	}
	checks := 0
	var unapproved []string
	for _, row := range r.view.Jobs {
		if row.Approved != nil {
			checks++
			if !*row.Approved {
				unapproved = append(unapproved, row.DisplayID)
			}
		}
	}
	if len(unapproved) != 0 || checks != 0 && !r.view.ApprovalRequired {
		if err := clistyle.WriteDetail(w, term, "Check jobs", checkApprovalFields(r.view.ApprovalRequired, unapproved)); err != nil {
			return err
		}
	}
	if cursor := r.view.NextCursor; cursor != nil {
		return clistyle.WriteDetail(w, term, "More jobs", []clistyle.DetailField{{Label: "cursor", Value: *cursor}})
	}
	return nil
}

type jobReport struct{ view orchestration.JobDetailView }

func (r jobReport) JSON() any                  { return r.view }
func (r jobReport) HumanStream() output.Stream { return output.Stdout }
func (r jobReport) ExitStatus() int            { return 0 }

func (r jobReport) Human(w io.Writer) error {
	row := r.view.Job
	names := map[core.IdentityID]core.Name{}
	if row.Target.IdentityID != nil && row.Target.IdentityName != nil {
		names[*row.Target.IdentityID] = *row.Target.IdentityName
	}
	definition, err := jobFields(&row.Definition.JobCandidate, names)
	if err != nil {
		return err
	}
	next := "none"
	if row.NextRunAtMs != nil {
		next = jobTime(*row.NextRunAtMs)
	}
	fields := []clistyle.DetailField{{Label: "job", Value: row.DisplayID}, {Label: "owner", Value: definition["owner"]},
		{Label: "state", Value: strings.ReplaceAll(row.State, "_", " ")}, {Label: "next run", Value: next}}
	delete(definition, "owner")
	for _, name := range slices.Sorted(maps.Keys(definition)) {
		fields = append(fields, clistyle.DetailField{Label: name, Value: definition[name]})
	}
	if last := row.LastRun; last != nil {
		raw, err := json.Marshal(last)
		if err != nil {
			return err
		}
		fields = append(fields, clistyle.DetailField{Label: "last run", Value: string(raw)})
	}
	if last := row.LastFailure; last != nil {
		fields = append(fields, clistyle.DetailField{Label: "last failure", Value: jobTime(last.SlotMs) + ": " + last.Message})
	}
	if row.Approved != nil {
		approved := "yes"
		switch {
		case !*row.Approved && r.view.ApprovalRequired:
			approved = "no. It does not run until you approve it: tmt orch job approve " + row.DisplayID
		case !*row.Approved:
			approved = "no. Approval is off, so it runs without one."
		case !r.view.ApprovalRequired:
			approved = "yes. Approval is off, so a change would run without one."
		}
		fields = append(fields, clistyle.DetailField{Label: "approved", Value: approved})
	}
	return clistyle.WriteDetail(w, outputTerminal(w), "Job", fields)
}

func jobTime(ms int64) string { return time.UnixMilli(ms).Format("2006-01-02 15:04") }

func runOrchJobs(ctx context.Context, root home.Root, inv invocation) output.Report {
	query := core.OrchJobQuery{Limit: orchestration.JobDefaultLimit}
	if limit, problem := optionalDecimal(inv, "limit", 1, orchestration.JobMaxLimit); problem != "" {
		return talkUsage(problem)
	} else if inv.has("limit") {
		query.Limit = uint16(limit)
	}
	if inv.has("squad-room") {
		room := inv.options["squad-room"]
		query.RoomID = &room
	}
	var cursor *string
	if inv.has("cursor") {
		value := inv.options["cursor"]
		cursor = &value
	}
	return withOrchStore(ctx, root, func(store orchStore, now uint64) output.Report {
		if inv.has("owner") {
			selector := inv.options["owner"]
			var owner *core.Identity
			err := store.Read(ctx, func(tx ports.StoreTx) error {
				var err error
				owner, err = core.ResolveIdentity(tx.Identities(), selector)
				return err
			})
			if err != nil {
				return bindingFailure("IDENTITY_ERROR", "Could not read identity storage.", 1)
			}
			if owner == nil {
				return identityMissing(selector)
			}
			query.OwnerID = &owner.ID
		}
		query.NowMs = now
		admitted, ok := orchestration.AdmitJobs(query, cursor)
		if !ok {
			return bindingFailure("ORCH_INPUT_INVALID", "Not done: one of the values is not valid, such as a time, a date or a page. Add --help to the same command to see what each value takes.", 1)
		}
		view, failure := orchestration.ReadJobs(ctx, store, admitted)
		if failure != nil {
			return bindingFailure(failure.Code, failure.Message, failure.Status)
		}
		return jobsReport{view: view}
	})
}

func orchJobSelector(selector string, now uint64) (core.OrchJobQuery, *core.RequestFailure) {
	query := core.OrchJobQuery{Limit: 1, FullMessage: true, NowMs: now}
	if core.ValidUUID(selector) && selector != "00000000-0000-0000-0000-000000000000" {
		query.JobID = &selector
	} else {
		numberText, hasPrefix := strings.CutPrefix(selector, "j")
		number, err := strconv.ParseUint(strings.TrimPrefix(numberText, "+"), 10, 64)
		if !hasPrefix || err != nil || number == 0 || !core.ValidJSSafeInteger(number) {
			return query, &core.RequestFailure{Code: "ORCH_INPUT_INVALID", Status: 1,
				Message: strconv.Quote(selector) + " is not a job. Use its short ID, for example j3. See the jobs: " + flavor.Binary + " orch job ls"}
		}
		query.Number = &number
	}
	return query, nil
}

func runOrchJob(ctx context.Context, root home.Root, inv invocation) output.Report {
	query, failure := orchJobSelector(inv.operands[0], 0)
	if failure != nil {
		return bindingFailure(failure.Code, failure.Message, failure.Status)
	}
	return withOrchStore(ctx, root, func(store orchStore, now uint64) output.Report {
		query.NowMs = now
		view, failure := orchestration.ReadJob(ctx, store, query)
		if failure != nil {
			return bindingFailure(failure.Code, failure.Message, failure.Status)
		}
		return jobReport{view: view}
	})
}
