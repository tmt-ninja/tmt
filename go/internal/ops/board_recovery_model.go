package ops

import (
	"slices"
	"strconv"
	"strings"
)

// Private projections of the public workspace JSON (board/recovery/
// model.rs) that the recovery window draws. Core alone owns recovery;
// validation of a read joins with the reader on the input port.

type recoverySummary struct {
	name, generation *string
	digest           string
	capturedAtMs     uint64
}

func (s recoverySummary) label() string {
	if s.name != nil {
		return *s.name
	}
	return "Latest"
}

func (s recoverySummary) selector() *string {
	if s.name != nil {
		return s.name
	}
	return s.generation
}

func (s recoverySummary) id() string {
	if selector := s.selector(); selector != nil {
		return "snapshot:" + *selector
	}
	return "snapshot:latest"
}

// recoveryStore is a tmux socket's snapshots, or the built-in host's ("").
type recoveryStore struct {
	socket  string
	builtin bool
}

type recoveryInventory struct {
	socket       *string
	snapshots    []recoverySummary
	socketStores []string
}

func (i recoveryInventory) store() recoveryStore {
	if i.socket == nil {
		return recoveryStore{builtin: true}
	}
	return recoveryStore{socket: *i.socket}
}

type recoverySession struct {
	id, name string
	windows  []recoveryLink
}

type recoveryLink struct {
	index  uint64
	window string
	active bool
}

type recoveryWindow struct {
	id, name, layout, visibleLayout string
	width, height                   uint64
	activePane                      string
}

type recoveryIdentity struct{ id, name, lifetime string }

type recoveryPane struct {
	id, window                      string
	index, left, top, width, height uint64
	cwd                             string
	identity                        *recoveryIdentity
	argv                            []string
}

type recoveryPlan struct {
	target, action string
	identity       *recoveryIdentity
}

type recoveryMember struct {
	capturedMember
	cwd *string
}

type recoveryMemberResult struct {
	name, status, message string
	retry, tail           *string
}

type recoveryPreview struct {
	members      []recoveryMember // non-nil for the built-in host, even when empty
	name         *string
	digest       string
	socket       string
	capturedAtMs uint64
	sessions     []recoverySession
	windows      []recoveryWindow
	panes        []recoveryPane
	sessionPlans []recoveryPlan
	panePlans    []recoveryPlan
}

func (p *recoveryPreview) counts() string {
	count := func(actions ...string) int {
		total := 0
		for _, plan := range p.sessionPlans {
			for _, action := range actions {
				if plan.action == action {
					total++
				}
			}
		}
		return total
	}
	return strconv.Itoa(len(p.sessions)) + " sessions · " + strconv.Itoa(count("create")) + " create · " +
		strconv.Itoa(count("name_in_use", "skip_existing")) + " name in use · " + strconv.Itoa(count("unknown")) + " unknown · " +
		strconv.Itoa(len(p.windows)) + " windows · " + strconv.Itoa(len(p.panes)) + " panes"
}

type recoverySessionResult struct {
	recorded, name, action                string
	native, restoredAs, retainedBootstrap *string
}

type recoveryMapping struct{ recorded, native string }

type recoveryRevival struct {
	recorded        string
	native, name    *string
	status, message string
}

type recoveryRestore struct {
	members        []recoveryMemberResult
	fresh          bool
	name           *string
	digest         string
	layoutOnly     bool
	status         string
	sessions       []recoverySessionResult
	windows, panes []recoveryMapping
	failures       []string
	revival        []recoveryRevival
}

func optionalString(value any) *string {
	if text, ok := value.(string); ok {
		return &text
	}
	return nil
}

func jsonUint(value any) uint64 {
	number, _ := U64(value)
	return number
}

func objects(value any) []*Object {
	items, _ := value.([]any)
	var out []*Object
	for _, item := range items {
		if object, ok := item.(*Object); ok {
			out = append(out, object)
		}
	}
	return out
}

func str(object *Object, key string) string {
	text, _ := object.Get(key).(string)
	return text
}

func decodeRecoveryInventory(document *Object) recoveryInventory {
	inventory := recoveryInventory{socket: optionalString(document.Get("socket"))}
	for _, entry := range objects(document.Get("snapshots")) {
		inventory.snapshots = append(inventory.snapshots, recoverySummary{name: optionalString(entry.Get("name")),
			generation: optionalString(entry.Get("generation")), digest: str(entry, "digest"), capturedAtMs: jsonUint(entry.Get("capturedAtMs"))})
	}
	for _, socket := range objects(document.Get("socketStores")) {
		inventory.socketStores = append(inventory.socketStores, str(socket, "socket"))
	}
	return inventory
}

func decodeRecoveryIdentity(value any) *recoveryIdentity {
	object, ok := value.(*Object)
	if !ok {
		return nil
	}
	return &recoveryIdentity{id: str(object, "id"), name: str(object, "name"), lifetime: str(object, "lifetime")}
}

func decodeRecoveryPreview(document *Object) *recoveryPreview {
	snapshot, _ := document.Get("snapshot").(*Object)
	if snapshot == nil {
		snapshot = &Object{}
	}
	preview := &recoveryPreview{name: optionalString(document.Get("name")), digest: str(document, "digest"),
		capturedAtMs: jsonUint(snapshot.Get("capturedAtMs"))}
	if server, ok := snapshot.Get("server").(*Object); ok {
		preview.socket = str(server, "socket")
	}
	for _, session := range objects(snapshot.Get("sessions")) {
		item := recoverySession{id: str(session, "id"), name: str(session, "name")}
		for _, link := range objects(session.Get("windows")) {
			active, _ := link.Get("active").(bool)
			item.windows = append(item.windows, recoveryLink{jsonUint(link.Get("index")), str(link, "window"), active})
		}
		preview.sessions = append(preview.sessions, item)
	}
	for _, window := range objects(snapshot.Get("windows")) {
		preview.windows = append(preview.windows, recoveryWindow{str(window, "id"), str(window, "name"), str(window, "layout"),
			str(window, "visibleLayout"), jsonUint(window.Get("width")), jsonUint(window.Get("height")), str(window, "activePane")})
	}
	for _, pane := range objects(snapshot.Get("panes")) {
		item := recoveryPane{id: str(pane, "id"), window: str(pane, "window"), index: jsonUint(pane.Get("index")), left: jsonUint(pane.Get("left")),
			top: jsonUint(pane.Get("top")), width: jsonUint(pane.Get("width")), height: jsonUint(pane.Get("height")), cwd: str(pane, "cwd"),
			identity: decodeRecoveryIdentity(pane.Get("identity"))}
		if command, ok := pane.Get("command").(*Object); ok {
			for _, arg := range command.Get("argv").([]any) {
				text, _ := arg.(string)
				item.argv = append(item.argv, text)
			}
		}
		preview.panes = append(preview.panes, item)
	}
	for _, plan := range objects(document.Get("sessions")) {
		preview.sessionPlans = append(preview.sessionPlans, recoveryPlan{target: str(plan, "session"), action: str(plan, "action")})
	}
	for _, plan := range objects(document.Get("panes")) {
		preview.panePlans = append(preview.panePlans, recoveryPlan{target: str(plan, "pane"), action: str(plan, "action"), identity: decodeRecoveryIdentity(plan.Get("identity"))})
	}
	return preview
}

func decodeRecoveryRestore(document *Object) *recoveryRestore {
	layoutOnly, _ := document.Get("layoutOnly").(bool)
	restore := &recoveryRestore{name: optionalString(document.Get("name")), digest: str(document, "digest"), layoutOnly: layoutOnly, status: str(document, "status")}
	for _, session := range objects(document.Get("sessions")) {
		restore.sessions = append(restore.sessions, recoverySessionResult{recorded: str(session, "recorded"), name: str(session, "name"), action: str(session, "action"),
			native: optionalString(session.Get("native")), restoredAs: optionalString(session.Get("restoredAs")), retainedBootstrap: optionalString(session.Get("retainedBootstrap"))})
	}
	for _, mapping := range objects(document.Get("windows")) {
		restore.windows = append(restore.windows, recoveryMapping{str(mapping, "recorded"), str(mapping, "native")})
	}
	for _, mapping := range objects(document.Get("panes")) {
		restore.panes = append(restore.panes, recoveryMapping{str(mapping, "recorded"), str(mapping, "native")})
	}
	failures, _ := document.Get("failures").([]any)
	for _, failure := range failures {
		text, _ := failure.(string)
		restore.failures = append(restore.failures, text)
	}
	for _, revival := range objects(document.Get("revival")) {
		restore.revival = append(restore.revival, recoveryRevival{recorded: str(revival, "recorded"), native: optionalString(revival.Get("native")),
			name: optionalString(revival.Get("name")), status: str(revival, "status"), message: str(revival, "message")})
	}
	return restore
}

// validSnapshotName is model::valid_name.
func validSnapshotName(name string) bool {
	if name == "" || len(name) > 64 || name == "latest" {
		return false
	}
	first := name[0]
	if !(first >= 'a' && first <= 'z' || first >= 'A' && first <= 'Z' || first >= '0' && first <= '9') {
		return false
	}
	return strings.IndexFunc(name, func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-') }) < 0
}

// Built-in previews and results share the same host, selector and digest.
// Core emits one row per recorded identity, in capture order. A partial
// result can exit zero when members only need the user's attention.
func builtinRecovery(doc *Object, job recoveryJob, success bool) (*recoveryOutcome, *SquadError) {
	version, _ := U64(doc.Get("version"))
	name := optionalString(doc.Get("name"))
	digest := str(doc, "digest")
	rows, ok := Arr(doc.Get("members"))
	if version != 1 || !sameStore(doc, job.store) || doc.Get("name") != nil && name == nil ||
		!sameOptional(name, job.name) || !validDigest(digest) || !ok {
		return nil, recoveryInvalid()
	}
	if job.kind == recoveryJobShow {
		captured, ok := U64(doc.Get("capturedAtMs"))
		if !ok {
			return nil, recoveryInvalid()
		}
		p := &recoveryPreview{name: name, digest: digest, capturedAtMs: captured, members: make([]recoveryMember, 0, len(rows))}
		seen := map[string]bool{}
		for _, row := range rows {
			id, _ := Str(Path(row, "identityId"))
			label, ok := Str(Path(row, "name"))
			action, _ := Str(Path(row, "action"))
			dir := Path(row, "cwd")
			cwd := optionalString(dir)
			if id == "" || seen[id] || !ok || dir != nil && cwd == nil || !slices.Contains(recoveryMemberActions, action) {
				return nil, recoveryInvalid()
			}
			seen[id] = true
			p.members = append(p.members, recoveryMember{capturedMember{identity: id, name: label, action: action}, cwd})
		}
		return &recoveryOutcome{preview: p}, nil
	}
	fresh, ok := doc.Get("fresh").(bool)
	failures, hasFailures := Arr(doc.Get("failures"))
	if !ok || fresh != job.fresh || digest != job.digest || !hasFailures || len(rows) != len(job.members) {
		return nil, recoveryInvalid()
	}
	r := &recoveryRestore{name: name, digest: digest, fresh: fresh, status: str(doc, "status"), members: make([]recoveryMemberResult, 0, len(rows))}
	for _, failure := range failures {
		text, ok := Str(failure)
		if !ok {
			return nil, recoveryInvalid()
		}
		r.failures = append(r.failures, text)
	}
	failed, partial := false, false
	for i, row := range rows {
		id, _ := Str(Path(row, "identityId"))
		label, ok := Str(Path(row, "name"))
		status, _ := Str(Path(row, "status"))
		message, hasMessage := Str(Path(row, "message"))
		// Preview may report a renamed identity; restore uses the captured name.
		if id != job.members[i].identity || !ok || !hasMessage {
			return nil, recoveryInvalid()
		}
		switch status {
		case "failed":
			failed, partial = true, true
		case "needs_you":
			partial = true
		case "skipped", "started":
		default:
			return nil, recoveryInvalid()
		}
		retry, tail := Path(row, "retry"), Path(row, "tail")
		m := recoveryMemberResult{label, status, message, optionalString(retry), optionalString(tail)}
		if retry != nil && m.retry == nil || tail != nil && m.tail == nil {
			return nil, recoveryInvalid()
		}
		r.members = append(r.members, m)
	}
	if success == failed || partial && r.status != "partial" || !partial && r.status != "completed" {
		return nil, recoveryInvalid()
	}
	return &recoveryOutcome{restored: r}, nil
}
