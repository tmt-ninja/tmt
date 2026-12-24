package operations

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// Budgets the capabilities reply reports; remotestore enforces them.
const (
	callsPerMinute     = 120
	sendsPerMinute     = 20
	approvalsPerMinute = 60
)

// Management answers the owner browser's remote.* operations (R5c). Without
// one they are refused.
type Management interface {
	Append(ctx context.Context, permit *session.Permit) ([]byte, error)
}

// Operations is the application operation owner the message service calls.
type Operations struct {
	core       *CoreClient
	stop       func() bool
	inputLimit int
	// retrySafe is cleared by unconfirmed Core cleanup: no other write until
	// a restart acquires the child-held lease.
	retrySafe  atomic.Bool
	management Management
}

// New returns an operation owner over core with no management.
func New(core *CoreClient, stop func() bool, inputLimit int, management Management) *Operations {
	operations := &Operations{core: core, stop: stop, inputLimit: inputLimit, management: management}
	operations.retrySafe.Store(true)
	return operations
}

var _ session.Operations = (*Operations)(nil)

func (o *Operations) api(input []byte) (jsontext.Value, error) {
	result, err := o.core.API(input, o.stop, OutputLimit)
	if errorCode(err) == "REMOTE_CORE_UNCERTAIN" {
		o.retrySafe.Store(false)
	}
	return result, err
}

func uncertain(id string) jsontext.Value {
	return raw(struct {
		State       string `json:"state"`
		OperationID string `json:"operationId"`
	}{"uncertain", id})
}

func wallNow() (uint64, error) {
	now := time.Now().UnixMilli()
	if now < 0 {
		return 0, remoteprotocol.StateUnavailable("clock before epoch")
	}
	return uint64(now), nil
}

func ownerTalk(permit *session.Permit) bool {
	_, talk := slices.BinarySearch(permit.Grant.Scopes, "talk")
	return permit.OwnerBrowser() && talk
}

// Append runs one admitted application request and returns its signed reply.
func (o *Operations) Append(ctx context.Context, permit *session.Permit) ([]byte, error) {
	operation := permit.Message.Envelope().Operation
	if strings.HasPrefix(operation, "remote.") {
		if o.management == nil {
			return nil, invalid()
		}
		return o.management.Append(ctx, permit)
	}
	if operation == "capabilities" {
		return o.capabilities(ctx, permit)
	}
	if strings.HasPrefix(operation, "core.settings.") {
		return o.coreSettings(ctx, permit)
	}
	if strings.HasPrefix(operation, "terminalSends.") {
		return o.terminalSends(ctx, permit)
	}
	if registered, ok := remoteprotocol.LookupOperation(operation); ok &&
		(registered.Class == remoteprotocol.ClassRead || registered.Class == remoteprotocol.ClassRecoveryObservation) {
		return o.read(ctx, permit)
	}
	if operation == "requests.sendNow" {
		return o.sendNow(ctx, permit)
	}
	if operation != "dispatch.create" {
		return nil, invalid()
	}
	return o.dispatch(ctx, permit)
}

func (o *Operations) capabilities(ctx context.Context, permit *session.Permit) ([]byte, error) {
	if parsed, ok := strict(permit.Message.Input, nil, nil); !ok || len(parsed.names) != 0 {
		return nil, invalid()
	}
	supported := []string{"agents.list", "identities.status", "check", "dispatch.create", "dispatch.show",
		"operation.show", "requests.show", "result"}
	if ownerTalk(permit) {
		supported = append(supported, "requests.sendNow", "terminalSends.list", "terminalSends.answer")
	}
	if o.management != nil && permit.OwnerBrowser() {
		supported = append(supported, "remote.settings.show", "remote.settings.set", "remote.devices.list",
			"remote.devices.rename", "remote.devices.revoke", "remote.devices.talk", "remote.management.operation",
			"remote.members.list", "remote.members.summary", "remote.members.machines", "remote.members.rename",
			"remote.members.sending", "remote.members.revoke", "remote.name.set")
	}
	if permit.OwnerBrowser() {
		supported = append(supported, "core.settings.show", "core.settings.set")
	}
	type limits struct {
		InputBytes                     int `json:"inputBytes"`
		OutputBytes                    int `json:"outputBytes"`
		CallsPerDevicePerMinute        int `json:"callsPerDevicePerMinute"`
		NewSendsPerDevicePerMinute     int `json:"newSendsPerDevicePerMinute"`
		OutstandingHeldPerDevice       int `json:"outstandingHeldPerDevice"`
		ApprovalsPerRecipientPerMinute int `json:"approvalsPerRecipientPerMinute"`
	}
	return permit.Response(ctx, struct {
		Version    int      `json:"version"`
		Profile    string   `json:"profile"`
		Binding    string   `json:"binding"`
		Operations []string `json:"operations"`
		Limits     limits   `json:"limits"`
	}{1, "local-v1", "loopback-http", supported, limits{o.inputLimit, OutputLimit, callsPerMinute, sendsPerMinute,
		remotestore.HeldBudget, approvalsPerMinute}})
}

// dispatch freezes a client's send, adopts it, and runs or holds it.
func (o *Operations) dispatch(ctx context.Context, permit *session.Permit) ([]byte, error) {
	envelope := permit.Message.Envelope()
	value, err := clientDispatch(envelope.Payload)
	if err != nil {
		return nil, err
	}
	if value.Input.OperationID != envelope.ID || value.Input.ExpectedName != nil || value.CreatedAtMs != nil {
		return nil, invalid()
	}
	if err := permits(permit.Grant, value.Input); err != nil {
		return nil, err
	}
	type frozenInput struct {
		OperationID  string   `json:"operationId"`
		RecipientIDs []string `json:"recipientIds"`
		Message      string   `json:"message"`
		Kind         string   `json:"kind"`
		RemoteDevice string   `json:"remoteDevice"`
	}
	frozen := raw(struct {
		Version    int         `json:"version"`
		Operation  string      `json:"operation"`
		Originator string      `json:"originator"`
		Input      frozenInput `json:"input"`
	}{1, "dispatch.create", "anonymous", frozenInput{value.Input.OperationID, value.Input.RecipientIDs, value.Input.Message, value.Input.Kind, permit.Grant.Name}})
	if len(frozen) > o.inputLimit {
		return nil, invalid()
	}
	// A retry finds the send already frozen: it asks Core nothing.
	known := false
	if now, err := wallNow(); err == nil {
		_, err = permit.WithStore(ctx, func(store *remotestore.Store) error {
			_, err := store.OwnedRecord(ctx, permit.Grant, value.Input.OperationID, now)
			return err
		})
		known = err == nil
	}
	attributed, said := []byte(frozen), jsontext.Value(nil)
	if !known && permit.OwnerBrowser() {
		attributed, said = o.attributed(frozen)
	}
	if len(attributed) > o.inputLimit {
		attributed, said = frozen, nil
	}
	adopted, err := permit.Adopt(ctx, attributed, value.Input.RecipientIDs)
	if err != nil {
		return nil, err
	}
	// What was said is about this freeze: a retry that finds an earlier one
	// stored says nothing about it.
	if string(adopted.Frozen) != string(attributed) {
		said = nil
	}
	id := adopted.ID
	if !remoteprotocol.CoreID(id) {
		return nil, invalid()
	}
	now, err := wallNow()
	if err != nil {
		return nil, err
	}
	var owned remotestore.Owned
	if _, err := permit.WithStore(ctx, func(store *remotestore.Store) error {
		var err error
		owned, err = store.OwnedRecord(ctx, permit.Grant, id, now)
		return err
	}); err != nil {
		return nil, err
	}
	if owned.Operation != "dispatch.create" {
		return nil, invalid()
	}
	var payload jsontext.Value
	switch owned.Phase {
	case "held", "cancelled", "refused", "accepted":
		payload = ownedState(owned)
	default:
		// Holding the live session, store and IMMEDIATE transaction orders a
		// revocation against the actual bounded Core call.
		attempted := false
		var resolved jsontext.Value
		var resolveErr error
		_, err := permit.WithStore(ctx, func(store *remotestore.Store) error {
			var err error
			resolved, err = remotestore.Effect(ctx, store, permit.Grant, id, wallNow, HeldRecipients, func(frozen []byte) jsontext.Value {
				attempted = true
				var value jsontext.Value
				value, resolveErr = o.resolve(frozen, true, permit.Grant)
				return value
			})
			return err
		})
		switch {
		case err == nil && resolveErr == nil:
			payload = resolved
		case err == nil && errorCode(resolveErr) == "REMOTE_CLOSED":
			return nil, resolveErr
		case err != nil && !attempted:
			return nil, err
		default:
			payload = uncertain(id)
		}
	}
	if said != nil {
		if parsed, ok := decodeObject(payload); ok {
			parsed.set("identity", said)
			payload = parsed.encode()
		}
	}
	metadata, _, err := permit.OperationResponse(ctx, id, payload)
	if err != nil {
		return permit.Response(ctx, uncertain(id))
	}
	if _, err := permit.WithStore(ctx, func(store *remotestore.Store) error {
		now, err := wallNow()
		if err != nil {
			return err
		}
		return store.Settle(ctx, permit.Grant, id, payload, metadata, now)
	}); err != nil {
		// A post-effect storage or signing failure keeps the adopted frozen
		// intent for recovery.
		return permit.Response(ctx, uncertain(id))
	}
	permit.Changed()
	return permit.Response(ctx, payload)
}

// ownedState is a finished record's receipt, or its phase.
func ownedState(owned remotestore.Owned) jsontext.Value {
	switch owned.Phase {
	case "accepted", "cancelled", "refused":
		return owned.Receipt
	}
	return raw(struct {
		State       string `json:"state"`
		OperationID string `json:"operationId"`
	}{owned.Phase, owned.ID})
}

// resolve asks Core for the send's receipt and, when Core never saw it and a
// retry is safe under live authority, sends the frozen bytes.
func (o *Operations) resolve(frozen []byte, retry bool, grant remoteprotocol.Grant) (jsontext.Value, error) {
	value, err := frozenDispatch(frozen)
	if err != nil {
		return nil, err
	}
	id := value.Input.OperationID
	if value.Input.ExpectedName != nil {
		return refused(id, "REMOTE_CLOSED"), nil
	}
	receipt, err := o.api(apiInput("dispatch.show", struct {
		OperationID string `json:"operationId"`
	}{id}))
	if err == nil {
		return accepted(id, value.Input, receipt)
	}
	if errorCode(err) != "DISPATCH_NOT_FOUND" || !retry || !o.retrySafe.Load() {
		return uncertain(id), nil
	}
	now, err := wallNow()
	if err != nil {
		return nil, err
	}
	if !grant.LiveAt(now) {
		return nil, remoteprotocol.NewError("REMOTE_CLOSED", "Device authority ended.")
	}
	receipt, err = o.api(frozen)
	switch {
	case err == nil:
		return accepted(id, value.Input, receipt)
	case errorCode(err) == "DISPATCH_INVALID":
		return refused(id, "DISPATCH_INVALID"), nil
	}
	return uncertain(id), nil
}

func refused(id, reason string) jsontext.Value {
	return raw(struct {
		State       string `json:"state"`
		OperationID string `json:"operationId"`
		Reason      string `json:"reason"`
	}{"refused", id, reason})
}

func accepted(id string, value intent, receipt jsontext.Value) (jsontext.Value, error) {
	var reply struct {
		OperationID jsontext.Value   `json:"operationId"`
		Items       []jsontext.Value `json:"items"`
	}
	if json.Unmarshal(receipt, &reply) != nil || len(reply.Items) != 1 {
		return nil, invalid()
	}
	item, ok := decodeObject(reply.Items[0])
	if !ok {
		return nil, invalid()
	}
	requestRaw, _ := item.get("requestId")
	request, requestOK := text(requestRaw)
	recipientRaw, _ := item.get("recipientId")
	recipient, recipientOK := text(recipientRaw)
	acceptanceRaw, _ := item.get("acceptance")
	acceptance, _ := text(acceptanceRaw)
	operation, _ := text(reply.OperationID)
	_, referenceOK := remotestore.RequestReference(request)
	if !requestOK || !referenceOK || operation != id || len(value.RecipientIDs) == 0 || !recipientOK ||
		recipient != value.RecipientIDs[0] || acceptance != "queued" && acceptance != "recipientUnavailable" {
		return nil, invalid()
	}
	return raw(struct {
		State       string `json:"state"`
		OperationID string `json:"operationId"`
		RequestID   string `json:"requestId"`
	}{"accepted", id, request}), nil
}

// attributed is the Core payload for a send from the owner's paired device:
// attributed to the person at this machine through user.identity, so Digest
// does not hold the person's own messages. A refused name (USER_NAME_*)
// keeps the send anonymous with a typed notice; any other failure keeps it
// anonymous silently. A send is never blocked or retried by it.
func (o *Operations) attributed(frozen []byte) ([]byte, jsontext.Value) {
	person, err := o.api(apiInput("user.identity", empty{}))
	if err != nil {
		var coded *remoteprotocol.Error
		if code := errorCode(err); strings.HasPrefix(code, "USER_NAME_") && asError(err, &coded) {
			return frozen, raw(struct {
				State   string `json:"state"`
				Reason  string `json:"reason"`
				Message string `json:"message"`
			}{"anonymous", coded.Code, coded.Message})
		}
		return frozen, nil
	}
	identityRaw, _ := member(person, "identityId")
	identity, ok := text(identityRaw)
	payload, parsed := decodeObject(frozen)
	if !ok || !remoteprotocol.CoreID(identity) || !parsed {
		return frozen, nil
	}
	payload.remove("originator")
	payload.set("identity", raw(identity))
	var notice jsontext.Value
	if from, ok := member(person, "renamedFrom"); ok {
		if renamed, ok := text(from); ok {
			name, _ := member(person, "name")
			if name == nil {
				name = jsontext.Value("null")
			}
			notice = raw(struct {
				State       string         `json:"state"`
				Name        jsontext.Value `json:"name"`
				RenamedFrom string         `json:"renamedFrom"`
			}{"person", name, renamed})
		}
	}
	return payload.encode(), notice
}

func asError(err error, target **remoteprotocol.Error) bool {
	coded, ok := err.(*remoteprotocol.Error)
	if ok {
		*target = coded
	}
	return ok
}

// boundedWord admits a lowercase word of at most max bytes; with
// firstLetter, digits and '_' may follow only after a first letter.
func boundedWord(value jsontext.Value, max int, firstLetter bool) (string, bool) {
	word, ok := text(value)
	if !ok || word == "" || len(word) > max {
		return "", false
	}
	for index := range len(word) {
		char := word[index]
		lower := char >= 'a' && char <= 'z'
		tail := (index > 0 || !firstLetter) && (char == '_' || char >= '0' && char <= '9')
		if !lower && !tail {
			return "", false
		}
	}
	return word, true
}

// messageState projects the message state a client may show to exactly the
// published keys; a malformed state is omitted. canSendNow is display only:
// the owner's browser sees Core's answer, any other grant sees false.
func messageState(detail jsontext.Value, owner bool) (jsontext.Value, bool) {
	state, ok := member(detail, "messageState")
	if !ok {
		return nil, false
	}
	parsed, ok := decodeObject(state)
	if !ok {
		return nil, false
	}
	get := func(name string) jsontext.Value { value, _ := parsed.get(name); return value }
	reason, ok := decodeObject(get("reason"))
	if !ok {
		return nil, false
	}
	var canSendNow bool
	if json.Unmarshal(get("canSendNow"), &canSendNow) != nil || get("canSendNow").Kind() != 't' && get("canSendNow").Kind() != 'f' {
		return nil, false
	}
	millis := func(value jsontext.Value) (jsontext.Value, bool) {
		if value.Kind() == 'n' {
			return value, true
		}
		number, ok := unsigned(value)
		return raw(number), ok && number <= maxSafeInteger
	}
	word, wordOK := boundedWord(get("state"), 32, true)
	codeRaw, _ := reason.get("code")
	code, codeOK := boundedWord(codeRaw, 64, true)
	textRaw, _ := reason.get("text")
	reasonText, textOK := text(textRaw)
	latest, latestOK := millis(get("latestMs"))
	remaining, remainingOK := millis(get("remainingMs"))
	if !wordOK || !codeOK || !textOK || len(reasonText) > 256 || !latestOK || !remainingOK {
		return nil, false
	}
	type reasonOut struct {
		Code string `json:"code"`
		Text string `json:"text"`
	}
	return raw(struct {
		State       string         `json:"state"`
		Reason      reasonOut      `json:"reason"`
		LatestMs    jsontext.Value `json:"latestMs"`
		RemainingMs jsontext.Value `json:"remainingMs"`
		CanSendNow  bool           `json:"canSendNow"`
	}{word, reasonOut{code, reasonText}, latest, remaining, owner && canSendNow}), true
}

func plainLine(value string) bool {
	return value != "" && len(value) <= 256 && !strings.ContainsFunc(value, unicode.IsControl)
}
