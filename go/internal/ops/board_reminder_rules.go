package ops

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// A plain scheduled reminder can target a whole team or one identity.
type reminderRule struct {
	compact                        bool
	name                           string
	id, target, cron, zone, prompt string
	enabled                        bool
	revision                       uint64
	actor, reason                  string
}

func (r reminderRule) definition() *Object {
	trigger := Obj("kind", "discipline", "mode", "compact")
	if !r.compact {
		trigger = Obj("kind", "discipline", "mode", "active", "cron", r.cron, "zone", r.zone)
	}
	def := Obj("mode", "enforce", "enabled", r.enabled, "trigger", trigger,
		"scope", Obj("seats", []any{r.target}), "check", Obj("kind", "none"), "output", Obj("prompt", r.prompt))
	if r.name != "" {
		def.Set("name", r.name)
	}
	return def
}

func (r reminderRule) title() string {
	if r.name != "" || r.revision == 0 {
		return singleLine(r.name)
	}
	label := strings.FieldsFunc(singleLine(r.id), func(ch rune) bool { return ch == '-' || ch == '_' })
	if len(label) == 0 || uuidLike(r.id) {
		return "Untitled reminder"
	}
	return capitalize(strings.Join(label, " "))
}

func (r reminderRule) state() string {
	if r.enabled {
		return "On"
	}
	return "Off"
}

func (r reminderRule) when() string {
	if r.compact {
		return "After compaction"
	}
	return singleLine(r.schedule() + " " + r.zone)
}

// Keep arbitrary cron expressions intact. Only translate exact fixed times.
func (r reminderRule) schedule() string {
	f := strings.Fields(r.cron)
	if len(f) == 5 && f[2] == "*" && f[3] == "*" && (f[4] == "*" || f[4] == "1-5") {
		m, em := strconv.Atoi(f[0])
		h, eh := strconv.Atoi(f[1])
		if em == nil && eh == nil && m >= 0 && m < 60 && h >= 0 && h < 24 && itoa(m) == f[0] && itoa(h) == f[1] {
			label := "Daily"
			if f[4] == "1-5" {
				label = "Weekdays"
			}
			return fmt.Sprintf("%s %02d:%02d", label, h, m)
		}
	}
	return r.cron
}

// Show the plain scheduled reminders separately from other Digest rules.
func readReminder(item any) (reminderRule, bool) {
	var r reminderRule
	r.name, _ = Str(Path(item, "name"))
	r.compact = Path(item, "trigger", "mode") == "compact"
	r.id, _ = Str(Path(item, "id"))
	r.revision, _ = U64(Path(item, "revision"))
	r.actor, _ = Str(Path(item, "actor"))
	r.reason, _ = Str(Path(item, "reason"))
	r.prompt, _ = Str(Path(item, "output", "prompt"))
	r.cron, _ = Str(Path(item, "trigger", "cron"))
	r.zone, _ = Str(Path(item, "trigger", "zone"))
	on, ok := Bool(Path(item, "enabled"))
	r.enabled = on
	seats, _ := Arr(Path(item, "scope", "seats"))
	if !ok || len(seats) != 1 || r.id == "" || r.revision == 0 || r.actor == "" || r.reason == "" || r.prompt == "" || (!r.compact && (r.zone == "" || r.cron == "")) {
		return r, false
	}
	r.target, _ = Str(seats[0])
	if r.target != "*" && !uuidLike(r.target) {
		return r, false
	}
	def := r.definition()
	for _, key := range def.Keys() {
		if !Equal(Path(item, key), def.Get(key)) {
			return r, false
		}
	}
	return r, true
}

func reminderList(doc any) ([]reminderRule, []otherRule, int, *SquadError) {
	items, ok := Arr(Path(doc, "items"))
	if !ok || len(items) > 256 || Path(doc, "more") == true {
		return nil, nil, 0, unavailable("Incomplete Digest rules. Refresh and try again.")
	}
	var rules []reminderRule
	var others []otherRule
	seen := map[string]bool{}
	for _, item := range items {
		id, _ := Str(Path(item, "id"))
		if id == "" || seen[id] {
			return nil, nil, 0, unavailable("Invalid Digest rule list.")
		}
		seen[id] = true
		if r, ok := readReminder(item); ok {
			rules = append(rules, r)
		} else if other, ok := readOtherRule(item); ok {
			others = append(others, other)
		}
	}
	return rules, others, len(items) - len(rules) - len(others), nil
}

type reminderTeam struct {
	room, name string
	members    []ManagementActor
}

func (t reminderTeam) label(id string) string {
	if id == "*" {
		return "Whole team"
	}
	for _, m := range t.members {
		if m.ID == id {
			return singleLine(m.Name)
		}
	}
	return singleLine(id)
}

func (a *boardApp) reminderTeams() []reminderTeam {
	var teams []reminderTeam
	if a.snapshot() == nil {
		return teams
	}
	roster := &a.snapshot().Roster
	for _, s := range roster.Squads {
		if s.RoomID == "" || s.Observation != ObservationComplete {
			continue
		}
		team := reminderTeam{room: s.RoomID, name: s.Name}
		for _, id := range s.Members {
			if m := roster.Members[id]; m != nil {
				team.members = append(team.members, ManagementActor{id, m.Name})
			}
		}
		if len(team.members) != len(s.Members) {
			continue
		}
		slices.SortFunc(team.members, func(x, y ManagementActor) int { return cmp.Compare(x.Name, y.Name) })
		teams = append(teams, team)
	}
	return teams
}

func (a *boardApp) openReminders() {
	if a.reminders != nil {
		return
	}
	room := ""
	if t := a.workspace.Selected; t != nil {
		room = t.Room
	}
	a.openActivityOverview()
	a.reminders = &reminderBoard{}
	a.loadReminders(room, 0)
}

func (a *boardApp) loadReminders(room string, step int) {
	p := a.reminders
	if p == nil || p.reading {
		return
	}
	teams := a.reminderTeams()
	p.multiple = len(teams) > 1
	p.hits = nil
	p.list = tui.Rect{}
	p.detail = tui.ScrollState{}
	p.other.detail = tui.ScrollState{}
	p.other.rows = nil
	i := slices.IndexFunc(teams, func(t reminderTeam) bool { return t.room == room })
	if len(teams) == 0 {
		p.problem = "No available squad. Add a squad in Agents, then refresh."
		p.rules, p.team, p.selected = nil, reminderTeam{}, ""
		return
	}
	team := teams[(max(i, 0)+step+len(teams))%len(teams)]
	if p.team.room != team.room {
		p.other.selected = ""
		p.selected = ""
		p.rules = nil
		p.hidden = 0
	}
	p.team = team
	p.reading = true
	p.problem = ""
	a.submit("", func(core *Core) func(*boardApp) {
		pin := Obj("team", team.room, "teamId", team.room)
		doc, err := core.API("digest.rules.list", pin)
		var rows []reminderRule
		var others []otherRule
		var missing bool
		var hidden int
		if err == nil {
			rows, others, hidden, err = reminderList(doc)
			if len(others) > 0 {
				counts, failure := core.API("digest.rules.counts", pin)
				missing = failure != nil || !joinOtherCounts(others, team.room, counts)
			}
		}
		return func(a *boardApp) {
			if a.reminders != p || p.team.room != team.room {
				return
			}
			p.reading = false
			if err != nil {
				p.problem = singleLine(err.Message)
				if strings.TrimSpace(p.problem) == "" {
					p.problem = "Could not read reminders."
				}
				p.rules = nil
				return
			}
			p.replace(rows, hidden)
			p.other.rows, p.other.missing = others, missing
			p.other.move(0)
		}
	})
}

func (p *reminderBoard) replace(rows []reminderRule, hidden int) {
	slices.SortFunc(rows, func(x, y reminderRule) int {
		if x.target == "*" && y.target != "*" {
			return -1
		}
		if y.target == "*" && x.target != "*" {
			return 1
		}
		return cmp.Or(cmp.Compare(p.team.label(x.target), p.team.label(y.target)), cmp.Compare(x.target, y.target), cmp.Compare(x.title(), y.title()), cmp.Compare(x.id, y.id))
	})
	p.rules, p.hidden = rows, hidden
	p.move(0)

}

// Equal titles for the same recipient are adjacent after replace sorts them.
func (p *reminderBoard) duplicateTitle(i int) bool {
	r := p.rules[i]
	for _, j := range []int{i - 1, i + 1} {
		if j >= 0 && j < len(p.rules) && r.target == p.rules[j].target && r.title() == p.rules[j].title() {
			return true
		}
	}
	return false
}

func (p *reminderBoard) currentRule(id string) (reminderRule, bool) {
	for _, r := range p.rules {
		if r.id == id {
			return r, true
		}
	}
	return reminderRule{}, false
}
