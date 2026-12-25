package ops

import (
	"strconv"
	"strings"
	"time"
)

// IdleAlert is [squad.<name>.idle_alert]: the opt-in notice to a lead about
// a member idle too long (config/idle_alert.rs).
type IdleAlert struct {
	Enabled bool
	After   time.Duration
}

// IdleAlert reads a squad's idle alert, off with 30m by default.
func (c *Config) IdleAlert(squad string) (IdleAlert, *SquadError) {
	place := "squad." + squad + ".idle_alert"
	setting := IdleAlert{After: 30 * time.Minute}
	own, err := c.squadTable(squad)
	if err != nil {
		return IdleAlert{}, err
	}
	item := own.Get("idle_alert")
	if item == nil {
		return setting, nil
	}
	table, ok := TableLike(item)
	if !ok {
		return IdleAlert{}, invalidConfig("`" + place + "` must be a table.")
	}
	for _, key := range table.Keys() {
		value := table.Get(key)
		switch key {
		case "enabled":
			if setting.Enabled, ok = value.(bool); !ok {
				return IdleAlert{}, invalidConfig("`" + place + ".enabled` must be true or false.")
			}
		case "after":
			wrong := invalidConfig("`" + place + ".after` must be 5m-24h in whole s/m/h units, such as \"30m\".")
			text, ok := value.(string)
			if !ok || text == "" || !(text[0] >= '0' && text[0] <= '9') {
				return IdleAlert{}, wrong
			}
			after, ok := configDuration(text, "smh")
			if !ok || after < 5*time.Minute || after > 24*time.Hour {
				return IdleAlert{}, wrong
			}
			setting.After = after
		default:
			return IdleAlert{}, invalidConfig("`" + place + "." + key + "` is not an idle alert setting; use enabled and after.")
		}
	}
	return setting, nil
}

// IdleAlertSquads lists squads with idle_alert.enabled = true.
func (c *Config) IdleAlertSquads() []string {
	var names []string
	squads, _ := TableLike(c.document.Get("squad"))
	for _, name := range squads.Keys() {
		squad, _ := TableLike(squads.Get(name))
		alert, _ := TableLike(squad.Get("idle_alert"))
		if enabled, _ := alert.Get("enabled").(bool); enabled {
			names = append(names, name)
		}
	}
	return names
}

// Phase is a member's observed session phase (board/activity.rs).
type Phase uint8

const (
	PhaseUnknown Phase = iota
	PhaseWorking
	PhaseIdle
	PhaseEnded
	PhaseShell
	// PhasePaused: the agent is suspended, as by Ctrl-Z, until it is resumed.
	PhasePaused
)

// ObservedActivity is Core's public session activity of an ls row.
type ObservedActivity struct {
	Phase   Phase
	SinceMS *uint64
	LastMS  *uint64
	// HoldsTerminal: fg does not help a paused agent, as no shell has its pane.
	HoldsTerminal bool
}

const maxSafeMS = 1<<53 - 1

// ObservedActivityOf reads row.session.activity.
func ObservedActivityOf(row any) ObservedActivity {
	document := Path(row, "session", "activity")
	ms := func(key string) *uint64 {
		if value, ok := U64(Path(document, key)); ok && value <= maxSafeMS {
			return &value
		}
		return nil
	}
	state, _ := Str(Path(document, "state"))
	_, plain := Path(row, "plainProgram").(string)
	activity := ObservedActivity{LastMS: ms("lastActivityMs")}
	switch {
	case state == "ended":
		activity.Phase = PhaseEnded
	case plain:
		activity.Phase = PhaseShell
	case state == "working":
		activity.Phase = PhaseWorking
	case state == "idle":
		activity.Phase = PhaseIdle
	case state == "paused":
		activity.Phase = PhasePaused
		activity.HoldsTerminal = Path(document, "holdsTerminal") == true
	case Path(row, "presence") == "offline" && Path(row, "resume", "session") != nil:
		// Its terminal is gone, and its conversation can be resumed.
		activity.Phase = PhaseEnded
	}
	if activity.Phase == PhaseWorking || activity.Phase == PhaseIdle {
		activity.SinceMS = ms("sinceMs")
	}
	return activity
}

type idleException string

// idleOver is a member idle past the alert, possibly excepted.
type idleOver struct {
	sinceMS  uint64
	excepted idleException
	// stalePending: the row's pending held the alert back longer than
	// pendingExpiry thresholds, so it alerts anyway and names it.
	stalePending bool
}

// pendingExpiry is how many alert thresholds a row's pending exempts an
// idle member for. A pending that outlives it is likely stale (#7850);
// state = hold stays exempt: it is a deliberate park.
const pendingExpiry = 4

type idleWaiting struct {
	senders  map[string]bool
	complete bool
}

func waitingFromInbox(hasPerson bool, inbox *Window) idleWaiting {
	waiting := idleWaiting{senders: map[string]bool{}, complete: !hasPerson || inbox != nil && inbox.Complete}
	if inbox != nil {
		for sender := range waitingOnYou(inbox) {
			waiting.senders[sender] = true
		}
	}
	return waiting
}

func assessIdle(member *Member, setting IdleAlert, nowMS uint64, sleeping map[string]bool, waiting idleWaiting) (idleOver, bool) {
	if !setting.Enabled {
		return idleOver{}, false
	}
	activity := ObservedActivityOf(member.Seen)
	if activity.Phase != PhaseIdle || activity.SinceMS == nil || nowMS < *activity.SinceMS {
		return idleOver{}, false
	}
	since := *activity.SinceMS
	if nowMS-since < uint64(setting.After/time.Millisecond) {
		return idleOver{}, false
	}
	over := idleOver{sinceMS: since}
	pending, hasPending := member.Fields["pending"]
	state, hasState := member.Fields["state"]
	pendingSet := hasPending && strings.TrimSpace(pending) != ""
	// Past the expiry a pending no longer exempts; the other reasons still do.
	stale := pendingSet && nowMS-since >= pendingExpiry*uint64(setting.After/time.Millisecond)
	switch {
	case pendingSet && !stale:
		over.excepted = "pending"
	case waiting.senders[member.ID]:
		over.excepted = "waitingOnYou"
	case hasState && strings.EqualFold(state, "hold"):
		over.excepted = "hold"
	case sleeping[member.ID]:
		over.excepted = "sleep"
	case !waiting.complete:
		return idleOver{}, false
	}
	over.stalePending = stale && over.excepted == ""
	return over, true
}

// sleepingMembers are members whose orchestration state is sleep; failures read as none.
func sleepingMembers(core *Core, nowMS uint64) map[string]bool {
	sleeping := map[string]bool{}
	overview, err := core.API("orchestration.read", Obj("view", "overview", "rangeDays", Num(1), "atMs", Num(int64(nowMS))))
	if err != nil {
		return sleeping
	}
	members, _ := Arr(Path(overview, "members"))
	for _, member := range members {
		if state, _ := Str(Path(member, "effective", "state", "value")); state == "sleep" {
			if id, ok := Str(Path(member, "identityId")); ok {
				sleeping[id] = true
			}
		}
	}
	return sleeping
}

func idleOvers(members []*Member, setting IdleAlert, nowMS uint64, sleeping map[string]bool, waiting idleWaiting) map[string]idleOver {
	overs := map[string]idleOver{}
	for _, member := range members {
		if over, ok := assessIdle(member, setting, nowMS, sleeping, waiting); ok {
			overs[member.ID] = over
		}
	}
	return overs
}

// annotateIdle publishes the setting and marks rows idle past it.
func annotateIdle(document *Object, setting IdleAlert, overs map[string]idleOver) {
	squad, _ := document.Get("squad").(*Object)
	if squad == nil {
		squad = Obj()
		document.Set("squad", squad)
	}
	squad.Set("idleAlert", Obj("enabled", setting.Enabled, "afterMs", Num(int64(setting.After/time.Millisecond))))
	mark := func(row *Object) {
		id, _ := Str(row.Get("id"))
		over, ok := overs[id]
		if !ok {
			return
		}
		if over.excepted == "" {
			row.Set("idleAlert", Obj("state", "over", "sinceMs", Num(int64(over.sinceMS))))
		} else {
			row.Set("idleAlert", Obj("state", "excepted", "reason", string(over.excepted), "sinceMs", Num(int64(over.sinceMS))))
		}
	}
	if lead, ok := squad.Get("lead").(*Object); ok {
		mark(lead)
	}
	sections, _ := Arr(document.Get("sections"))
	for _, section := range sections {
		rows, _ := Arr(Path(section, "rows"))
		for _, row := range rows {
			if row, ok := row.(*Object); ok {
				mark(row)
			}
		}
	}
}

// idleThreshold is 30m, 1h or 90s.
func idleThreshold(after time.Duration) string {
	seconds := uint64(after / time.Second)
	switch {
	case seconds%3600 == 0:
		return strconv.FormatUint(seconds/3600, 10) + "h"
	case seconds%60 == 0:
		return strconv.FormatUint(seconds/60, 10) + "m"
	}
	return strconv.FormatUint(seconds, 10) + "s"
}

// idleDocumentLabel is "idle alert 30m" when the squad's alert is on.
func idleDocumentLabel(document any) (string, bool) {
	enabled, _ := Path(document, "squad", "idleAlert", "enabled").(bool)
	after, ok := U64(Path(document, "squad", "idleAlert", "afterMs"))
	if !ok || !enabled {
		return "", false
	}
	return "idle alert " + idleThreshold(time.Duration(after)*time.Millisecond), true
}

// requestAge is requests.rs age: 42s, 5m, 3h or 2d.
func requestAge(nowMS, thenMS uint64) string {
	seconds := uint64(0)
	if nowMS > thenMS {
		seconds = (nowMS - thenMS) / 1000
	}
	switch {
	case seconds < 60:
		return strconv.FormatUint(seconds, 10) + "s"
	case seconds < 3600:
		return strconv.FormatUint(seconds/60, 10) + "m"
	case seconds < 86400:
		return strconv.FormatUint(seconds/3600, 10) + "h"
	}
	return strconv.FormatUint(seconds/86400, 10) + "d"
}

// idleRowLabel is "◷ idle 42m" on a row past its alert.
func idleRowLabel(row any, nowMS uint64) (string, bool) {
	if state, _ := Str(Path(row, "idleAlert", "state")); state != "over" {
		return "", false
	}
	since, ok := U64(Path(row, "idleAlert", "sinceMs"))
	if !ok {
		return "", false
	}
	return "◷ idle " + requestAge(nowMS, since), true
}
