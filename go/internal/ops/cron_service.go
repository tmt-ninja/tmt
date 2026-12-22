package ops

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/jobcalendar"
)

// The squad timer service over Core's canonical orchestration jobs
// (cron_service.rs and its canonical, owners, notices and retirement parts).

// managementRules are the codes and wording one management surface uses.
type managementRules struct{ unavailable, denied, denial, reference string }

var cronRules = managementRules{"SQUAD_CRON_IDENTITY_UNAVAILABLE", "SQUAD_CRON_PERMISSION_DENIED",
	"Only the recorded user or this squad's lead can change jobs.", "Core returned an incomplete cron reference."}

// ManagementActor is who changes a job: an identity and its name.
type ManagementActor struct{ ID, Name string }

func managementText(value any, key string, rules managementRules) (string, *SquadError) {
	text, ok := Str(Path(value, key))
	if !ok {
		return "", newError("SQUAD_CORE_UNAVAILABLE", rules.reference)
	}
	return text, nil
}

func managementMember(core *Core, selector string, rules managementRules) (ManagementActor, *SquadError) {
	shown, err := core.JSON("identity", "show", selector)
	if err != nil {
		return ManagementActor{}, err
	}
	id, err := managementText(Path(shown, "identity"), "id", rules)
	if err != nil {
		return ManagementActor{}, err
	}
	name, err := managementText(Path(shown, "identity"), "name", rules)
	return ManagementActor{id, name}, err
}

// An explicit selector or a bound pane takes precedence over the human fallback.
func managementActor(core *Core, explicit *string, rules managementRules) (ManagementActor, *SquadError) {
	if explicit != nil {
		return managementMember(core, *explicit, rules)
	}
	caller, human, err := callerVerdict(core)
	if err != nil {
		return ManagementActor{}, err
	}
	if caller != nil {
		return ManagementActor{caller.Me.ID, caller.Me.Name}, nil
	}
	if !human {
		return ManagementActor{}, newError("SQUAD_SENDER_UNKNOWN", "No caller identity. Use a bound pane or specify --identity.")
	}
	user, err := CurrentUser(core)
	if err != nil {
		return ManagementActor{}, err
	}
	if user == nil {
		return ManagementActor{}, newError("SQUAD_SENDER_UNKNOWN", "Record yourself with tmt ops squad me <name>, or supply --identity.")
	}
	return ManagementActor{user.ID, user.Name}, nil
}

func managementActiveIdentity(core *Core, id string, rules managementRules) (string, *SquadError) {
	refs, err := core.API("references.resolve", Obj("identityIds", []any{id}))
	if err != nil {
		return "", err
	}
	value := firstOf(Path(refs, "identities"))
	if Path(value, "id") != id || Path(value, "found") != true || Path(value, "retired") != false {
		return "", newError(rules.unavailable, "The selected identity no longer exists or has retired.")
	}
	return managementText(value, "name", rules)
}

// managementAccess places an active actor: the recorded user and current
// leads are managers. Who may change a job is Core's rule.
type managementAccess struct {
	roster  []*Member
	manager bool
}

func managementStanding(core *Core, selected *Squad, actor ManagementActor, rules managementRules) (managementAccess, *SquadError) {
	if _, err := managementActiveIdentity(core, actor.ID, rules); err != nil {
		return managementAccess{}, err
	}
	roster, _, err := selected.RosterSnapshot(core, false)
	if err != nil {
		return managementAccess{}, err
	}
	user, err := CurrentUser(core)
	if err != nil {
		return managementAccess{}, err
	}
	if user != nil && user.ID == actor.ID {
		return managementAccess{roster, true}, nil
	}
	for _, m := range roster {
		if m.ID == actor.ID {
			return managementAccess{roster, m.IsLead()}, nil
		}
	}
	return managementAccess{roster, false}, nil
}

// Digest and manual dispatch remain manager-only.
func managementAdmit(core *Core, selected *Squad, actor ManagementActor, rules managementRules) ([]*Member, *SquadError) {
	access, err := managementStanding(core, selected, actor, rules)
	if err != nil {
		return nil, err
	}
	if !access.manager {
		return nil, newError(rules.denied, rules.denial)
	}
	return access.roster, nil
}

// CronActor is who changes a job.
func CronActor(core *Core, explicit *string) (ManagementActor, *SquadError) {
	return managementActor(core, explicit, cronRules)
}

// CronMember is a member chosen by name or UUID.
func CronMember(core *Core, selector string) (ManagementActor, *SquadError) {
	return managementMember(core, selector, cronRules)
}

type JobKey struct{ RoomID, ID string }

func jobKeyOf(job *CronJob) JobKey { return JobKey{job.RoomID, job.ID()} }

// JobView is a job as listed: its squad, owner and next slots.
type JobView struct {
	Job          CronJob
	Squad        string
	OwnerName    *string
	OwnerMissing bool
	NextMS       []int64
	Warnings     []*SquadError
}

func (v *JobView) StateLabel() string {
	if v.OwnerMissing {
		return "paused · owner missing"
	}
	return v.Job.State()
}

func warningsDocument(warnings []*SquadError) []any {
	out := make([]any, len(warnings))
	for i, warning := range warnings {
		out[i] = warning.document()
	}
	return out
}

func (v *JobView) Document() *Object {
	value := v.Job.Document()
	next := make([]any, len(v.NextMS))
	for i, ms := range v.NextMS {
		next[i] = Num(ms)
	}
	return value.Set("squad", v.Squad).Set("owner", optionalText(v.OwnerName)).Set("ownerMissing", v.OwnerMissing).
		Set("stateLabel", v.StateLabel()).Set("scheduleText", ScheduleText(v.Job.Schedule)).Set("nextMs", next).
		Set("warnings", warningsDocument(v.Warnings))
}

type CronMutationKind uint8

const (
	CronEdit CronMutationKind = iota
	CronRemove
	CronPauseJob
	CronResume
	CronReassign
)

type CronMutation struct {
	Priority *CronPriority
	Kind     CronMutationKind
	Message  *string
	Schedule *CronSchedule
	OwnerID  string
}

// CronChange adds a job (Key empty) or changes an existing one.
type CronChange struct {
	// Add
	Priority               CronPriority
	Add                    bool
	Squad, RoomID, OwnerID string
	Message                string
	Schedule               CronSchedule
	Paused                 bool
	// Existing
	Key              JobKey
	ExpectedRevision uint64
	Mutation         CronMutation
}

type CronApplied struct {
	Job      JobView
	Changed  bool
	Warnings []*SquadError
}

// cronRoom is the exact active squad room a job names.
func cronRoom(core *Core, expected string) (*Squad, *SquadError) {
	shown, err := core.JSON("room", "show", expected)
	if err != nil {
		return nil, err
	}
	observed := Path(shown, "room")
	full, _ := Str(Path(observed, "name"))
	name, prefixed := strings.CutPrefix(full, "squad-")
	if Path(observed, "id") != expected || Path(observed, "retired") != false || !uuidLike(expected) || !prefixed || !validSquadName(name) {
		return nil, newError("SQUAD_CRON_ROOM_CONFLICT", "The squad room is unavailable; reload the job list.")
	}
	return &Squad{Name: name, RoomID: expected}, nil
}

func cronOwner(core *Core, roster []*Member, id string) *SquadError {
	if _, err := managementActiveIdentity(core, id, cronRules); err != nil {
		return err
	}
	if !slices.ContainsFunc(roster, func(m *Member) bool { return m.ID == id }) {
		return newError("SQUAD_NOT_A_MEMBER", "The job owner must be a current member of this squad.")
	}
	return nil
}

// canonicalJob is one Core job projected as a squad timer.
type canonicalJob struct {
	id           string
	title        any
	job          CronJob
	ownerMissing bool
	next         *int64
}

func cronMalformed() *SquadError {
	return unavailable("Core returned an invalid canonical job projection.")
}

func decodeCanonical(row any) (canonicalJob, *SquadError) {
	id, ok := Str(Path(row, "jobId"))
	if !ok || !uuidLike(id) {
		return canonicalJob{}, cronMalformed()
	}
	legacy := Path(row, "legacy")
	room, ok := Str(Path(legacy, "roomId"))
	if !ok || !uuidLike(room) {
		return canonicalJob{}, cronMalformed()
	}
	number, ok := U64(Path(legacy, "cronId"))
	if !ok || number == 0 {
		return canonicalJob{}, cronMalformed()
	}
	definition := Path(row, "definition")
	_, revisionOK := U64(Path(row, "revision"))
	_, messageOK := Path(definition, "message").(string)
	if Path(definition, "squadRoomId") != room || !revisionOK || !messageOK {
		return canonicalJob{}, cronMalformed()
	}
	owner, pause := Path(definition, "ownerIdentityId"), Path(definition, "pause")
	state := "on"
	switch {
	case owner == nil:
		state = "no owner"
	case pause != nil:
		state = "paused"
	}
	job, err := CronJobFromDocument(Obj("id", "c"+strconv.FormatUint(number, 10), "roomId", room, "ownerId", owner,
		"priority", Path(definition, "priority"), "lowMaxWaitMs", Path(definition, "lowMaxWaitMs"),
		"message", Path(definition, "message"), "schedule", Path(definition, "schedule"), "revision", Path(row, "revision"),
		"pause", pause, "state", state))
	if err != nil {
		return canonicalJob{}, err
	}
	current := canonicalJob{id: id, title: Path(definition, "title"), job: job, ownerMissing: Path(row, "state") == "no_owner"}
	if raw := Path(row, "nextRunAtMs"); raw != nil {
		next, ok := i64Of(raw)
		if !ok {
			return canonicalJob{}, cronMalformed()
		}
		current.next = &next
	}
	return current, nil
}

func cronRead(core *Core, input *Object, deadline time.Time) (any, *SquadError) {
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return nil, unavailable("The bounded timer projection did not finish; reload to observe current state.")
	}
	return core.apiRequest(Obj("version", Num(1), "operation", "orchestration.read", "input", input), remaining)
}

func tooManyTimers() *SquadError {
	return newError("SQUAD_CRON_STORE_INVALID", "The projected timers exceed 16 MiB; select a squad to narrow the read.")
}

// canonicalJobs lists the legacy squad timers, of one room when given.
func canonicalJobs(core *Core, room *string) ([]canonicalJob, *SquadError) {
	deadline := time.Now().Add(15 * time.Second)
	var cursor any
	cursors, ids := map[string]bool{}, map[string]bool{}
	bytes := 0
	var result []canonicalJob
	var roomInput any
	if room != nil {
		roomInput = *room
	}
	for {
		document, err := cronRead(core, Obj("view", "jobs", "squadRoomId", roomInput, "limit", Num(128), "cursor", cursor), deadline)
		if err != nil {
			return nil, err
		}
		rows, ok := Arr(Path(document, "jobs"))
		if Encode(Path(document, "schemaVersion")) != "1" || !ok || len(rows) > 128 {
			return nil, cronMalformed()
		}
		for _, row := range rows {
			if bytes += len(Encode(row)); bytes > 16<<20 {
				return nil, tooManyTimers()
			}
			id, ok := Str(Path(row, "jobId"))
			if !ok || !uuidLike(id) || ids[id] {
				return nil, cronMalformed()
			}
			ids[id] = true
			if Path(row, "legacy") == nil {
				continue
			}
			shown, err := cronRead(core, Obj("view", "job", "jobId", id), deadline)
			if err != nil {
				return nil, err
			}
			if Encode(Path(shown, "schemaVersion")) != "1" || Path(shown, "job", "jobId") != id {
				return nil, cronMalformed()
			}
			current, err := decodeCanonical(Path(shown, "job"))
			if err != nil {
				return nil, err
			}
			if room != nil && current.job.RoomID != *room {
				return nil, cronMalformed()
			}
			if bytes += len(Encode(current.job.Document())); bytes > 16<<20 {
				return nil, tooManyTimers()
			}
			result = append(result, current)
		}
		cursor = Path(document, "nextCursor")
		if cursor == nil {
			return result, nil
		}
		token, ok := Str(cursor)
		if !ok || token == "" || len(token) > 512 || len(rows) == 0 || cursors[token] {
			return nil, cronMalformed()
		}
		cursors[token] = true
	}
}

func selectedJob(core *Core, key JobKey, revision uint64) (canonicalJob, *SquadError) {
	jobs, err := canonicalJobs(core, &key.RoomID)
	if err != nil {
		return canonicalJob{}, err
	}
	for _, current := range jobs {
		if current.job.ID() == key.ID {
			if current.job.Revision != revision {
				return canonicalJob{}, newError("SQUAD_CRON_REVISION_CONFLICT", "The job changed; reload before trying again.")
			}
			return current, nil
		}
	}
	return canonicalJob{}, newError("SQUAD_CRON_NOT_FOUND", "The job no longer exists in this squad room.")
}

// writeJob sends one orchestration.write phase as actor, or as this process's
// caller when actor is empty. Core owns who may change a job.
func writeJob(core *Core, input *Object, actor string) (any, *SquadError) {
	request := Obj("version", Num(1), "operation", "orchestration.write", "input", input)
	if actor != "" {
		request.Set("identity", actor)
	}
	result, err := core.apiRequest(request, coreTimeout)
	if err != nil && actor != "" && err.Code == "API_INPUT_INVALID" {
		// A Core from before the job rule takes no identity here.
		request.Remove("identity")
		result, err = core.apiRequest(request, coreTimeout)
	}
	if err != nil && (err.Code == "ORCH_JOB_NOT_PERMITTED" || err.Code == "ORCH_SENDER_UNKNOWN") {
		code := cronRules.denied
		if err.Code == "ORCH_SENDER_UNKNOWN" {
			code = "SQUAD_SENDER_UNKNOWN"
		}
		return nil, newError(code, err.Message)
	}
	return result, core.boardRefusal("orchestration.write", err)
}

func previewMutation(core *Core, mutation *Object, actor string) (any, *SquadError) {
	preview, err := writeJob(core, Obj("phase", "preview", "mutation", mutation), actor)
	if err != nil {
		return nil, err
	}
	_, revisionOK := U64(Path(preview, "configurationRevision"))
	_, atOK := U64(Path(preview, "previewAtMs"))
	_, digestOK := Path(preview, "previewDigest").(string)
	if Encode(Path(preview, "schemaVersion")) != "1" || !Equal(Path(preview, "mutation"), mutation) || Path(preview, "requiresConsent") != true || !revisionOK || !atOK || !digestOK {
		return nil, cronMalformed()
	}
	return preview, nil
}

func applyPreview(core *Core, preview any, actor string) (any, *SquadError) {
	applied, err := writeJob(core, Obj("phase", "apply", "mutation", Path(preview, "mutation"),
		"expectedConfigurationRevision", Path(preview, "configurationRevision"), "previewAtMs", Path(preview, "previewAtMs"),
		"previewDigest", Path(preview, "previewDigest"), "consent", true), actor)
	if err != nil {
		return nil, err
	}
	_, changedOK := Path(applied, "changed").(bool)
	_, removedOK := Path(applied, "removed").(bool)
	if Encode(Path(applied, "schemaVersion")) != "1" || !Equal(Path(applied, "preview"), preview) || Path(applied, "requiresConsent") != false || !changedOK || !removedOK {
		return nil, cronMalformed()
	}
	return applied, nil
}

// holdJob pauses a gone owner's job, or clears its owner. Core admits any
// caller once it has found that owner gone.
func holdJob(core *Core, current canonicalJob, clearOwner bool, by string) (CronJob, *SquadError) {
	input := Obj("jobId", current.id, "revision", Num(current.job.Revision), "pausedBy", by)
	if clearOwner {
		input.Set("clearOwner", true)
	}
	result, err := core.API("orchestration.job.hold", input)
	if err != nil && err.Code == "API_INPUT_INVALID" {
		// A Core from before the job rule holds through the unchecked write.
		mutation := Obj("kind", "job.pause", "jobId", current.id, "revision", Num(current.job.Revision), "by", by)
		if clearOwner {
			definition := cronCandidate(&current.job).Set("title", current.title).Set("ownerIdentityId", nil)
			mutation = Obj("kind", "job.set", "jobId", current.id, "revision", Num(current.job.Revision), "candidate", definition)
		}
		preview, previewErr := previewMutation(core, mutation, "")
		if previewErr != nil {
			return CronJob{}, previewErr
		}
		result, err = applyPreview(core, preview, "")
	}
	if err != nil {
		return CronJob{}, err
	}
	return writtenJob(Path(result, "job"))
}

// writtenJob decodes the job an apply returned.
func writtenJob(row any) (CronJob, *SquadError) {
	definition, ok := Path(row, "definition").(*Object)
	if !ok {
		return CronJob{}, cronMalformed()
	}
	definition = definition.Clone().Set("pause", Path(row, "manualPause"))
	state := "paused"
	switch {
	case definition.Get("ownerIdentityId") == nil:
		state = "no_owner"
	case definition.Get("pause") == nil:
		state = "on"
	}
	current, err := decodeCanonical(Obj("jobId", Path(row, "id"), "revision", Path(row, "revision"), "legacy", Path(row, "legacy"),
		"definition", definition, "state", state, "nextRunAtMs", nil))
	return current.job, err
}

// observeOwner is the owner's name when it is active and on the roster.
func observeOwner(core *Core, roster []*Member, id string) (*string, *SquadError) {
	refs, err := core.API("references.resolve", Obj("identityIds", []any{id}))
	if err != nil {
		return nil, err
	}
	values, ok := Arr(Path(refs, "identities"))
	if !ok || len(values) != 1 {
		return nil, unavailable("Core did not return the requested owner reference.")
	}
	value := values[0]
	found, foundOK := Path(value, "found").(bool)
	_, retiredOK := Path(value, "retired").(bool)
	if Path(value, "id") != id || !foundOK || found && !retiredOK {
		return nil, unavailable("Core returned an incomplete owner reference.")
	}
	if !found || Path(value, "retired") == true || !slices.ContainsFunc(roster, func(m *Member) bool { return m.ID == id }) {
		return nil, nil
	}
	name, err := managementText(value, "name", cronRules)
	if err != nil {
		return nil, err
	}
	return &name, nil
}

func pauseCurrent(core *Core, current canonicalJob, by string) (CronJob, *SquadError) {
	if current.job.Pause != nil {
		return current.job.clone(), nil
	}
	return holdJob(core, current, false, by)
}

func projectWithOwner(job CronJob, squad string, owner *string, missing bool, count int, nowMS int64) (JobView, *SquadError) {
	view := JobView{Job: job, Squad: squad, OwnerName: owner, OwnerMissing: missing, NextMS: []int64{}, Warnings: []*SquadError{}}
	if job.State() == "on" {
		after := nowMS
		for range min(count, 3) {
			next, ok, err := job.Schedule.NextAfter(after)
			if err != nil {
				return JobView{}, err
			}
			if !ok {
				break
			}
			view.NextMS = append(view.NextMS, next)
			after = next
		}
	}
	return view, nil
}

func projectJob(core *Core, job CronJob, squad string, count int, nowMS int64) (JobView, *SquadError) {
	var owner *string
	if job.OwnerID != nil {
		name, err := managementActiveIdentity(core, *job.OwnerID, cronRules)
		if err != nil {
			return JobView{}, err
		}
		owner = &name
	}
	return projectWithOwner(job, squad, owner, job.OwnerID == nil, count, nowMS)
}

// projectJobs lists a squad's jobs, pausing those whose owner left.
func projectJobs(core *Core, squad *Squad, count int, nowMS int64) ([]JobView, *SquadError) {
	rows, err := canonicalJobs(core, &squad.RoomID)
	if err != nil || len(rows) == 0 {
		return []JobView{}, err
	}
	roster, _, err := squad.RosterSnapshot(core, false)
	if err != nil {
		return nil, err
	}
	observed := map[string]*string{}
	var views []JobView
	for _, current := range rows {
		var name *string
		if id := current.job.OwnerID; id != nil {
			if cached, ok := observed[*id]; ok {
				name = cached
			} else {
				if name, err = observeOwner(core, roster, *id); err != nil {
					return nil, err
				}
				observed[*id] = name
			}
		}
		missing := current.ownerMissing || name == nil
		if missing && current.job.OwnerID != nil {
			if current.job, err = pauseCurrent(core, current, *current.job.OwnerID); err != nil {
				return nil, err
			}
		}
		view, err := projectWithOwner(current.job, squad.Name, name, missing, count, nowMS)
		if err != nil {
			return nil, err
		}
		// Core owns the first slot; later dates are local previews.
		view.NextMS = []int64{}
		if !missing && view.Job.Pause == nil && current.next != nil {
			view.NextMS = append(view.NextMS, *current.next)
			after := *current.next
			for i := 1; i < min(count, 3); i++ {
				next, ok, err := view.Job.Schedule.NextAfter(after)
				if err != nil {
					return nil, err
				}
				if !ok {
					break
				}
				view.NextMS = append(view.NextMS, next)
				after = next
			}
		}
		if missing {
			view.Warnings = append(view.Warnings, newError("SQUAD_CRON_OWNER_MISSING", "Paused: owner missing from this squad. Reassign if needed, then resume explicitly."))
		}
		views = append(views, view)
	}
	return views, nil
}

// cronNoticeOperation is a stable v5-style UUID per change and recipient.
func cronNoticeOperation(job *CronJob, action, recipient string) string {
	digest := sha256.Sum256([]byte("squad-cron\x00" + job.RoomID + "\x00" + job.ID() + "\x00" + strconv.FormatUint(job.Revision, 10) + "\x00" + action + "\x00" + recipient))
	var b [16]byte
	copy(b[:], digest[:16])
	b[6] = b[6]&15 | 0x50
	b[8] = b[8]&63 | 0x80
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// dispatchAutomated is Core::dispatch_automated: origin automation, retried
// once without it for a Core from before origins.
func dispatchAutomated(core *Core, input *Object, identity string) (any, *SquadError) {
	input.Set("origin", "automation")
	receipt, err := core.APIWrite("dispatch.create", input, identity)
	if err != nil && err.Code == "API_INPUT_INVALID" {
		input.Remove("origin")
		return core.APIWrite("dispatch.create", input, identity)
	}
	return receipt, err
}

func sendCronNotice(core *Core, job *CronJob, action, recipient, message string, actor *ManagementActor) *SquadError {
	identity := ""
	if actor != nil {
		identity = actor.ID
	}
	receipt, err := dispatchAutomated(core, Obj("operationId", cronNoticeOperation(job, action, recipient), "recipientIds", []any{recipient},
		"message", message, "kind", "announcement"), identity)
	if err != nil {
		return err
	}
	items, ok := Arr(Path(receipt, "items"))
	if !ok || len(items) != 1 || Path(items[0], "recipientId") != recipient || Path(items[0], "acceptance") != "queued" {
		return newError("SQUAD_CRON_NOTICE_FAILED", "The job committed, but its change announcement was not queued.")
	}
	return nil
}

func cronNoticeLine(job *CronJob, squad, detail string) string {
	return "▚ ⏱ " + squad + " " + job.ID() + " · " + clistyle.Escape(detail)
}

func (access managementAccess) cronChangedNotices(core *Core, actor ManagementActor, before *CronJob, job *CronJob, squad, action string) []*SquadError {
	var warnings []*SquadError
	var recipients []string
	if !access.manager {
		for _, member := range access.roster {
			if member.IsLead() && !slices.Contains(recipients, member.ID) {
				recipients = append(recipients, member.ID)
			}
		}
	}
	if action == "reassigned" && before != nil && before.OwnerID != nil {
		recipients = append(recipients, *before.OwnerID)
	}
	if job.OwnerID != nil && !slices.Contains(recipients, *job.OwnerID) {
		recipients = append(recipients, *job.OwnerID)
	}
	for _, recipient := range recipients {
		if recipient == actor.ID {
			continue
		}
		var detail string
		switch action {
		case "added":
			detail = ScheduleText(job.Schedule) + " · added by " + actor.Name
		case "edited":
			var edits []string
			if !before.Schedule.Equal(job.Schedule) {
				edits = append(edits, ScheduleText(before.Schedule)+" → "+ScheduleText(job.Schedule))
			}
			if before.CronPriority != job.CronPriority {
				edits = append(edits, "priority or max wait changed")
			}
			if before.Message != job.Message {
				edits = append(edits, "message changed")
			}
			detail = strings.Join(edits, " · ") + " · edited by " + actor.Name
		case "reassigned":
			name := "new owner"
			if job.OwnerID != nil {
				if active, err := managementActiveIdentity(core, *job.OwnerID, cronRules); err == nil {
					name = active
				}
			}
			message := ""
			if job.OwnerID != nil && *job.OwnerID == recipient {
				message = " · message: " + job.Message
			}
			detail = "now owned by " + name + " · reassigned by " + actor.Name + message
		default:
			detail = action + " by " + actor.Name
		}
		if err := sendCronNotice(core, job, action, recipient, cronNoticeLine(job, squad, detail), &actor); err != nil {
			warnings = append(warnings, err)
		}
	}
	return warnings
}

const cronHookConsumer = "squad-cron"

func cronHook(identity, reference string) *Object {
	return Obj("consumer", cronHookConsumer, "identityId", identity, "reference", reference)
}

func registerCronKey(core *Core, key JobKey, owner string) *SquadError {
	_, err := core.API("identityHooks.register", cronHook(owner, key.RoomID+":"+key.ID))
	return err
}

func cronCandidate(job *CronJob) *Object {
	return job.fields(Obj("ownerIdentityId", optionalText(job.OwnerID), "squadRoomId", job.RoomID, "title", nil, "message", job.Message, "schedule", job.Schedule.Document()))
}

// DrainRetired clears retired owners from their jobs, one hook page a call.
func DrainRetired(core *Core) ([]*SquadError, *SquadError) {
	page, err := core.API("identityHooks.pending", Obj("consumer", cronHookConsumer, "limit", Num(16)))
	if err != nil {
		return nil, err
	}
	hooks, ok := Arr(Path(page, "hooks"))
	if !ok {
		return nil, unavailable("identityHooks.pending returned no hook page.")
	}
	warnings := []*SquadError{}
	for _, pending := range hooks {
		id, err := managementText(pending, "identityId", cronRules)
		if err != nil {
			return nil, err
		}
		reference, err := managementText(pending, "reference", cronRules)
		if err != nil {
			return nil, err
		}
		input := cronHook(id, reference)
		if _, err := core.API("identityHooks.attempt", input); err != nil {
			return nil, err
		}
		var key *JobKey
		switch parts := strings.Split(reference, ":"); len(parts) {
		case 2:
			key = &JobKey{parts[0], parts[1]}
		case 3:
			key = &JobKey{parts[0], parts[2]}
		}
		var changed *CronJob
		if key != nil {
			jobs, err := canonicalJobs(core, &key.RoomID)
			if err != nil {
				return nil, err
			}
			for _, current := range jobs {
				if current.job.ID() != key.ID || current.job.OwnerID == nil || *current.job.OwnerID != id {
					continue
				}
				job, err := holdJob(core, current, true, "no owner")
				if err != nil {
					return nil, err
				}
				changed = &job
				break
			}
		}
		if changed != nil {
			if err := retiredNotice(core, changed, id); err != nil {
				warnings = append(warnings, err)
			}
		}
		if _, err := core.API("identityHooks.ack", input); err != nil {
			return nil, err
		}
	}
	if pending, ok := U64(Path(page, "pending")); ok && pending > uint64(len(hooks)) {
		warnings = append(warnings, newError("SQUAD_CRON_RETIREMENT_PENDING", "More owner retirements remain; the next cron command or clock tick processes another page."))
	}
	return warnings, nil
}

func retiredNotice(core *Core, job *CronJob, id string) *SquadError {
	selected, err := cronRoom(core, job.RoomID)
	if err != nil {
		return err
	}
	roster, _, err := selected.RosterSnapshot(core, false)
	if err != nil {
		return err
	}
	index := slices.IndexFunc(roster, (*Member).IsLead)
	if index < 0 {
		return newError("SQUAD_CRON_NOTICE_FAILED", "The job has no owner, but its squad has no lead to notify.")
	}
	refs, err := core.API("references.resolve", Obj("identityIds", []any{id}))
	if err != nil {
		return err
	}
	name, ok := Str(Path(firstOf(Path(refs, "identities")), "name"))
	if !ok {
		name = id
	}
	message := cronNoticeLine(job, selected.Name, "no owner ("+name+" retired) · reassign with tmt ops sq cron reassign "+selected.Name+" "+job.ID()+" <member>")
	return sendCronNotice(core, job, "retired", roster[index].ID, message, nil)
}

// admittedJob checks the room, the actor (when given) and the owner.
func admittedJob(core *Core, key JobKey, revision uint64, actor *ManagementActor) (CronJob, string, *SquadError) {
	selected, err := cronRoom(core, key.RoomID)
	if err != nil {
		return CronJob{}, "", err
	}
	var roster []*Member
	if actor != nil {
		roster, err = managementAdmit(core, selected, *actor, cronRules)
	} else {
		roster, _, err = selected.RosterSnapshot(core, false)
	}
	if err != nil {
		return CronJob{}, "", err
	}
	current, err := selectedJob(core, key, revision)
	if err != nil {
		return CronJob{}, "", err
	}
	if current.job.OwnerID == nil {
		return CronJob{}, "", newError("SQUAD_CRON_NO_OWNER", "Reassign this job before sending or resuming it.")
	}
	name, err := observeOwner(core, roster, *current.job.OwnerID)
	if err != nil {
		return CronJob{}, "", err
	}
	if name == nil {
		if _, err := pauseCurrent(core, current, *current.job.OwnerID); err != nil {
			return CronJob{}, "", err
		}
		return CronJob{}, "", newError("SQUAD_NOT_A_MEMBER", "The job owner is missing from this squad; the job remains paused.")
	}
	return current.job, selected.Name, nil
}

// RunCronManual sends a job now through Core's job run.
func RunCronManual(core *Core, key JobKey, actor ManagementActor, revision uint64, operationID string) (CronJob, string, any, *SquadError) {
	job, squad, err := admittedJob(core, key, revision, &actor)
	if err != nil {
		return CronJob{}, "", nil, err
	}
	current, err := selectedJob(core, key, revision)
	if err != nil {
		return CronJob{}, "", nil, err
	}
	result, err := core.APIWrite("orchestration.job.run", Obj("jobId", current.id, "revision", Num(revision), "slotMs", Num(nowMS()),
		"manualOperationId", operationID, "consent", true), actor.ID)
	if err != nil {
		return CronJob{}, "", nil, err
	}
	if _, isObject := Path(result, "dispatch").(*Object); Encode(Path(result, "schemaVersion")) != "1" || Path(result, "outcome") != "accepted" || Path(result, "jobId") != current.id || !isObject {
		return CronJob{}, "", nil, newError("SQUAD_CRON_DISPATCH_UNAVAILABLE", "Core did not confirm the job run. Inspect the retained operation before another send.")
	}
	return job, squad, Path(result, "dispatch"), nil
}

// departurePause holds a leaving member's job as this process's caller. A
// caller Core does not admit can still hold it once the member has left.
func departurePause(core *Core, current canonicalJob, member string) *SquadError {
	mutation := Obj("kind", "job.pause", "jobId", current.id, "revision", Num(current.job.Revision), "by", member)
	preview, err := previewMutation(core, mutation, "")
	if err == nil {
		_, err = applyPreview(core, preview, "")
	}
	if err == nil || err.Code != cronRules.denied && err.Code != "SQUAD_SENDER_UNKNOWN" {
		return err
	}
	if _, held := holdJob(core, current, false, member); held == nil || held.Code != "ORCH_JOB_OWNER_PRESENT" {
		return held
	}
	return err
}

// withDeparturePause pauses the member's running timers in the room, runs
// leave, then pauses again to catch a job added meanwhile.
func withDeparturePause(core *Core, room, identity string, leave func() (any, *SquadError)) ([]any, any, *SquadError, *SquadError) {
	pause := func() ([]any, *SquadError) {
		jobs, err := canonicalJobs(core, &room)
		if err != nil {
			return nil, err
		}
		paused := []any{}
		for _, current := range jobs {
			if current.job.OwnerID != nil && *current.job.OwnerID == identity && current.job.Pause == nil {
				if err := departurePause(core, current, identity); err != nil {
					return nil, err
				}
				paused = append(paused, current.job.ID())
			}
		}
		return paused, nil
	}
	paused, err := pause()
	// A caller Core does not admit to the member's jobs can still hold them
	// once the member has left the squad.
	refused := err != nil && (err.Code == cronRules.denied || err.Code == "SQUAD_SENDER_UNKNOWN")
	if err != nil && !refused {
		return nil, nil, nil, err
	}
	result, leaveErr := leave()
	after, afterErr := pause()
	if refused {
		if afterErr != nil && leaveErr == nil {
			return nil, nil, nil, afterErr
		}
		paused = append([]any{}, after...)
	}
	return paused, result, leaveErr, nil
}

// ListCronJobs lists one squad's jobs, or every squad's.
func ListCronJobs(core *Core, scope *string, nowMS int64) ([]JobView, []*SquadError, *SquadError) {
	warnings, err := DrainRetired(core)
	if err != nil {
		return nil, nil, err
	}
	var squads []Squad
	if scope != nil {
		squad, err := ResolveSquad(core, scope)
		if err != nil {
			return nil, nil, err
		}
		squads = []Squad{*squad}
	} else if squads, err = ListSquads(core); err != nil {
		return nil, nil, err
	}
	jobs := []JobView{}
	for i := range squads {
		views, err := projectJobs(core, &squads[i], 1, nowMS)
		if err != nil {
			return nil, nil, err
		}
		jobs = append(jobs, views...)
	}
	return jobs, warnings, nil
}

// ShowCronJob is one job with its next three slots.
func ShowCronJob(core *Core, key JobKey, nowMS int64) (JobView, *SquadError) {
	warnings, err := DrainRetired(core)
	if err != nil {
		return JobView{}, err
	}
	squad, err := cronRoom(core, key.RoomID)
	if err != nil {
		return JobView{}, err
	}
	views, err := projectJobs(core, squad, 3, nowMS)
	if err != nil {
		return JobView{}, err
	}
	for _, view := range views {
		if view.Job.ID() == key.ID {
			view.Warnings = append(view.Warnings, warnings...)
			return view, nil
		}
	}
	return JobView{}, newError("SQUAD_CRON_NOT_FOUND", "The job does not exist in this squad room.")
}

func validCronMessage(message string) *SquadError {
	if strings.TrimSpace(message) == "" || len(message) > 1048576 {
		return newError("SQUAD_CRON_MESSAGE_INVALID", "Use a nonempty message of at most 1 MiB.")
	}
	return nil
}

// ApplyCron adds or changes one job through Core's preview and apply.
func ApplyCron(core *Core, actor ManagementActor, change CronChange, nowMS int64) (CronApplied, *SquadError) {
	warnings, err := DrainRetired(core)
	if err != nil {
		return CronApplied{}, err
	}
	roomID := change.Key.RoomID
	if change.Add {
		roomID = change.RoomID
	}
	selected, err := cronRoom(core, roomID)
	if err != nil {
		return CronApplied{}, err
	}
	access, err := managementStanding(core, selected, actor, cronRules)
	if err != nil {
		return CronApplied{}, err
	}
	roster := access.roster
	var before *CronJob
	var after CronJob
	var action string
	var mutation *Object
	if change.Add {
		if err := cronOwner(core, roster, change.OwnerID); err != nil {
			return CronApplied{}, err
		}
		if err := validCronMessage(change.Message); err != nil {
			return CronApplied{}, err
		}
		owner := change.OwnerID
		after = CronJob{CronPriority: change.Priority, RoomID: change.RoomID, OwnerID: &owner, Message: change.Message, Schedule: change.Schedule, Revision: 1}
		var pausedBy any
		if change.Paused {
			after.Pause = &CronPause{actor.ID, nowMS}
			pausedBy = actor.ID
		}
		action = "added"
		mutation = Obj("kind", "job.addSquad", "candidate", cronCandidate(&after), "pausedBy", pausedBy)
	} else {
		current, err := selectedJob(core, change.Key, change.ExpectedRevision)
		if err != nil {
			return CronApplied{}, err
		}
		previous := current.job.clone()
		before = &previous
		after = previous.clone()
		var kind string
		switch m := change.Mutation; m.Kind {
		case CronEdit:
			if m.Priority != nil {
				after.CronPriority = *m.Priority
			}
			if m.Message != nil {
				if err := validCronMessage(*m.Message); err != nil {
					return CronApplied{}, err
				}
				after.Message = *m.Message
			}
			if m.Schedule != nil {
				after.Schedule = *m.Schedule
			}
			action, kind = "edited", "job.set"
		case CronRemove:
			action, kind = "removed", "job.rm"
		case CronPauseJob:
			action, kind = "paused", "job.pause"
		case CronResume:
			if after.OwnerID == nil {
				return CronApplied{}, newError("SQUAD_CRON_NO_OWNER", "Reassign this job before resuming it.")
			}
			name, err := observeOwner(core, roster, *after.OwnerID)
			if err != nil {
				return CronApplied{}, err
			}
			if name == nil {
				if _, err := pauseCurrent(core, current, *after.OwnerID); err != nil {
					return CronApplied{}, err
				}
				return CronApplied{}, newError("SQUAD_NOT_A_MEMBER", "The owner is missing from this squad; the job stays paused.")
			}
			action, kind = "resumed", "job.resume"
		case CronReassign:
			if err := cronOwner(core, roster, m.OwnerID); err != nil {
				return CronApplied{}, err
			}
			if after.Pause == nil && after.OwnerID != nil {
				name, err := observeOwner(core, roster, *after.OwnerID)
				if err != nil {
					return CronApplied{}, err
				}
				if name == nil {
					paused, err := pauseCurrent(core, current, *after.OwnerID)
					if err != nil {
						return CronApplied{}, err
					}
					after.Pause = paused.Pause
					current.job = paused
				}
			}
			owner := m.OwnerID
			after.OwnerID = &owner
			action, kind = "reassigned", "job.set"
		}
		mutation = Obj("kind", kind, "jobId", current.id, "revision", Num(current.job.Revision))
		if kind == "job.set" {
			mutation.Set("candidate", cronCandidate(&after).Set("title", current.title))
		}
		if kind == "job.pause" {
			mutation.Set("by", actor.ID)
		}
	}
	preview, err := previewMutation(core, mutation, actor.ID)
	if err != nil {
		return CronApplied{}, err
	}
	if action == "added" || action == "reassigned" {
		key := jobKeyOf(&after)
		if action == "added" {
			proposed := Path(preview, "proposedLegacy")
			number, ok := U64(Path(proposed, "cronId"))
			if !ok || number == 0 {
				return CronApplied{}, unavailable("Core did not propose a squad job number.")
			}
			if Path(proposed, "roomId") != selected.RoomID {
				return CronApplied{}, newError("SQUAD_CRON_ROOM_CONFLICT", "Core proposed a different squad room.")
			}
			key = JobKey{selected.RoomID, "c" + strconv.FormatUint(number, 10)}
		}
		if after.OwnerID != nil {
			if err := registerCronKey(core, key, *after.OwnerID); err != nil {
				return CronApplied{}, err
			}
		}
	}
	applied, err := applyPreview(core, preview, actor.ID)
	if err != nil {
		return CronApplied{}, err
	}
	changed := Path(applied, "changed") == true
	if action == "removed" {
		if changed {
			if after.Revision == ^uint64(0) {
				return CronApplied{}, newError("SQUAD_CRON_REVISION_CONFLICT", "Job revision space exhausted.")
			}
			after.Revision++
		}
	} else if after, err = writtenJob(Path(applied, "job")); err != nil {
		return CronApplied{}, err
	}
	if changed {
		warnings = append(warnings, access.cronChangedNotices(core, actor, before, &after, selected.Name, action)...)
	}
	view, err := projectJob(core, after.clone(), selected.Name, 3, nowMS)
	if err != nil {
		warnings = append(warnings, err)
		view = JobView{Job: after, Squad: selected.Name, NextMS: []int64{}, Warnings: []*SquadError{}}
	}
	return CronApplied{view, changed, warnings}, nil
}

// ScheduleText is the schedule as its command spelling.
func ScheduleText(schedule CronSchedule) string {
	value := schedule.Document()
	switch value.Get("kind") {
	case "every":
		seconds, _ := i64Of(value.Get("seconds"))
		n, unit := seconds, "s"
		for _, scale := range []struct {
			size int64
			unit string
		}{{86400, "d"}, {3600, "h"}, {60, "m"}, {1, "s"}} {
			if seconds%scale.size == 0 {
				n, unit = seconds/scale.size, scale.unit
				break
			}
		}
		from := ""
		if text, ok := Str(value.Get("from")); ok {
			from = " from " + text
		}
		return "every " + strconv.FormatInt(n, 10) + unit + from
	case "at":
		on, ok := Str(value.Get("on"))
		if !ok {
			on = "daily"
		}
		at, _ := Str(value.Get("at"))
		return on + " " + at
	}
	expression, _ := Str(value.Get("expression"))
	return "cron " + expression
}

// ParseScheduleText reads every/daily/weekday/day-list/cron spellings.
func ParseScheduleText(text, zone string, nowMS int64) (CronSchedule, *SquadError) {
	words := strings.Fields(text)
	var input jobcalendar.ScheduleInput
	switch {
	case len(words) == 2 && words[0] == "every":
		input = jobcalendar.Every(words[1], nil)
	case len(words) == 4 && words[0] == "every" && words[2] == "from":
		input = jobcalendar.Every(words[1], &words[3])
	case len(words) == 2 && words[0] == "daily":
		input = jobcalendar.At(words[1], nil)
	case len(words) > 0 && words[0] == "cron" && len(words) == 6:
		input = jobcalendar.Cron(strings.TrimSpace(strings.TrimLeftFunc(text, unicode.IsSpace)[4:]))
	case len(words) == 2 && strings.Contains(words[1], ":"):
		input = jobcalendar.At(words[1], &words[0])
	case len(words) == 5:
		input = jobcalendar.Cron(strings.TrimSpace(text))
	default:
		return CronSchedule{}, newError("SQUAD_CRON_SCHEDULE_INVALID", "Use every 30m [from 09:00], daily 09:00, weekdays 09:00, mon,thu 10:00 or a five-field cron expression.")
	}
	return ParseCronSchedule(input, zone, nowMS)
}
