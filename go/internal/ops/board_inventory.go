package ops

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// boardInventory is the global identity listing the refresh worker holds
// (board/inventory.rs): each agent's public parameters. Its reader and the
// mention candidates join with Talk.
type boardInventory struct {
	agents map[string]inventoryAgent
	names  map[byte][]mentionName
	err    *string
	// candidates are the mention picker's agents, sorted by label, kind and id.
	candidates []tui.Candidate
	// terminals are the listed member terminals transcripts name, and the
	// ones the board saw end (mentions.rs sync_terminal_links).
	terminals      map[string]terminalLink
	endedTerminals map[string]bool
	// generation follows only inputs used to resolve transcript links.
	generation uint64
}

// Keep the last good listing on error. Refresh live session parameters even
// when the same identities and names can keep their resolved message links.
func (a *boardApp) installInventory(next *boardInventory) {
	old := &a.references
	if next == nil || next.err != nil && old.err == nil && len(old.agents) > 0 {
		return
	}
	updated := *next
	updated.generation = old.generation
	updated.terminals, updated.endedTerminals = old.terminals, old.endedTerminals
	if !sameOptional(old.err, next.err) || !maps.EqualFunc(old.agents, next.agents, func(x, y inventoryAgent) bool {
		return x.name == y.name && x.canonical == y.canonical
	}) {
		updated.generation++
	} else {
		updated.names = old.names
	}
	a.references = updated
	a.syncTerminalLinks()
}

type inventoryAgent struct {
	parameters *Object
	name       string
	// canonical is Core's canonical name, empty when it does not say.
	canonical string
	// runtime and model are read once from the row (inventory.rs Agent).
	runtime, model *string
	// Core publishes the hue per identity. Charts and header chips use different roles.
	hue string
}

var inventoryKeys = []string{"runningDriver", "pane", "driverSupport", "resume", "location", "session", "plainProgram", "operation", "headless", "wait", "questionLost"}

// inventoryFromListed reads `identities` rows with an id and a name.
func inventoryFromListed(listed *Object) boardInventory {
	inventory := boardInventory{agents: map[string]inventoryAgent{}}
	candidates := map[string]tui.Candidate{}
	rows, _ := listed.Get("identities").([]any)
	for _, value := range rows {
		row, ok := value.(*Object)
		if !ok {
			continue
		}
		id, okID := Str(row.Get("id"))
		name, okName := Str(row.Get("name"))
		if !okID || !okName {
			continue
		}
		parameters := &Object{}
		for _, key := range inventoryKeys {
			if row.Has(key) {
				parameters.Set(key, row.Get(key))
			}
		}
		canonical, _ := Str(row.Get("canonicalName"))
		hue, _ := Str(row.Get("hue"))
		agent := inventoryAgent{parameters: parameters, name: name, canonical: canonical, hue: hue}
		if text, ok := Str(row.Get("runningDriver")); ok {
			agent.runtime = &text
		}
		if model, ok := resumeModel(row.Get("resume")); ok {
			agent.model = &model
		}
		inventory.agents[id] = agent
		candidates["agent:"+id] = tui.Candidate{ID: "agent:" + id, Kind: "agent", Label: name, Insertion: mentionTrigger + agent.mention()}
	}
	inventory.names = indexMentionNames(inventory.agents)
	for _, candidate := range candidates {
		inventory.candidates = append(inventory.candidates, candidate)
	}
	slices.SortFunc(inventory.candidates, func(a, b tui.Candidate) int {
		return cmp.Or(strings.Compare(a.Label, b.Label), strings.Compare(a.Kind, b.Kind), strings.Compare(a.ID, b.ID))
	})
	return inventory
}

// mention is the name a mention uses: Core's canonical name, else the name.
func (a inventoryAgent) mention() string {
	if a.canonical == "" {
		return a.name
	}
	return a.canonical
}

// sessionEvidence is a member's read-only public session observation
// (member_session/model.rs); remembered coordinates grant no launch.
type sessionEvidence struct {
	host, hostSession, window, driver, session, support, err *string
	stale, unbound                                           *bool
	conflict                                                 *memberConflict
}

func nonEmpty(value any) *string {
	if text, ok := value.(string); ok && text != "" {
		return &text
	}
	return nil
}

func evidenceFromAgent(agent *inventoryAgent, err *string) sessionEvidence {
	if agent == nil {
		message := "Member observation unavailable"
		if err != nil {
			message = *err
		}
		return sessionEvidence{err: &message}
	}
	v := agent.parameters
	evidence := sessionEvidence{
		host: nonEmpty(Path(v, "location", "host")), hostSession: nonEmpty(Path(v, "location", "session")),
		window: nonEmpty(Path(v, "location", "window")), driver: nonEmpty(Path(v, "resume", "driver")),
		session: nonEmpty(Path(v, "resume", "session")), support: nonEmpty(v.Get("driverSupport")), err: err, conflict: readMemberConflict(v),
	}
	if resume, ok := v.Get("resume").(*Object); ok && resume.Has("staleAtMs") {
		stale := resume.Get("staleAtMs")
		if stale == nil {
			evidence.stale = ptr(false)
		} else if _, ok := U64(stale); ok {
			evidence.stale = ptr(true)
		}
	}
	if unbound, ok := Path(v, "session", "unbound").(bool); ok {
		evidence.unbound = &unbound
	}
	return evidence
}

func (e sessionEvidence) remembered() bool {
	return e.err == nil && e.support != nil && *e.support == "full" && e.stale != nil && !*e.stale && e.driver != nil && e.session != nil
}

func (e sessionEvidence) isUnbound() bool { return e.err == nil && e.unbound != nil && *e.unbound }

// settledInPane: a command to run in the agent's own pane comes before any
// resume or move.
func (e sessionEvidence) settledInPane() bool { return e.conflict != nil || e.isUnbound() }

func orDash(value *string) string {
	if value == nil {
		return "—"
	}
	return *value
}

func (e sessionEvidence) compact() string {
	// The host session (often the squad name) belongs in session details.
	if e.isUnbound() {
		return clistyle.MarkWarning.Symbol() + " " + orDash(e.host)
	}
	return orDash(e.host)
}

func (e sessionEvidence) lines(now uint64, last *uint64, clock *frameClock) []string {
	host := "unavailable"
	if e.host != nil {
		host = *e.host
	}
	lines := []string{"Host: " + host}
	if e.hostSession != nil {
		lines = append(lines, "Host session: "+*e.hostSession)
	}
	if e.window != nil {
		lines = append(lines, "Host window: "+*e.window)
	}
	status := "Session unavailable · no admitted remembered session"
	switch {
	case e.err != nil:
		status = "Session unavailable · observation failed"
	case e.conflict != nil:
		status = "Still runs in pane " + e.conflict.pane + ", which lost its mark · settle it there"
	case e.isUnbound():
		status = "Session unbound · the provider session is not bound to this identity"
	case e.remembered():
		status = "Session remembered · checked on launch"
	case e.stale != nil && *e.stale:
		status = "Session unavailable · remembered session is stale"
	case e.support != nil && *e.support == "basic":
		status = "Session unavailable · basic driver"
	}
	lines = append(lines, status)
	if e.conflict == nil && e.isUnbound() && !e.remembered() {
		lines = append(lines, "Copy unavailable · needs a fresh remembered session from a full driver.")
	}
	if e.driver != nil {
		lines = append(lines, "Remembered driver: "+*e.driver)
	}
	if e.session != nil {
		lines = append(lines, "Remembered session: "+*e.session)
	}
	activity := "unavailable"
	if last != nil {
		activity = clock.age(now, *last) + " ago"
	}
	lines = append(lines, "Last activity: "+activity)
	if e.err != nil {
		lines = append(lines, "Observation unavailable: "+*e.err)
	}
	return lines
}

func (a *boardApp) memberSessionEvidence(id string) sessionEvidence {
	if agent, ok := a.references.agents[id]; ok {
		return evidenceFromAgent(&agent, a.references.err)
	}
	return evidenceFromAgent(nil, a.references.err)
}

// lastTool is the agent a member runs or, once it ended, the one it
// remembers or last asked for.
func (a inventoryAgent) lastTool() string {
	for _, path := range [][]string{{"runningDriver"}, {"resume", "driver"}, {"operation", "driver"}} {
		if tool, ok := Str(Path(a.parameters, path...)); ok && tool != "" {
			return tool
		}
	}
	return ""
}
