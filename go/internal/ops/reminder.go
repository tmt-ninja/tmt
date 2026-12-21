package ops

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// The lead's stale-row reminder (reminder.rs, staleness/preflight.rs):
// cached claims first, then one bounded observation that claims them.

// reminderNow is the monotonic clock for reminder deadline checks; tests may
// replace it to exercise exact boundary interleavings without sleeps.
var reminderNow = time.Now

// reminderTrace writes gate lines when TMT_OPS_REMINDER_DEBUG=1.
type reminderTrace struct{ out io.Writer }

func reminderTraceFromEnv(out io.Writer) reminderTrace {
	if value, _ := invoke.LookupEnv("TMT_OPS_REMINDER_DEBUG"); value == "1" {
		return reminderTrace{out}
	}
	return reminderTrace{}
}

func (t reminderTrace) enabled() bool { return t.out != nil }

func (t reminderTrace) gate(gate string, cacheAge *uint64, claim string) {
	if t.out == nil {
		return
	}
	age := "unknown"
	if cacheAge != nil {
		age = strconv.FormatUint(*cacheAge, 10)
	}
	fmt.Fprintf(t.out, "ops reminder gate=%s cache_age_ms=%s claim=%s\n", gate, age, claim)
}

type reminderCandidate struct {
	config     string
	squad      Squad
	cacheAgeMS uint64
}

// reminderCandidates are cached squads with an unclaimed stale generation
// for this lead, sorted by config path and squad name.
func reminderCandidates(directory, lead string, now uint64, deadline time.Time, trace reminderTrace) []reminderCandidate {
	var result []reminderCandidate
	entries, err := os.ReadDir(directory)
	if directory == "" || err != nil {
		trace.gate("cache-directory", nil, "not-attempted")
		return result
	}
	for _, entry := range entries[:min(len(entries), 128)] {
		if !reminderNow().Before(deadline) {
			trace.gate("cache-deadline", nil, "not-attempted")
			break
		}
		path := filepath.Join(directory, entry.Name())
		if filepath.Ext(path) != ".json" {
			continue
		}
		document := readStalenessCache(path)
		if document == nil {
			trace.gate("cache-read", nil, "not-attempted")
			continue
		}
		var cacheAge *uint64
		if at, ok := U64(document.Get("observedAtMs")); ok && at <= now {
			age := now - at
			cacheAge = &age
		}
		if document.Get("leadId") != lead {
			trace.gate("cache-lead", cacheAge, "not-attempted")
			continue
		}
		if cacheAge == nil {
			trace.gate("cache-time", nil, "not-attempted")
			continue
		}
		config, ok1 := Str(Path(document, "source", "config"))
		name, ok2 := Str(Path(document, "source", "squad"))
		room, ok3 := Str(Path(document, "source", "roomId"))
		if !ok1 || !ok2 || !ok3 || !filepath.IsAbs(config) || !validSquadName(name) || !uuidLike(room) {
			trace.gate("cache-source", cacheAge, "not-attempted")
			continue
		}
		if entry.Name() != sha256Hex([]byte(config))+"-"+room+".json" {
			trace.gate("cache-file-scope", cacheAge, "not-attempted")
			continue
		}
		if !reminderNow().Before(deadline) {
			trace.gate("cache-deadline", cacheAge, "not-attempted")
			break
		}
		read, err := ReadConfig(config)
		var settings Reminders
		if err == nil {
			settings, err = read.Reminders(name)
		}
		if err != nil {
			trace.gate("cache-settings", cacheAge, "not-attempted")
			continue
		}
		if !settings.Enabled {
			trace.gate("cache-disabled", cacheAge, "not-attempted")
			continue
		}
		pending := func(record any, needsActivity bool) bool {
			since, ok := U64(Path(record, "sinceMs"))
			if Path(record, "claimed") == true || !ok {
				return false
			}
			reasons, _ := Arr(Path(record, "reasons"))
			observed := stalenessAge(since, now, settings, reasons)
			return observed.Get("state") == "stale" && (!needsActivity || observed.Get("activityAfterUpdate") == true)
		}
		found := Path(document, "notes", "leadId") == lead && pending(Path(document, "notes"), false)
		members, _ := document.Get("members").(*Object)
		claimed := Path(document, "notes", "claimed") == true
		if members != nil {
			for _, key := range members.Keys() {
				found = found || pending(members.Get(key), true)
				claimed = claimed || Path(members.Get(key), "claimed") == true
			}
		}
		if found {
			result = append(result, reminderCandidate{config, Squad{Name: name, RoomID: room}, *cacheAge})
		} else if claimed {
			trace.gate("cache-not-pending", cacheAge, "previously-claimed")
		} else {
			trace.gate("cache-not-pending", cacheAge, "not-attempted")
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		if result[i].config != result[j].config {
			return result[i].config < result[j].config
		}
		return result[i].squad.Name < result[j].squad.Name
	})
	return result
}

// observeReminder reads the roster, notes and room window and claims.
func observeReminder(core *Core, configPath string, squad *Squad, settings Reminders, providers []*Provider, lead string, beforeClaim func() bool) ([]*Member, *StaleReminder, *SquadError) {
	observer := BeginStaleness(configPath, squad, settings)
	defer observer.Close()
	if !observer.Active() {
		return nil, nil, nil
	}
	members, roomInfo, err := squad.rosterSnapshot(core, roomName(squad.Name), false)
	if err != nil {
		return nil, nil, err
	}
	// A recreated room with the same name must not inherit an old claim.
	if Path(roomInfo, "id") != squad.RoomID {
		return nil, nil, nil
	}
	cached := LoadProviderCache(squad.Name)
	var notes any
	for _, member := range members {
		if member.IsLead() {
			if read, err := core.API("notes.read", Obj("identityId", member.ID)); err == nil {
				notes = read
			}
			break
		}
	}
	room, _ := RoomWindow(core, squad)
	_, reminder := observer.recordForReminder(members, providers, cached, notes, room, nowMS(), lead, beforeClaim)
	return members, reminder, nil
}

// ReminderContext reads input only when the caller has armed its group deadline.
func ReminderContext(in io.Reader, out, diagnostics io.Writer, deadline time.Time) int {
	trace := reminderTraceFromEnv(diagnostics)
	trace.gate("context-start", nil, "not-attempted")
	if deadline.IsZero() {
		trace.gate("process-group", nil, "not-attempted")
		return 0
	}
	input := readHookInput(in)
	lead, _ := Str(input.Get("identityId"))
	if input.Len() != 2 || !uuidLike(lead) {
		trace.gate("context-input", nil, "not-attempted")
		return 2
	}
	var summary any
	if line := reminderSummary(lead, deadline, trace); line != "" {
		summary = line
	}
	// A timed-out Core read can return before the group signal arrives.
	// An expired hook must not publish a successful empty answer, but a
	// summary whose claim was already committed must still be emitted.
	if summary == nil && !reminderNow().Before(deadline) {
		return 1
	}
	if _, err := io.WriteString(out, Encode(Obj("summary", summary))); err != nil {
		trace.gate("context-output", nil, "unknown")
		return 1
	}
	return 0
}

// reminderSummary is the one context line for lead, or "" when none is due
// or the budget runs out. Every claimed item is named in the line.
func reminderSummary(lead string, deadline time.Time, trace reminderTrace) string {
	candidates := reminderCandidates(cacheDirectory("staleness"), lead, nowMS(), deadline, trace)
	if !reminderNow().Before(deadline) {
		trace.gate("after-cache-deadline", nil, "not-attempted")
		return ""
	}
	if len(candidates) == 0 {
		trace.gate("no-cache-candidate", nil, "not-attempted")
		return ""
	}
	age := &candidates[0].cacheAgeMS
	core, err := discoverCore()
	if err != nil {
		trace.gate("core-discovery", age, "unknown")
		return ""
	}
	if _, set := invoke.LookupEnv(configLookupEnv); set {
		trace.gate("config-reentry", age, "not-attempted")
		return ""
	}
	// One invocation-scoped Core process shares the hook budget across
	// config, roster, notes and every history page, including shutdown.
	bounded := core.BoardReader()
	bounded.deadline = deadline
	defer bounded.CloseReader()
	config, err := LoadBoardConfig(bounded.BoardAPI())
	if err != nil {
		trace.gate("config-load", age, "unknown")
		return ""
	}
	for i := range candidates {
		candidate := &candidates[i]
		age := &candidate.cacheAgeMS
		if !reminderNow().Before(deadline) {
			trace.gate("candidate-deadline", age, "not-attempted")
			return ""
		}
		if candidate.config != config.Path() {
			trace.gate("config-changed", age, "not-attempted")
			continue
		}
		settings, err := config.Reminders(candidate.squad.Name)
		if err != nil {
			trace.gate("settings", age, "unknown")
			return ""
		}
		if !settings.Enabled {
			trace.gate("disabled", age, "not-attempted")
			continue
		}
		squad := &candidate.squad
		providers, err := config.Providers(squad.Name)
		if err != nil {
			trace.gate("providers", age, "unknown")
			return ""
		}
		trace.gate("observation-start", age, "not-attempted")
		aborted := false
		// Close and reap the shared Core session before publishing a claim so
		// shutdown latency cannot push a committed claim past the deadline.
		beforeClaim := func() bool {
			if err := bounded.CloseReader(); err != nil {
				trace.gate("before-claim-close", age, "not-attempted")
				aborted = true
				return false
			}
			if !reminderNow().Before(deadline) {
				trace.gate("before-claim-deadline", age, "not-attempted")
				aborted = true
				return false
			}
			return true
		}
		members, claim, err := observeReminder(bounded, config.Path(), squad, settings, providers, lead, beforeClaim)
		if err != nil {
			trace.gate("observation", age, "unknown")
			return ""
		}
		if aborted {
			return ""
		}
		if claim != nil {
			trace.gate("summary-ready", age, "committed")
			return reminderLine(squad.Name, claim, members)
		}
		trace.gate("no-claim", age, "none")
	}
	return ""
}

func reminderLine(squad string, claim *StaleReminder, members []*Member) string {
	var parts []string
	if claim.Notes {
		parts = append(parts, "stale lead notes")
	}
	if len(claim.Members) > 0 {
		var names []string
		for _, id := range claim.Members[:min(2, len(claim.Members))] {
			name := id
			for _, member := range members {
				if member.ID == id {
					name = member.Name
					break
				}
			}
			if name = oneLine(name, 40); name == "" {
				name = "unnamed member"
			}
			names = append(names, name)
		}
		more := ""
		if extra := len(claim.Members) - 2; extra > 0 {
			more = " (+" + strconv.Itoa(extra) + " others)"
		}
		parts = append(parts, strconv.Itoa(len(claim.Members))+" stale member rows: "+strings.Join(names, ", ")+more)
	}
	return "Squad " + squad + ": " + strings.Join(parts, "; ") + ". Review notes/task/state."
}
