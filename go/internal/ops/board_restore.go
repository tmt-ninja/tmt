package ops

import (
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The combined plan has no snapshot selector. Only a host from this read
// and Core's opaque token can cross back into a restore command.
type teamPlan struct {
	digest  string
	hosts   []teamHost
	members []teamMember
	windows uint64
	partial bool
}

type teamHost struct {
	id, title, reason string
	available         bool
}
type teamMember struct{ id, name, from, to, outcome, reason, next string }

func teamPlace(v any) (string, bool) {
	host, ok := Str(Path(v, "host"))
	session, known := Str(Path(v, "session"))
	place := teamHostName(host)
	if session != "" {
		if place != "" {
			place += " / "
		}
		place += session
	}
	return recoverySafe(place), ok && known
}

func teamHostName(host string) string {
	switch host {
	case "rex":
		return "Rex"
	case "pty":
		return "Built-in terminal"
	case "herdr":
		return "Herdr"
	}
	return host
}

func decodeTeamPlan(doc *Object, j recoveryJob, success bool) (*recoveryOutcome, *SquadError) {
	p := &teamPlan{digest: str(doc, "digest"), partial: !success}
	hosts, hostsOK := Arr(doc.Get("hosts"))
	members, membersOK := Arr(doc.Get("members"))
	total, totalOK := U64(doc.Get("total"))
	truncated, truncatedOK := Bool(doc.Get("truncated"))
	windows, windowsOK := U64(doc.Get("plainWindows"))
	if !hostsOK || !membersOK || !totalOK || total != uint64(len(members)) || !truncatedOK || truncated || !windowsOK ||
		!strings.HasPrefix(p.digest, "plan:") || len(p.digest) == 5 || strings.ContainsAny(p.digest, "\x00\n\r") || j.plan == nil && !success {
		return nil, recoveryInvalid()
	}
	p.windows = windows
	seen := map[string]bool{}
	allowed := j.host == ""
	for _, v := range hosts {
		id, _ := Str(Path(v, "host"))
		title, _ := Str(Path(v, "title"))
		available, ok := Bool(Path(v, "available"))
		reason, _ := Str(Path(v, "reason"))
		if !ok || !validHost(id) || seen[id] || title == "" || !available && reason == "" {
			return nil, recoveryInvalid()
		}
		seen[id] = true
		if id == "herdr" {
			continue
		}
		if id == j.host && available {
			allowed = true
		}
		if id == "pty" || id == "rex" {
			title = teamHostName(id)
		}
		p.hosts = append(p.hosts, teamHost{id, recoverySafe(title), recoverySafe(reason), available})
	}
	if j.plan == nil && !allowed {
		return nil, recoveryInvalid()
	}
	expected := map[string]bool{}
	if j.plan != nil {
		if j.plan.digest != p.digest || len(j.plan.members) != len(members) {
			return nil, recoveryInvalid()
		}
		for _, member := range j.plan.members {
			expected[member.id] = true
		}
	}
	clear(seen)
	for _, v := range members {
		id, _ := Str(Path(v, "identityId"))
		name, _ := Str(Path(v, "name"))
		from, fromOK := teamPlace(Path(v, "from"))
		to, toOK := teamPlace(Path(v, "to"))
		outcome, _ := Str(Path(v, "outcome"))
		reason, _ := Str(Path(v, "reason"))
		next, _ := Str(Path(v, "nextStep"))
		if id == "" || seen[id] || !fromOK || !toOK || j.plan != nil && !expected[id] {
			return nil, recoveryInvalid()
		}
		seen[id] = true
		switch outcome {
		case "starts", "stays", "missing":
			if j.plan != nil {
				return nil, recoveryInvalid()
			}
		case "started", "stayed", "failed":
			if j.plan == nil {
				return nil, recoveryInvalid()
			}
		default:
			return nil, recoveryInvalid()
		}
		if (outcome == "missing" || outcome == "failed") && reason == "" {
			return nil, recoveryInvalid()
		}
		if name == "" {
			name = id
		}
		p.members = append(p.members, teamMember{id, recoverySafe(name), from, to, outcome, recoverySafe(reason), recoverySafe(next)})
	}
	return &recoveryOutcome{team: p}, nil
}

type teamStage int

const (
	teamWhere teamStage = iota
	teamPreview
	teamResults
)
const inPlace = ":original"

type teamRestore struct {
	stage                            teamStage
	host, notice, readError, started string
	plan                             *teamPlan
	dialog                           tui.DialogState
	hits                             tui.DialogHits
	list                             tui.ListState
	frame                            tui.ListFrame
	scroll                           tui.ScrollState
}

func (c *recoveryController) teamLoaded(job recoveryJob, out *recoveryOutcome, err *SquadError) *recoveryTask {
	r := c.team
	if r == nil {
		return nil
	}
	if err != nil {
		if job.plan != nil && err.Code == "WORKSPACE_PLAN_CHANGED" {
			*r = teamRestore{stage: teamPreview, host: job.host, notice: "Plan changed. Nothing started. Review the new plan."}
			return c.read(recoveryJob{kind: recoveryJobTeam, host: r.host})
		}
		message := recoverySafe(err.Message)
		if job.plan == nil {
			if err.Code == "SQUAD_CORE_UNAVAILABLE" {
				message = "Could not read the restore plan. Nothing started."
			}
			r.readError = message
		} else {
			r.stage = teamResults
			if err.Code == "WORKSPACE_RESTORE_RUNNING" {
				message = "A restore is already running. Check Agents for progress."
			} else {
				message = "No report came back, so it is not known who started. Check Agents before you retry. " + message
				c.unknown = &message
			}
		}
		r.plan = nil
		if job.plan != nil {
			r.notice = message
		}
	} else {
		r.plan = out.team
		if job.plan != nil {
			r.stage = teamResults
			r.notice = ""
		}
	}
	r.dialog = tui.DialogState{}
	r.scroll = tui.ScrollState{}
	return nil
}

func (c *recoveryController) teamBack() *recoveryTask {
	if c.team.stage == teamPreview {
		c.team = &teamRestore{}
		return c.read(recoveryJob{kind: recoveryJobTeam})
	}
	c.team = nil
	c.unknown = nil
	return c.refresh()
}

func (c *recoveryController) teamInput(event tui.Event, now uint64) *recoveryTask {
	r := c.team
	buttons := r.buttons()
	if r.dialog.Focus.Kind != tui.FocusButtons {
		r.dialog = tui.NewDialogState(nil, buttons)
	}
	var input tui.DialogInput
	switch event.Kind {
	case tui.EventMouse:
		if r.hits.Outer.Width == 0 {
			return nil
		}
		input = r.dialog.Mouse(event.Mouse, r.hits, buttons)
	case tui.EventKey:
		if event.Key.Kind != tui.KeyPress {
			return nil
		}
		kind := tui.DialogList
		switch event.Key.Code.Kind {
		case tui.KeyLeft, tui.KeyRight, tui.KeyEnter:
			kind = tui.DialogConfirm
		}
		input = r.dialog.Key(kind, event.Key, nil, buttons)
	default:
		return nil
	}
	if input.Kind == tui.DialogInputCancel {
		if c.task != nil || r.stage == teamResults {
			if c.task != nil && !c.task.job.writes() {
				// Forget the read before cancellation. A completed event may already
				// be on the way, and loaded accepts only the current task.
				c.task.dropped.Store(true)
				c.task, c.pending = nil, ""
			}
			c.close()
			return nil
		}
		c.invalidate()
		return c.teamBack()
	}
	if c.task != nil || !c.readable {
		return nil
	}
	if input.Kind != tui.DialogInputChoose {
		if r.stage == teamWhere && r.plan != nil {
			// Page through long unavailable reasons even beyond the last enabled host.
			if event.Kind == tui.EventKey && (event.Key.Code.Kind == tui.KeyPageDown || event.Key.Code.Kind == tui.KeyPageUp) {
				r.list.Scroll.Input(event)
			} else if change := r.list.Input(event, r.frame); change != nil {
				r.frame = tui.ListFrame{}
				r.dialog = tui.NewDialogState(nil, buttons)
			}
		} else {
			r.scroll.Input(event)
		}
		return nil
	}
	c.invalidate()
	if input.Index == 0 && r.readError != "" {
		r.readError = ""
		return c.read(recoveryJob{kind: recoveryJobTeam, host: r.host})
	}
	if input.Index != 0 || r.plan == nil || r.stage == teamResults {
		return c.teamBack()
	}
	if r.stage == teamWhere {
		id, ok := r.list.Selected()
		if !ok {
			return nil
		}
		// Reveal an offscreen choice before accepting it.
		visible := false
		for _, row := range r.frame.Geometry {
			if row.ID == id {
				visible = true
				break
			}
		}
		if !visible || r.frame.Offset != r.list.Scroll.Offset() {
			r.frame = tui.ListFrame{}
			return nil
		}
		if id == inPlace {
			*r = teamRestore{stage: teamPreview, plan: r.plan}
			return nil
		}
		*r = teamRestore{stage: teamPreview, host: id}
		return c.read(recoveryJob{kind: recoveryJobTeam, host: id})
	}
	r.notice = ""
	r.started = time.UnixMilli(int64(now)).In(c.zone).Format("15:04")
	return c.issue(recoveryJob{kind: recoveryJobTeam, host: r.host, plan: r.plan})
}
