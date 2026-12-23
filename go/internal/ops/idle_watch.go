package ops

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The idle-alert clock duty (idle_alert.rs notices and Watch): once a
// minute, tell a squad's lead about members idle past the alert.

const (
	idleScanEveryMS = 60_000
	idleWakeGapMS   = 300_000
	idleValueChars  = 120
	idleRowBytes    = 600
)

// oneLine is reminder::one_line: controls and invisible formatting become
// spaces, runs of whitespace one space, at most limit characters.
func oneLine(text string, limit int) string {
	mapped := strings.Map(func(c rune) rune {
		if isControl(c) || c >= 0x200b && c <= 0x200f || c >= 0x202a && c <= 0x202e || c >= 0x2060 && c <= 0x206f || c == 0xfeff {
			return ' '
		}
		return c
	}, text)
	visible := strings.Join(strings.FieldsFunc(mapped, unicode.IsSpace), " ")
	if utf8.RuneCountInString(visible) > limit {
		visible = string([]rune(visible)[:limit])
	}
	return visible
}

// uuidV8 is operation::uuid_v8 over a digest's first 16 bytes.
func uuidV8(digest []byte) string {
	var b [16]byte
	copy(b[:], digest[:16])
	b[6] = b[6]&0x0f | 0x80
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func idleOperationID(room, member, lead string, sinceMS uint64) string {
	hash := sha256.New()
	hash.Write([]byte("tmt-ops-idle-alert-v1\x00"))
	var length [8]byte
	for _, value := range []string{room, member, lead} {
		binary.BigEndian.PutUint64(length[:], uint64(len(value)))
		hash.Write(length[:])
		hash.Write([]byte(value))
	}
	binary.BigEndian.PutUint64(length[:], sinceMS)
	hash.Write(length[:])
	return uuidV8(hash.Sum(nil))
}

// dispatchQueued is Core::dispatch_queued: one recipient, proven queued; an
// uncertain outcome recovers acceptance with dispatch.show, never a resend.
func dispatchQueued(core *Core, input *Object, identity, unqueuedCode, role string) (any, *SquadError) {
	operation, _ := Str(input.Get("operationId"))
	recipient := firstOf(input.Get("recipientIds"))
	receipt, err := dispatchAutomated(core, input, identity)
	if err != nil {
		if err.Code != "SQUAD_CORE_UNAVAILABLE" && err.Code != "STORAGE_UNAVAILABLE" {
			return nil, newError(err.Code, err.Message+" Operation "+operation+".")
		}
		shown, showErr := core.API("dispatch.show", Obj("operationId", operation))
		if showErr != nil {
			return nil, newError(err.Code, err.Message+" Operation "+operation+"; recover acceptance with dispatch.show before retrying.")
		}
		receipt = shown
	}
	items, ok := Arr(Path(receipt, "items"))
	_, hasRequest := Path(firstOf(Path(receipt, "items")), "requestId").(string)
	if Path(receipt, "operationId") != operation || !ok || len(items) != 1 || !Equal(Path(items[0], "recipientId"), recipient) ||
		Path(items[0], "acceptance") != "queued" || !hasRequest {
		return nil, newError(unqueuedCode, "Operation "+operation+" was not accepted for the "+role+"; inspect its receipt before retrying.")
	}
	return receipt, nil
}

type idleAnnouncement struct{ operationID, recipientID, body string }

func idleStateText(state string) string {
	word := state != "" && strings.IndexFunc(state, func(c rune) bool {
		return !(c < 0x80 && (unicode.IsLetter(c) || unicode.IsDigit(c) || c == '_' || c == '-'))
	}) < 0
	if word {
		return state
	}
	return idleQuoted(state)
}

func idleQuoted(text string) string {
	if text == "" {
		return "none"
	}
	return Encode(text)
}

func idleBody(squad *Squad, member *Member, over idleOver, after time.Duration, zone *time.Location) string {
	sinceMS := over.sinceMS
	name := oneLine(member.Name, 64)
	if name == "" {
		name = "unnamed member"
	}
	since := formatUint(sinceMS) + " ms"
	if sinceMS <= 1<<63-1 {
		since = time.UnixMilli(int64(sinceMS)).In(zone).Format("2006-01-02 15:04 -07:00")
	}
	values := [3][]rune{}
	for i, field := range []string{"state", "task", "pending"} {
		values[i] = []rune(oneLine(member.Fields[field], idleValueChars))
	}
	var row string
	for {
		row = "state=" + idleStateText(string(values[0])) + " · task=" + idleQuoted(string(values[1])) + " · pending=" + idleQuoted(string(values[2]))
		if len(row) <= idleRowBytes {
			break
		}
		// Only the row can be long; trim the longest value first.
		longest := 0
		for i := range values {
			if len(string(values[i])) >= len(string(values[longest])) { // max_by_key keeps the last
				longest = i
			}
		}
		if len(values[longest]) == 0 {
			break
		}
		values[longest] = values[longest][:len(values[longest])-1]
	}
	stale := ""
	if over.stalePending {
		stale = "Its pending held this alert back for " + formatUint(pendingExpiry) + "× the alert time and may be stale; clear it once answered.\n"
	}
	return "Idle alert · squad " + squad.Name + "\n" +
		name + " has been idle since " + since + " (alert after " + idleThreshold(after) + ").\n" +
		stale +
		"Row (when sent): " + row + "\n" +
		"Look: tmt focus " + member.ID + " · Talk: tmt talk " + member.ID + " \"<message>\" --detach"
}

func idleNotices(squad *Squad, members []*Member, setting IdleAlert, nowMS uint64, zone *time.Location, sleeping map[string]bool, waiting idleWaiting) []idleAnnouncement {
	var lead *Member
	for _, member := range members {
		if member.IsLead() {
			if lead != nil {
				return nil
			}
			lead = member
		}
	}
	if lead == nil {
		return nil
	}
	var notices []idleAnnouncement
	for _, member := range members {
		if member.IsLead() {
			continue
		}
		over, ok := assessIdle(member, setting, nowMS, sleeping, waiting)
		if !ok || over.excepted != "" {
			continue
		}
		notices = append(notices, idleAnnouncement{idleOperationID(squad.RoomID, member.ID, lead.ID, over.sinceMS), lead.ID, idleBody(squad, member, over, setting.After, zone)})
	}
	return notices
}

// IdleWatch remembers the last scan and the alerts already accepted.
type IdleWatch struct {
	lastMS   *int64
	accepted map[string]bool
}

func NewIdleWatch() *IdleWatch { return &IdleWatch{accepted: map[string]bool{}} }

// due: one scan a minute, and never on the first tick after a long gap.
func (w *IdleWatch) due(nowMS int64) bool {
	scan := false
	if w.lastMS != nil {
		if gap := nowMS - *w.lastMS; gap >= 0 && gap <= idleWakeGapMS {
			if gap < idleScanEveryMS {
				return false
			}
			scan = true
		}
	}
	w.lastMS = &nowMS
	return scan
}

// Advance runs one scan when due; keep reports whether to continue.
func (w *IdleWatch) Advance(core *Core, configPath string, nowMS int64, zone *time.Location, keep func() bool) []*SquadError {
	if !w.due(nowMS) {
		return nil
	}
	return w.scan(core, configPath, nowMS, zone, keep)
}

// IdleScan is one scan for Core's clock, which decides when a scan is due.
// Core makes an alert that was accepted before a no-op.
func IdleScan(core *Core, configPath string, nowMS int64, zone *time.Location) *Object {
	watch := NewIdleWatch()
	warnings := watch.scan(core, configPath, nowMS, zone, func() bool { return true })
	return Obj("action", "idle-scan", "accepted", Num(uint64(len(watch.accepted))), "warnings", warningsDocument(warnings), "complete", len(warnings) == 0)
}

func (w *IdleWatch) scan(core *Core, configPath string, nowMS int64, zone *time.Location, keep func() bool) []*SquadError {
	config, err := ReadConfig(configPath)
	if err != nil {
		return []*SquadError{err}
	}
	enabled := config.IdleAlertSquads()
	if len(enabled) == 0 {
		w.accepted = map[string]bool{}
		return nil
	}
	if !keep() {
		return nil
	}
	person, err := Person(core)
	if err != nil {
		return []*SquadError{err}
	}
	var inbox *Window
	if person != nil {
		if inbox, err = Inbox(core, person.ID); err != nil {
			return []*SquadError{err}
		}
	}
	waiting := waitingFromInbox(person != nil, inbox)
	if !waiting.complete {
		return nil
	}
	squads, err := ListSquads(core)
	if err != nil {
		return []*SquadError{err}
	}
	now := uint64(max(nowMS, 0))
	sleeping := sleepingMembers(core, now)
	var warnings []*SquadError
	stillOver := map[string]bool{}
	complete := true
	for i := range squads {
		squad := &squads[i]
		if !containsString(enabled, squad.Name) {
			continue
		}
		if !keep() {
			complete = false
			break
		}
		setting, err := config.IdleAlert(squad.Name)
		if err != nil {
			complete = false
			warnings = append(warnings, err)
			continue
		}
		if !setting.Enabled {
			continue
		}
		members, err := squad.Members(core, false)
		if err != nil {
			complete = false
			warnings = append(warnings, err)
			continue
		}
		for _, notice := range idleNotices(squad, members, setting, now, zone, sleeping, waiting) {
			if w.accepted[notice.operationID] {
				stillOver[notice.operationID] = true
				continue
			}
			if !keep() {
				complete = false
				break
			}
			input := Obj("operationId", notice.operationID, "recipientIds", []any{notice.recipientID}, "message", notice.body,
				"kind", "announcement", "room", Obj("kind", "direct", "roomId", squad.RoomID))
			if _, err := dispatchQueued(core, input, "", "SQUAD_IDLE_ALERT_NOT_QUEUED", "lead"); err != nil && err.Code != "DISPATCH_IDEMPOTENCY_CONFLICT" {
				complete = false
				warnings = append(warnings, err)
				continue
			}
			stillOver[notice.operationID] = true
		}
	}
	if complete {
		w.accepted = stillOver
	} else {
		for id := range stillOver {
			w.accepted[id] = true
		}
	}
	return warnings
}
