package ops

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"sort"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Row staleness (staleness.rs): how long a member's task and state have
// stayed unchanged, kept per config and room in a locked cache file.

const (
	stalenessFileLimit  = 512 * 1024
	stalenessMembers    = 128
	stalenessVersion    = 1
	watermarkIntervalMS = 60_000
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func stalenessAge(since, now uint64, settings Reminders, reasons []any) *Object {
	if now < since {
		return unavailableStaleness("unknown")
	}
	age := now - since
	state := "fresh"
	if age >= uint64(settings.StaleAfter.Milliseconds()) {
		state = "stale"
	}
	return Obj("state", state, "unchangedSinceMs", Num(int64(since)), "ageMs", Num(int64(age)),
		"activityAfterUpdate", len(reasons) > 0, "reasons", reasons)
}

// StalenessSnapshot is what one observation found per member and for notes.
type StalenessSnapshot struct {
	members  map[string]*Object
	notes    *Object
	fallback *Object
}

func unavailableSnapshot(state string) *StalenessSnapshot {
	return &StalenessSnapshot{members: map[string]*Object{}, notes: unavailableStaleness(state), fallback: unavailableStaleness(state)}
}

// Apply writes each row's staleness and the notes staleness.
func (s *StalenessSnapshot) Apply(document *Object) {
	eachRow(document, func(row *Object) {
		value := s.fallback
		if id, ok := Str(row.Get("id")); ok {
			if found, ok := s.members[id]; ok {
				value = found
			}
		}
		row.Set("staleness", value.Clone())
	})
	squad, _ := document.Get("squad").(*Object)
	if squad == nil {
		squad = Obj()
		document.Set("squad", squad)
	}
	squad.Set("notesStaleness", s.notes.Clone())
}

// StalenessObserver holds the squad's cache lock for one observation.
type StalenessObserver struct {
	settings Reminders
	path     string
	lock     *os.File
	document *Object
	// claimed is a reminder's document, held back with the lock until
	// CommitClaim, so a claim is never on disk before its line is published.
	claimed []byte
}

// BeginStaleness locks <cache>/tmt-ops/staleness/<config digest>-<room>.json.
// Any failure leaves the observer inactive: rows read unknown.
func BeginStaleness(configPath string, squad *Squad, settings Reminders) *StalenessObserver {
	return beginStalenessIn(configPath, squad, settings, cacheDirectory("staleness"))
}

func beginStalenessIn(configPath string, squad *Squad, settings Reminders, directory string) *StalenessObserver {
	observer := &StalenessObserver{settings: settings}
	if !settings.Enabled || directory == "" || !uuidLike(squad.RoomID) {
		return observer
	}
	name := sha256Hex([]byte(configPath)) + "-" + squad.RoomID
	path := filepath.Join(directory, name+".json")
	if os.MkdirAll(directory, 0o700) != nil {
		return observer
	}
	dir, err := os.Open(directory)
	if err != nil {
		return observer
	}
	lock, err := sys.OpenEntryNoFollow(dir, name+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	dir.Close()
	if err != nil {
		return observer
	}
	info, err := lock.Stat()
	locked := false
	if err == nil && info.Mode().IsRegular() {
		locked, _ = sys.TryLockExclusive(lock)
	}
	if !locked {
		lock.Close()
		return observer
	}
	observer.document = readStalenessCache(path)
	if observer.document == nil {
		observer.document = Obj("version", Num(stalenessVersion), "members", Obj())
	}
	observer.document.Set("source", Obj("config", configPath, "squad", squad.Name, "roomId", squad.RoomID))
	observer.path, observer.lock = path, lock
	return observer
}

// Active reports a held cache lock.
func (o *StalenessObserver) Active() bool { return o.path != "" }

// Close releases the lock and drops a claim that was not committed.
func (o *StalenessObserver) Close() {
	o.claimed = nil
	if o.lock != nil {
		o.lock.Close()
		o.lock = nil
	}
}

func readStalenessCache(path string) *Object {
	file, err := sys.OpenReadOnlyNoFollow(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > stalenessFileLimit {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(file, stalenessFileLimit+1))
	if err != nil || len(data) > stalenessFileLimit {
		return nil
	}
	value, err := Decode(data)
	document, ok := value.(*Object)
	if err != nil || !ok || Encode(document.Get("version")) != "1" {
		return nil
	}
	if _, ok := document.Get("members").(*Object); !ok {
		return nil
	}
	return document
}

var reasonNames = []string{"pr_link_changed", "pr_opened", "pr_merged", "member_final", "member_idle"}

func addReason(reasons []any, reason string) []any {
	for _, item := range reasons {
		if item == reason {
			return reasons
		}
	}
	return append(reasons, reason)
}

func u64At(value any, keys ...string) (uint64, bool) { return U64(Path(value, keys...)) }

// Record observes members and notes, updates the cache and closes the observer.
func (o *StalenessObserver) Record(members []*Member, providers []*Provider, fields *ProviderCache, notes any, room *Window, now uint64) *StalenessSnapshot {
	snapshot, _ := o.record(members, providers, fields, notes, room, now, false)
	return snapshot
}

// CommitClaim writes the document RecordForReminder claimed and releases
// the lock. It reports whether the claim is now on disk.
func (o *StalenessObserver) CommitClaim() bool {
	defer o.Close()
	return o.claimed != nil && cacheReplace(o.path, o.claimed) == nil
}

// StaleReminder is exactly the generations CommitClaim commits as claimed.
type StaleReminder struct {
	Members []string
	Notes   bool
}

// RecordForReminder also claims stale generations for the hook reminder,
// only when lead is the squad's single lead. A returned reminder keeps the
// observer locked until CommitClaim or Close.
func (o *StalenessObserver) RecordForReminder(members []*Member, providers []*Provider, fields *ProviderCache, notes any, room *Window, now uint64, lead string) (*StalenessSnapshot, *StaleReminder) {
	var leads []*Member
	for _, member := range members {
		if member.IsLead() {
			leads = append(leads, member)
		}
	}
	if len(leads) != 1 || leads[0].ID != lead {
		o.Close()
		return unavailableSnapshot("unknown"), nil
	}
	return o.record(members, providers, fields, notes, room, now, true)
}

// claimGenerations marks stale, active members and stale notes as claimed.
func claimGenerations(document *Object, snapshot *StalenessSnapshot) *StaleReminder {
	reminder := &StaleReminder{}
	ids := make([]string, 0, len(snapshot.members))
	for id := range snapshot.members {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	stored, _ := document.Get("members").(*Object)
	for _, id := range ids {
		age := snapshot.members[id]
		entry, _ := Path(stored, id).(*Object)
		if Path(age, "state") == "stale" && Path(age, "activityAfterUpdate") == true && entry != nil && entry.Get("claimed") != true {
			entry.Set("claimed", true)
			reminder.Members = append(reminder.Members, id)
		}
	}
	// Notes need no activity evidence; stale member rows do.
	if notes, _ := document.Get("notes").(*Object); Path(snapshot.notes, "state") == "stale" && notes != nil && notes.Get("claimed") != true {
		notes.Set("claimed", true)
		reminder.Notes = true
	}
	if len(reminder.Members) == 0 && !reminder.Notes {
		return nil
	}
	return reminder
}

func (o *StalenessObserver) record(members []*Member, providers []*Provider, fields *ProviderCache, notes any, room *Window, now uint64, claim bool) (*StalenessSnapshot, *StaleReminder) {
	held := false
	defer func() {
		if !held {
			o.Close()
		}
	}()
	if !o.settings.Enabled {
		return unavailableSnapshot("disabled"), nil
	}
	if o.path == "" || len(members) > stalenessMembers {
		return unavailableSnapshot("unknown"), nil
	}
	previous := o.document.Clone()
	observedAt, hasObserved := u64At(o.document, "observedAtMs")
	rollback := hasObserved && observedAt > now
	if rollback {
		o.document.Set("members", Obj())
		o.document.Set("notes", nil)
	}
	snapshot := unavailableSnapshot("unknown")
	retained := Obj()
	for _, member := range members {
		task, hasTask := member.Fields["task"]
		state, hasState := member.Fields["state"]
		if !hasTask && !hasState {
			continue
		}
		var taskValue, stateValue any
		if hasTask {
			taskValue = task
		}
		if hasState {
			stateValue = state
		}
		fingerprint := sha256Hex([]byte(Encode([]any{taskValue, stateValue})))
		old := Path(o.document, "members", member.ID)
		oldFingerprint, _ := Str(Path(old, "fingerprint"))
		same := Path(old, "fingerprint") != nil && oldFingerprint == fingerprint
		since := now
		oldSince, hasOldSince := u64At(old, "sinceMs")
		if same && hasOldSince && oldSince <= now {
			since = oldSince
		}
		reasons := []any{}
		if same {
			if items, ok := Arr(Path(old, "reasons")); ok && len(items) <= 5 {
				valid := true
				for _, item := range items {
					name, _ := item.(string)
					valid = valid && containsString(reasonNames, name)
				}
				if valid {
					reasons = append(reasons, items...)
				}
			}
		}
		var link any
		if value, ok := member.Fields["pr_link"]; ok {
			link = sha256Hex([]byte(value))
		}
		previousLink, hasPreviousLink := Str(Path(old, "prLink"))
		oldObject, _ := old.(*Object)
		sameLink := hasPreviousLink == (link != nil) && (link == nil || previousLink == link)
		if same && since < now && oldObject.Has("prLink") && !sameLink {
			reasons = addReason(reasons, "pr_link_changed")
		}
		states := Obj()
		if same && sameLink {
			if object, ok := Path(old, "prStates").(*Object); ok {
				states = object.Clone()
			}
		}
		current := fields.GithubPRStates(providers, member, now)
		for _, field := range sortedKeys(current) {
			value := current[field]
			if previousState, ok := Str(states.Get(field)); same && since < now && ok && previousState != value {
				switch value {
				case "open":
					reasons = addReason(reasons, "pr_opened")
				case "merged":
					reasons = addReason(reasons, "pr_merged")
				}
			}
			states.Set(field, value)
		}
		idle := Path(member.Seen, "session", "activity")
		if idleState, _ := Str(Path(idle, "state")); same && idleState == "idle" {
			at, atOK := u64At(idle, "sinceMs")
			last, lastOK := u64At(idle, "lastActivityMs")
			if atOK && lastOK && at > since && at <= last && last <= now {
				reasons = addReason(reasons, "member_idle")
			}
		}
		if room != nil {
			for _, item := range room.Items {
				kind, _ := Str(Path(item, "kind"))
				recipient, _ := Str(Path(item, "recipientId"))
				status, _ := Str(Path(item, "final", "status"))
				at, ok := u64At(item, "final", "submittedAtMs")
				if kind == "request" && recipient == member.ID && (status == "retained" || status == "expired" || status == "unavailable") && ok && at > since && at <= now {
					reasons = addReason(reasons, "member_final")
					break
				}
			}
		}
		if rollback || same && hasOldSince && oldSince > now {
			snapshot.members[member.ID] = unavailableStaleness("unknown")
		} else {
			snapshot.members[member.ID] = stalenessAge(since, now, o.settings, reasons)
		}
		claimed, _ := Path(old, "claimed").(bool)
		retained.Set(member.ID, Obj("fingerprint", fingerprint, "sinceMs", Num(int64(since)), "prLink", link,
			"prStates", states, "reasons", reasons, "claimed", same && claimed))
	}
	o.document.Set("members", retained)
	var lead *Member
	for _, member := range members {
		if member.IsLead() {
			lead = member
			break
		}
	}
	if lead == nil {
		o.document.Set("leadId", nil)
		o.document.Set("notes", nil)
	} else {
		o.document.Set("leadId", lead.ID)
		owner, _ := Str(Path(notes, "identityId"))
		content, hasContent := Str(Path(notes, "content"))
		if notes != nil && owner == lead.ID && hasContent {
			fingerprint := sha256Hex([]byte(content))
			old := o.document.Get("notes")
			oldLead, _ := Str(Path(old, "leadId"))
			oldFingerprint, _ := Str(Path(old, "fingerprint"))
			same := oldLead == lead.ID && Path(old, "leadId") != nil && oldFingerprint == fingerprint && Path(old, "fingerprint") != nil
			oldSince, hasOldSince := u64At(old, "sinceMs")
			future := same && hasOldSince && oldSince > now
			since := now
			if same && hasOldSince && oldSince <= now {
				since = oldSince
			}
			claimed, _ := Path(old, "claimed").(bool)
			o.document.Set("notes", Obj("leadId", lead.ID, "fingerprint", fingerprint, "sinceMs", Num(int64(since)), "claimed", same && claimed))
			if rollback || future {
				snapshot.notes = unavailableStaleness("unknown")
			} else {
				snapshot.notes = stalenessAge(since, now, o.settings, []any{})
			}
		} else if oldLead, ok := Str(Path(o.document.Get("notes"), "leadId")); !ok || oldLead != lead.ID {
			o.document.Set("notes", nil)
		}
	}
	var reminder *StaleReminder
	if claim {
		reminder = claimGenerations(o.document, snapshot)
	}
	previousAt, hasPreviousAt := u64At(previous, "observedAtMs")
	watermarkDue := !hasPreviousAt || now >= previousAt && now-previousAt >= watermarkIntervalMS
	if Equal(o.document, previous) && !watermarkDue && !rollback {
		return snapshot, nil
	}
	o.document.Set("observedAtMs", Num(int64(now)))
	bytes := Encode(o.document)
	if len(bytes) > stalenessFileLimit {
		return unavailableSnapshot("unknown"), nil
	}
	if reminder != nil {
		o.claimed, held = []byte(bytes), true
		return snapshot, reminder
	}
	if cacheReplace(o.path, []byte(bytes)) != nil {
		return unavailableSnapshot("unknown"), nil
	}
	return snapshot, nil
}

// stalenessLabel is "stale 42m" for a stale value.
func stalenessLabel(value any) (string, bool) {
	if state, _ := Str(Path(value, "state")); state != "stale" {
		return "", false
	}
	age, ok := U64(Path(value, "ageMs"))
	if !ok {
		return "", false
	}
	seconds := age / 1000
	switch {
	case seconds >= 3600:
		return "stale " + formatUint(seconds/3600) + "h", true
	case seconds >= 60:
		return "stale " + formatUint(seconds/60) + "m", true
	}
	return "stale " + formatUint(seconds) + "s", true
}
