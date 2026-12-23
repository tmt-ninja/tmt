package ops

import (
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The Digest owner and its plan suggestions (digest_owner.rs): one
// "digest-owner" document in ops.db.

const (
	digestOwnerLimit = 1024 * 1024
	digestMaxOpen    = 10
	digestMaxSettled = 50
	digestNoteLimit  = 500
)

var digestRules = managementRules{"SQUAD_DIGEST_PERMISSION_DENIED", "SQUAD_DIGEST_PERMISSION_DENIED",
	"change this digest", "Core returned an incomplete digest reference."}

// stateRoot is paths::state_root: <dataRoot>/ops.
func stateRoot(core *Core) (string, *SquadError) {
	value, err := core.API("storage.root", Obj())
	if err != nil {
		return "", err
	}
	root, ok := Str(Path(value, "dataRoot"))
	if !ok || !filepath.IsAbs(root) {
		return "", newError("SQUAD_CORE_INVALID", "storage.root returned no absolute dataRoot.")
	}
	return filepath.Join(root, "ops"), nil
}

type DigestOwner struct {
	ID, Name, SetBy string
	SetAtMS         uint64
}

type DigestChange struct {
	Field    string
	From, To any
}

type DigestSuggestion struct {
	ID, By, ByName   string
	CreatedAtMS      uint64
	Note             *string
	PlanID, PlanName string
	PlanRevision     uint64
	Mutation         any
	Changes          []DigestChange
	Affects          [][2]string
	State            string
	SettledAtMS      *uint64
	SettledBy        *string
	AppliedRevision  *uint64
}

type DigestOwnerDocument struct {
	Revision    uint64
	Owner       *DigestOwner
	Suggestions []DigestSuggestion
}

func digestOwnerInvalid() *SquadError {
	return newError("SQUAD_DIGEST_OWNER_INVALID", "Nothing was changed: this version of TMT cannot read who looks after Digest. Update it: tmt upgrade")
}

func optionalU64(value *uint64) any {
	if value == nil {
		return nil
	}
	return Num(*value)
}

func (d *DigestOwnerDocument) Encode() *Object {
	var owner any
	if d.Owner != nil {
		owner = Obj("identityId", d.Owner.ID, "name", d.Owner.Name, "setBy", d.Owner.SetBy, "setAtMs", Num(d.Owner.SetAtMS))
	}
	cards := make([]any, len(d.Suggestions))
	for i, card := range d.Suggestions {
		changes := make([]any, len(card.Changes))
		for j, change := range card.Changes {
			changes[j] = Obj("field", change.Field, "from", change.From, "to", change.To)
		}
		affects := make([]any, len(card.Affects))
		for j, member := range card.Affects {
			affects[j] = Obj("identityId", member[0], "name", member[1])
		}
		cards[i] = Obj("id", card.ID, "by", card.By, "byName", card.ByName, "createdAtMs", Num(card.CreatedAtMS), "note", optionalText(card.Note),
			"plan", Obj("id", card.PlanID, "name", card.PlanName, "revision", Num(card.PlanRevision)), "mutation", card.Mutation,
			"changes", changes, "affects", affects, "state", card.State, "settledAtMs", optionalU64(card.SettledAtMS),
			"settledBy", optionalText(card.SettledBy), "appliedRevision", optionalU64(card.AppliedRevision))
	}
	return Obj("version", Num(1), "revision", Num(d.Revision), "owner", owner, "suggestions", cards)
}

func decodeDigestOwner(value any) (*DigestOwnerDocument, *SquadError) {
	text := func(v any, key string) (string, bool) { return Str(Path(v, key)) }
	number := func(v any, key string) (uint64, bool) { return U64(Path(v, key)) }
	if version, ok := number(value, "version"); !ok || version != 1 {
		return nil, digestOwnerInvalid()
	}
	document := &DigestOwnerDocument{Suggestions: []DigestSuggestion{}}
	switch owner := Path(value, "owner").(type) {
	case nil:
	case *Object:
		id, ok1 := text(owner, "identityId")
		name, ok2 := text(owner, "name")
		by, ok3 := text(owner, "setBy")
		at, ok4 := number(owner, "setAtMs")
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return nil, digestOwnerInvalid()
		}
		document.Owner = &DigestOwner{id, name, by, at}
	default:
		return nil, digestOwnerInvalid()
	}
	cards, ok := Arr(Path(value, "suggestions"))
	if !ok {
		return nil, digestOwnerInvalid()
	}
	for _, raw := range cards {
		var card DigestSuggestion
		plan := Path(raw, "plan")
		var oks [8]bool
		card.ID, oks[0] = text(raw, "id")
		card.By, oks[1] = text(raw, "by")
		card.ByName, oks[2] = text(raw, "byName")
		card.CreatedAtMS, oks[3] = number(raw, "createdAtMs")
		card.PlanID, oks[4] = text(plan, "id")
		card.PlanName, oks[5] = text(plan, "name")
		card.PlanRevision, oks[6] = number(plan, "revision")
		card.State, oks[7] = text(raw, "state")
		for _, ok := range oks {
			if !ok {
				return nil, digestOwnerInvalid()
			}
		}
		switch card.State {
		case "open", "applied", "dismissed", "superseded":
		default:
			return nil, digestOwnerInvalid()
		}
		if note := Path(raw, "note"); note != nil {
			s, ok := note.(string)
			if !ok {
				return nil, digestOwnerInvalid()
			}
			card.Note = &s
		}
		card.Mutation = Path(raw, "mutation")
		changes, ok := Arr(Path(raw, "changes"))
		if !ok {
			return nil, digestOwnerInvalid()
		}
		card.Changes = []DigestChange{}
		for _, change := range changes {
			field, ok := text(change, "field")
			if !ok {
				return nil, digestOwnerInvalid()
			}
			card.Changes = append(card.Changes, DigestChange{field, Path(change, "from"), Path(change, "to")})
		}
		affects, ok := Arr(Path(raw, "affects"))
		if !ok {
			return nil, digestOwnerInvalid()
		}
		card.Affects = [][2]string{}
		for _, member := range affects {
			id, ok1 := text(member, "identityId")
			name, ok2 := text(member, "name")
			if !ok1 || !ok2 {
				return nil, digestOwnerInvalid()
			}
			card.Affects = append(card.Affects, [2]string{id, name})
		}
		optionalNumber := func(key string) (*uint64, bool) {
			raw := Path(raw, key)
			if raw == nil {
				return nil, true
			}
			n, ok := U64(raw)
			return &n, ok
		}
		var ok1, ok2, ok3 bool
		card.SettledAtMS, ok1 = optionalNumber("settledAtMs")
		card.AppliedRevision, ok2 = optionalNumber("appliedRevision")
		ok3 = true
		if by := Path(raw, "settledBy"); by != nil {
			s, ok := by.(string)
			ok3 = ok
			card.SettledBy = &s
		}
		if !ok1 || !ok2 || !ok3 {
			return nil, digestOwnerInvalid()
		}
		document.Suggestions = append(document.Suggestions, card)
	}
	revision, ok := number(value, "revision")
	if !ok {
		return nil, digestOwnerInvalid()
	}
	document.Revision = revision
	return document, nil
}

func (d *DigestOwnerDocument) openCount() int {
	count := 0
	for _, card := range d.Suggestions {
		if card.State == "open" {
			count++
		}
	}
	return count
}

func (d *DigestOwnerDocument) trim(nowMS uint64) {
	if open := d.openCount(); open > digestMaxOpen {
		retire := open - digestMaxOpen
		for i := range d.Suggestions {
			if retire > 0 && d.Suggestions[i].State == "open" {
				at := nowMS
				d.Suggestions[i].State, d.Suggestions[i].SettledAtMS = "superseded", &at
				retire--
			}
		}
	}
	drop := len(d.Suggestions) - d.openCount() - digestMaxSettled
	kept := d.Suggestions[:0]
	for _, card := range d.Suggestions {
		if drop > 0 && card.State != "open" {
			drop--
			continue
		}
		kept = append(kept, card)
	}
	d.Suggestions = kept
}

var digestOwnerSlot = Slot{Kind: "digest-owner", Key: "", Limit: digestOwnerLimit}

func digestOwnerRefused(refusal *Refusal) *SquadError {
	message := refusal.Message
	if refusal.Cause == StateBusy {
		message += " Run the same command again."
	}
	return newError("SQUAD_DIGEST_OWNER_STORE", message)
}

func decodeDigestOwnerBytes(data []byte) (*DigestOwnerDocument, *SquadError) {
	if data == nil {
		return &DigestOwnerDocument{Suggestions: []DigestSuggestion{}}, nil
	}
	value, err := Decode(data)
	if err != nil {
		return nil, digestOwnerInvalid()
	}
	return decodeDigestOwner(value)
}

func readDigestOwnerAt(root string) (*DigestOwnerDocument, *SquadError) {
	db, refusal := OpenExistingStateDatabase(root)
	if refusal != nil {
		return nil, digestOwnerRefused(refusal)
	}
	if db == nil {
		return decodeDigestOwnerBytes(nil)
	}
	defer db.Close()
	data, refusal := db.Read(digestOwnerSlot)
	if refusal != nil {
		return nil, digestOwnerRefused(refusal)
	}
	return decodeDigestOwnerBytes(data)
}

// ReadDigestOwner is the stored Digest owner document.
func ReadDigestOwner(core *Core) (*DigestOwnerDocument, *SquadError) {
	root, err := stateRoot(core)
	if err != nil {
		return nil, err
	}
	return readDigestOwnerAt(root)
}

func updateDigestOwner(root string, change func(*DigestOwnerDocument) *SquadError) (*DigestOwnerDocument, *SquadError) {
	db, refusal := OpenStateDatabase(root)
	if refusal != nil {
		return nil, digestOwnerRefused(refusal)
	}
	defer db.Close()
	var result *DigestOwnerDocument
	err := db.Update(digestOwnerSlot, func(current []byte) ([]byte, error) {
		document, err := decodeDigestOwnerBytes(current)
		if err != nil {
			return nil, err
		}
		if err := change(document); err != nil {
			return nil, err
		}
		document.Revision++
		result = document
		return []byte(Encode(document.Encode())), nil
	}, nil)
	var squadErr *SquadError
	var refused *Refusal
	switch {
	case err == nil:
		return result, nil
	case errors.As(err, &squadErr):
		return nil, squadErr
	case errors.As(err, &refused):
		return nil, digestOwnerRefused(refused)
	}
	return nil, newError("SQUAD_DIGEST_OWNER_STORE", err.Error())
}

func digestAdmit(owner *DigestOwner, actor string) *SquadError {
	switch {
	case owner == nil:
		return newError("SQUAD_DIGEST_PERMISSION_DENIED", "Not suggested: nobody looks after Digest yet. The user chooses one on the board, under Activity.")
	case owner.ID != actor:
		return newError("SQUAD_DIGEST_PERMISSION_DENIED", "Not suggested: only "+owner.Name+", who looks after Digest, can suggest changes to a plan. Send your idea to it.")
	}
	return nil
}

var planFieldKeys = []string{"state", "receiving", "sending", "routine", "talkLimit"}

// setPlanField is plan_fields::set.
func setPlanField(fields *Object, key, value string) string {
	value = strings.TrimSpace(value)
	if value == "inherit" {
		fields.Remove(key)
		return ""
	}
	oneOf := func(allowed []string, problem string) (any, string) {
		for _, word := range allowed {
			if word == value {
				return value, ""
			}
		}
		return nil, problem
	}
	var parsed any
	var problem string
	switch key {
	case "state":
		parsed, problem = oneOf([]string{"awake", "low", "focus", "sleep"}, "State is inherit, awake, low, focus or sleep.")
	case "sending":
		parsed, problem = oneOf([]string{"anyone", "leads", "paused"}, "Sending is inherit, anyone, leads or paused.")
	case "routine":
		parsed, problem = oneOf([]string{"run", "hold"}, "Routine is inherit, run or hold.")
	case "receiving":
		mode, minutes, batch := strings.Cut(value, ":")
		switch {
		case batch && mode == "batch":
			n, err := strconv.ParseUint(strings.TrimPrefix(strings.TrimSpace(minutes), "+"), 10, 64)
			if err != nil || n < 1 || n > 1440 {
				return "Batch minutes must be 1–1440."
			}
			parsed = Obj("mode", "batch", "intervalMs", Num(n*60_000))
		case !batch && value == "batch":
			return "Batch minutes must be 1–1440."
		case !batch && (value == "auto" || value == "direct" || value == "urgent" || value == "hold"):
			parsed = Obj("mode", value)
		default:
			return "Receiving is inherit, auto, direct, batch:<minutes>, urgent or hold."
		}
	case "talkLimit":
		if value == "unlimited" {
			parsed = nil
			break
		}
		n, err := strconv.ParseUint(strings.TrimPrefix(value, "+"), 10, 32)
		if err != nil || n == 0 {
			return "Talk limit must be positive, unlimited, or inherit."
		}
		parsed = Num(n)
	default:
		return "Fields are state, receiving, sending, routine and talkLimit."
	}
	if problem != "" {
		return problem
	}
	fields.Set(key, parsed)
	return ""
}

func digestChanges(before, after *Object) []DigestChange {
	changes := []DigestChange{}
	for _, key := range planFieldKeys {
		var from, to any = "inherit", "inherit"
		if before != nil && before.Has(key) {
			from = before.Get(key)
		}
		if after.Has(key) {
			to = after.Get(key)
		}
		if !Equal(from, to) {
			changes = append(changes, DigestChange{key, from, to})
		}
	}
	return changes
}

type DigestSuggestRequest struct {
	Identity *string
	Plan     string
	Sets     [][2]string
	Note     *string
}

// SuggestDigest stores the Digest owner's proposed plan change.
func SuggestDigest(core *Core, request DigestSuggestRequest) (*DigestSuggestion, *SquadError) {
	root, err := stateRoot(core)
	if err != nil {
		return nil, err
	}
	actor, err := managementActor(core, request.Identity, digestRules)
	if err != nil {
		return nil, err
	}
	stored, err := readDigestOwnerAt(root)
	if err != nil {
		return nil, err
	}
	if err := digestAdmit(stored.Owner, actor.ID); err != nil {
		return nil, err
	}
	if request.Note != nil && utf8.RuneCountInString(*request.Note) > digestNoteLimit {
		return nil, newError("SQUAD_INPUT_INVALID", "A note may have at most 500 characters.")
	}
	plans, err := core.API("orchestration.read", Obj("view", "plans", "plan", request.Plan))
	if err != nil {
		return nil, err
	}
	list, ok := Arr(Path(plans, "plans"))
	if !ok || len(list) != 1 {
		return nil, newError("ORCH_PLAN_NOT_FOUND", "No single plan matches "+request.Plan+".")
	}
	plan := list[0]
	before, _ := Path(plan, "fields").(*Object)
	fields := Obj()
	if before != nil {
		fields = before.Clone()
	}
	for _, set := range request.Sets {
		if problem := setPlanField(fields, set[0], set[1]); problem != "" {
			return nil, newError("SQUAD_INPUT_INVALID", problem)
		}
	}
	changes := digestChanges(before, fields)
	if len(changes) == 0 {
		return nil, newError("SQUAD_INPUT_INVALID", "This suggestion changes nothing in the plan.")
	}
	planObject, _ := plan.(*Object)
	if planObject == nil {
		return nil, unavailable("Core returned an incomplete plan.")
	}
	candidate := planObject.Clone().Set("fields", fields)
	planID, ok := Str(Path(plan, "id"))
	if !ok {
		return nil, unavailable("Core returned an incomplete plan.")
	}
	preview, err := core.API("orchestration.write", Obj("phase", "preview", "mutation", Obj("kind", "plan.set", "plan", planID, "candidate", candidate)))
	if err != nil {
		return nil, err
	}
	members, _ := Arr(Path(preview, "after", "members"))
	name := func(id string) string {
		for _, member := range members {
			if Path(member, "identityId") == id {
				if text, ok := Str(Path(member, "name")); ok {
					return text
				}
				break
			}
		}
		return id
	}
	affects := [][2]string{}
	previewChanges, _ := Arr(Path(preview, "changes"))
	for _, change := range previewChanges {
		if id, ok := Str(Path(change, "identityId")); ok {
			affects = append(affects, [2]string{id, name(id)})
		}
	}
	id, gerr := newV4()
	if gerr != nil {
		return nil, newError("SQUAD_DIGEST_OWNER_STORE", rustIOError(gerr))
	}
	revision, ok := U64(Path(plan, "revision"))
	if !ok {
		return nil, unavailable("Core returned an incomplete plan.")
	}
	planName, _ := Str(Path(plan, "name"))
	now := nowMS()
	card := DigestSuggestion{ID: id, By: actor.ID, ByName: actor.Name, CreatedAtMS: now, Note: request.Note, PlanID: planID,
		PlanName: planName, PlanRevision: revision, Mutation: Path(preview, "mutation"), Changes: changes, Affects: affects, State: "open"}
	if _, err := updateDigestOwner(root, func(document *DigestOwnerDocument) *SquadError {
		// The owner may have changed while Core previewed.
		if err := digestAdmit(document.Owner, card.By); err != nil {
			return err
		}
		document.Suggestions = append(document.Suggestions, card)
		document.trim(now)
		return nil
	}); err != nil {
		return nil, err
	}
	return &card, nil
}

func digestOwnerConflict() *SquadError {
	return newError("SQUAD_DIGEST_OWNER_CONFLICT", "Not saved: who looks after Digest changed at the same moment. Run the command again.")
}

// assignDigestOwner sets or clears the owner; a former owner's open cards
// retire without a decision.
func assignDigestOwner(root string, expectedRevision uint64, owner *DigestOwner, by string, nowMS uint64) (*DigestOwnerDocument, *SquadError) {
	return updateDigestOwner(root, func(document *DigestOwnerDocument) *SquadError {
		if document.Revision != expectedRevision {
			return digestOwnerConflict()
		}
		if owner != nil {
			owner = &DigestOwner{ID: owner.ID, Name: owner.Name, SetBy: by, SetAtMS: nowMS}
		}
		for i := range document.Suggestions {
			card := &document.Suggestions[i]
			if card.State == "open" && (owner == nil || owner.ID != card.By) {
				card.State, card.SettledAtMS = "superseded", &nowMS
			}
		}
		document.Owner = owner
		document.trim(nowMS)
		return nil
	})
}

// settleDigestSuggestion closes an open card: applied (with Core's
// resulting configuration revision) or dismissed.
func settleDigestSuggestion(root, id, state, by string, appliedRevision *uint64, nowMS uint64) (*DigestOwnerDocument, *SquadError) {
	return updateDigestOwner(root, func(document *DigestOwnerDocument) *SquadError {
		for i := range document.Suggestions {
			card := &document.Suggestions[i]
			if card.ID == id && card.State == "open" {
				card.State, card.SettledAtMS, card.SettledBy, card.AppliedRevision = state, &nowMS, &by, appliedRevision
				document.trim(nowMS)
				return nil
			}
		}
		return newError("SQUAD_DIGEST_SUGGESTION_SETTLED", "Not done: this suggestion was already answered. Look again to see the answer.")
	})
}

// digestPerson is the person at this terminal; the Digest owner and its
// cards belong to them, never to an agent.
func digestPerson(core *Core) (string, *SquadError) {
	person, err := CurrentUser(core)
	if err != nil {
		return "", err
	}
	caller, err := CallerIdentity(core)
	if err != nil {
		return "", err
	}
	// An agent hears who may do it, not how a user records a name.
	if caller != nil && (person == nil || caller.Me.ID != person.ID) {
		return "", newError("SQUAD_DIGEST_PERMISSION_DENIED", "Not changed: only the user chooses who looks after Digest and accepts its suggestions, in their own terminal or on the board.")
	}
	if person == nil {
		return "", newError("SQUAD_SENDER_UNKNOWN", "Not changed: TMT does not know your name yet. Set it once: tmt ops squad me <name>")
	}
	return person.ID, nil
}
