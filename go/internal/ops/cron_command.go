package ops

import (
	"sort"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/jobcalendar"
)

// `tmt ops squad cron` (cron_command.rs, the one-shot parts of cron_clock.rs).

func cronFlag(flags *Matches, name string) *string {
	if value, ok := flags.Value(name); ok {
		return &value
	}
	return nil
}

func cronScheduleFlags(flags *Matches, zone string, nowMS int64) (*CronSchedule, *SquadError) {
	var input jobcalendar.ScheduleInput
	if every := cronFlag(flags, "every"); every != nil {
		input = jobcalendar.Every(*every, cronFlag(flags, "from"))
	} else if at := cronFlag(flags, "at"); at != nil {
		input = jobcalendar.At(*at, cronFlag(flags, "on"))
	} else if expression := cronFlag(flags, "expression"); expression != nil {
		input = jobcalendar.Cron(*expression)
	} else {
		return nil, nil
	}
	schedule, err := ParseCronSchedule(input, zone, nowMS)
	if err != nil {
		return nil, err
	}
	return &schedule, nil
}

func jobsDocument(views []JobView) []any {
	out := make([]any, len(views))
	for i := range views {
		out[i] = views[i].Document()
	}
	return out
}

// clockStatus is tick.status: a running holder, no clock, or unknown.
func clockStatus(core *Core) *Object {
	value, err := core.API("tick.status", Obj())
	unknown := Obj("state", "unknown")
	if err != nil || Encode(Path(value, "schemaVersion")) != "1" {
		return unknown
	}
	if Path(value, "state") == "stopped" && Path(value, "holder") == nil {
		return Obj("state", "no clock")
	}
	if Path(value, "state") != "running" {
		return unknown
	}
	holder := Path(value, "holder")
	var pane any
	if raw := Path(holder, "pane"); raw != nil {
		text, ok := raw.(string)
		if !ok {
			return unknown
		}
		pane = text
	}
	pid, pidOK := U64(Path(holder, "pid"))
	since, sinceOK := i64Of(Path(holder, "startedAtMs"))
	expires, expiresOK := i64Of(Path(holder, "expiresAtMs"))
	_, buildOK := Path(holder, "build").(string)
	if !pidOK || pid == 0 || pid > 1<<32-1 || !sinceOK || !expiresOK || !buildOK || since <= 0 || expires <= since {
		return unknown
	}
	return Obj("state", "running", "pane", pane, "pid", Num(pid), "sinceMs", Num(since), "expiresMs", Num(expires))
}

func cronPriorityFlags(flags *Matches, p CronPriority) (CronPriority, *SquadError) {
	if value := cronFlag(flags, "priority"); value != nil {
		if *value == "" {
			return p, newError("SQUAD_CRON_PRIORITY_INVALID", "Use normal, low or urgent.")
		}
		p.Priority = *value
		if p.Priority != "low" {
			p.LowMaxWaitMS = 0
		}
	}
	if value := cronFlag(flags, "max-wait"); value != nil {
		wait, err := digestDuration(*value)
		if err != nil {
			return p, newError("SQUAD_CRON_MAX_WAIT_INVALID", "--max-wait needs a time with a unit from 30s to 60m, for example 10m.")
		}
		p.LowMaxWaitMS = wait
	}
	if !p.valid() {
		return p, newError("SQUAD_CRON_PRIORITY_INVALID", priorityProblem(p))
	}
	return p, nil
}

// priorityProblem says which of the two values does not fit.
func priorityProblem(p CronPriority) string {
	switch p.Priority {
	case "low":
		return "--max-wait takes a time from 30s to 60m, for example 10m."
	case "", "normal", "urgent":
		return "--max-wait works only with --priority low."
	}
	return "Use --priority normal, low or urgent."
}

func runCronCommand(core *Core, sub *Matches) (Outcome, *SquadError) {
	flags := sub.Sub
	action := flags.Command.Spec.Name
	now := time.Now().UnixMilli()
	identity := cronFlag(sub, "identity")
	if value := cronFlag(flags, "identity"); value != nil {
		identity = value
	}
	switch action {
	case "clock":
		status := clockStatus(core)
		return Outcome{Obj("action", "clock", "complete", status.Get("state") != "unknown", "clock", status), status.Get("state") != "unknown"}, nil
	case "ls":
		return readSession(core, func(core *Core) (Outcome, *SquadError) {
			jobs, warnings, err := ListCronJobs(core, cronFlag(flags, "squad"), now)
			if err != nil {
				return Outcome{}, err
			}
			return done(Obj("action", action, "jobs", jobsDocument(jobs), "warnings", warningsDocument(warnings))), nil
		})
	}
	selected, err := CallerSquad(core, cronFlag(flags, "squad"))
	if err != nil {
		return Outcome{}, err
	}
	id, _ := flags.Value("id")
	key := JobKey{selected.RoomID, id}
	if action == "show" {
		view, err := ShowCronJob(core, key, now)
		if err != nil {
			return Outcome{}, err
		}
		return done(Obj("action", action, "job", view.Document(), "warnings", warningsDocument(view.Warnings))), nil
	}
	actor, err := CronActor(core, identity)
	if err != nil {
		return Outcome{}, err
	}
	if action == "send" {
		shown, err := ShowCronJob(core, key, now)
		if err != nil {
			return Outcome{}, err
		}
		operation, gerr := newV4()
		if gerr != nil {
			return Outcome{}, newError("SQUAD_CRON_CLOCK_IO", rustIOError(gerr))
		}
		job, squad, receipt, err := RunCronManual(core, key, actor, shown.Job.Revision, operation)
		if err != nil {
			return Outcome{}, err
		}
		document := job.Document().Set("squad", squad)
		if shown.Job.display != "" {
			document.Set("displayId", shown.Job.display)
		}
		return done(Obj("action", "send", "job", document, "dispatch", receipt, "warnings", warningsDocument(shown.Warnings))), nil
	}
	member := func() (string, *SquadError) {
		name, _ := flags.Value("member")
		member, _, err := coreIdentity(core, name)
		return member.id, err
	}
	var change CronChange
	if action == "add" {
		zone, err := LocalZone()
		if err != nil {
			return Outcome{}, err
		}
		owner, err := member()
		if err != nil {
			return Outcome{}, err
		}
		schedule, err := cronScheduleFlags(flags, zone, now)
		if err != nil {
			return Outcome{}, err
		}
		message, _ := flags.Value("message")
		priority, err := cronPriorityFlags(flags, CronPriority{})
		if err != nil {
			return Outcome{}, err
		}
		change = CronChange{Priority: priority, Add: true, Squad: selected.Name, RoomID: selected.RoomID, OwnerID: owner, Message: message, Schedule: *schedule, Paused: flags.Flag("paused")}
	} else {
		shown, err := ShowCronJob(core, key, now)
		if err != nil {
			return Outcome{}, err
		}
		zone, _ := Str(shown.Job.Schedule.Document().Get("zone"))
		var mutation CronMutation
		switch action {
		case "edit":
			schedule, err := cronScheduleFlags(flags, zone, now)
			if err != nil {
				return Outcome{}, err
			}
			priority, err := cronPriorityFlags(flags, shown.Job.CronPriority)
			if err != nil {
				return Outcome{}, err
			}
			mutation = CronMutation{Kind: CronEdit, Priority: &priority, Message: cronFlag(flags, "message"), Schedule: schedule}
		case "rm":
			mutation.Kind = CronRemove
		case "pause":
			mutation.Kind = CronPauseJob
		case "resume":
			mutation.Kind = CronResume
		case "reassign":
			owner, err := member()
			if err != nil {
				return Outcome{}, err
			}
			mutation = CronMutation{Kind: CronReassign, OwnerID: owner}
		}
		change = CronChange{Key: key, ExpectedRevision: shown.Job.Revision, Mutation: mutation}
	}
	applied, err := ApplyCron(core, actor, change, now)
	if err != nil {
		return Outcome{}, err
	}
	return done(Obj("action", action, "job", applied.Job.Document(), "changed", applied.Changed, "warnings", warningsDocument(applied.Warnings))), nil
}

func cronNextText(job any) string {
	zone, ok := Str(Path(job, "schedule", "zone"))
	if !ok {
		zone = "UTC"
	}
	location, err := time.LoadLocation(zone)
	next, _ := Arr(Path(job, "nextMs"))
	var parts []string
	for _, value := range next {
		ms, ok := i64Of(value)
		if !ok || err != nil {
			continue
		}
		parts = append(parts, time.UnixMilli(ms).In(location).Format("2006-01-02 15:04"))
	}
	return strings.Join(parts, ", ")
}

// cronJobName names a job in both lists: c1 of its squad is j1 of tmt orch job.
func cronJobName(job any) string {
	squad, _ := Str(Path(job, "squad"))
	id, _ := Str(Path(job, "id"))
	name := squad + " " + id
	if display, _ := Str(Path(job, "displayId")); display != "" {
		name += " (" + display + " in tmt orch job)"
	}
	return name
}

// cronText is cron_command.rs text and cron_clock.rs text_at.
func cronText(document any, term clistyle.Terminal) string {
	text := func(value any) string { s, _ := Str(value); return s }
	var b strings.Builder
	switch action := text(Path(document, "action")); action {
	case "send":
		clistyle.WriteSuccess(&b, term, "Accepted "+cronJobName(Path(document, "job")))
	case "run":
		clistyle.WriteSuccess(&b, term, "Stopped clock")
	case "tick":
		clistyle.WriteDetail(&b, term, "cron tick", []clistyle.DetailField{{Label: "accepted", Value: Encode(Path(document, "accepted"))}})
	case "idle-scan":
		clistyle.WriteDetail(&b, term, "cron idle-scan", []clistyle.DetailField{{Label: "alerts", Value: Encode(Path(document, "accepted"))}})
	case "clock":
		clock := Path(document, "clock")
		state, ok := Str(Path(clock, "state"))
		if !ok {
			state = "unknown"
		}
		fields := []clistyle.DetailField{{Label: "state", Value: state}}
		if state == "running" {
			pane, ok := Str(Path(clock, "pane"))
			if !ok {
				pane = "(outside tmux)"
			}
			since := ""
			if ms, ok := i64Of(Path(clock, "sinceMs")); ok {
				since = clistyle.RelativeTime(time.Duration(max(time.Now().UnixMilli()-ms, 0)) * time.Millisecond)
			}
			fields = append(fields, clistyle.DetailField{Label: "pane", Value: pane}, clistyle.DetailField{Label: "pid", Value: Encode(Path(clock, "pid"))},
				clistyle.DetailField{Label: "since", Value: since})
		} else if state == "no clock" {
			fields = append(fields, clistyle.DetailField{Label: "start", Value: "tmt ops sq cron run"})
		}
		clistyle.WriteDetail(&b, term, "cron clock", fields)
	case "ls":
		jobs, _ := Arr(Path(document, "jobs"))
		squads := map[string][]any{}
		for _, job := range jobs {
			name := text(Path(job, "squad"))
			squads[name] = append(squads[name], job)
		}
		if len(squads) == 0 {
			clistyle.WriteList(&b, term, []clistyle.ListSection{{Title: "CRON", Count: intPtr(0), Rows: clistyle.NewTable(clistyle.ColumnDetail), Note: "(no jobs yet)"}})
		}
		names := make([]string, 0, len(squads))
		for name := range squads {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			rows := clistyle.NewTable(clistyle.ColumnFixed, clistyle.ColumnName, clistyle.ColumnDetail, clistyle.ColumnDetail, clistyle.ColumnFixed, clistyle.ColumnFixed)
			for _, job := range squads[name] {
				owner, ok := Str(Path(job, "owner"))
				if !ok {
					owner = "no owner"
				}
				state := Path(job, "state")
				if object, _ := job.(*Object); object != nil && object.Has("stateLabel") {
					state = object.Get("stateLabel")
				}
				rows.AddRow(clistyle.Cell{Text: text(Path(job, "id"))}, clistyle.Cell{Text: owner}, clistyle.Cell{Text: text(Path(job, "message"))},
					clistyle.Cell{Text: text(Path(job, "scheduleText")), Token: clistyle.TokenDim}, clistyle.Cell{Text: text(state)},
					clistyle.Cell{Text: cronNextText(job), Token: clistyle.TokenDim})
			}
			clistyle.WriteList(&b, term, []clistyle.ListSection{{Title: strings.ToUpper(name), Count: intPtr(len(squads[name])), Rows: rows}})
		}
	case "show":
		job := Path(document, "job")
		object, _ := job.(*Object)
		var fields []clistyle.DetailField
		for _, key := range []string{"owner", "state", "scheduleText", "message", "priority", "lowMaxWaitMs", "revision", "pause"} {
			value := Path(job, key)
			if (key == "pause" || key == "lowMaxWaitMs") && value == nil {
				continue
			}
			if key == "state" && object != nil && object.Has("stateLabel") {
				value = object.Get("stateLabel")
			}
			label := key
			if key == "lowMaxWaitMs" {
				label = "max wait"
				ms, _ := U64(value)
				value = (time.Duration(ms) * time.Millisecond).String()
			}
			if key == "scheduleText" {
				label = "schedule"
			}
			shown := "–"
			if s, ok := value.(string); ok {
				shown = s
			} else if value != nil {
				shown = Encode(value)
			}
			fields = append(fields, clistyle.DetailField{Label: label, Value: shown})
		}
		fields = append(fields, clistyle.DetailField{Label: "next", Value: cronNextText(job)}, clistyle.DetailField{Label: "zone", Value: text(Path(job, "schedule", "zone"))})
		clistyle.WriteDetail(&b, term, text(Path(job, "squad"))+" "+text(Path(job, "id")), fields)
	default:
		verb := map[string]string{"add": "Added", "edit": "Edited", "rm": "Removed", "pause": "Paused", "resume": "Resumed"}[action]
		if verb == "" {
			verb = "Reassigned"
		}
		clistyle.WriteSuccess(&b, term, verb+" "+cronJobName(Path(document, "job")))
	}
	return b.String()
}

// runCron dispatches the cron command after config loads.
func (a *app) runCron(sub *Matches) int {
	action := sub.Sub.Command.Spec.Name
	clocked := action == "run" || action == "tick"
	if clocked && a.clock == nil {
		return missingHandler(a.streams, "squad cron "+action)
	}
	outcome, err := func() (Outcome, *SquadError) {
		core, err := discoverCore()
		if err != nil {
			return Outcome{}, err
		}
		config, err := LoadConfig(core)
		if err != nil {
			return Outcome{}, err
		}
		if err := MigrateMe(core, config); err != nil {
			return Outcome{}, err
		}
		if clocked {
			document, err := a.clock(core, config, action == "run")
			if err != nil {
				return Outcome{}, err
			}
			return Outcome{document, document.Get("complete") != false}, nil
		}
		if action == "idle-scan" {
			document := IdleScan(core, config.Path(), time.Now().UnixMilli(), time.Local)
			return Outcome{document, document.Get("complete") != false}, nil
		}
		return runCronCommand(core, sub)
	}()
	return a.finishOutcome(outcome, err, func(term clistyle.Terminal) string {
		return cronText(outcome.Document, term)
	}, nil)
}
