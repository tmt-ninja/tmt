package operations

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func invalid() *remoteprotocol.Error {
	return remoteprotocol.NewError("REMOTE_INPUT_INVALID", "Invalid remote operation input.")
}

// strict admits an object with every required member, optional ones, and
// nothing else, like a serde struct that denies unknown fields.
func strict(raw jsontext.Value, required, optional []string) (*object, bool) {
	parsed, ok := decodeObject(raw)
	if !ok {
		return nil, false
	}
	for _, name := range required {
		if _, ok := parsed.get(name); !ok {
			return nil, false
		}
	}
	for _, name := range parsed.names {
		if !slices.Contains(required, name) && !slices.Contains(optional, name) {
			return nil, false
		}
	}
	return parsed, true
}

// optionalText reads an Option<String> member: absent and null are none.
func optionalText(parsed *object, name string) (*string, bool) {
	value, present := parsed.get(name)
	if !present || value.Kind() == 'n' {
		return nil, true
	}
	result, ok := text(value)
	return &result, ok
}

func requiredText(parsed *object, name string) (string, bool) {
	value, _ := parsed.get(name)
	return text(value)
}

// intent is a dispatch's input.
type intent struct {
	OperationID  string
	RecipientIDs []string
	Message      string
	Kind         string
	ExpectedName *string
	RemoteDevice *string
}

type dispatch struct {
	Version       uint64
	Operation     string
	Originator    *string
	Identity      *string
	Input         intent
	RequestDigest *string
	CreatedAtMs   *uint64
}

func parseDispatch(payload []byte) (dispatch, error) {
	parsed, ok := strict(payload, []string{"version", "operation", "input"},
		[]string{"originator", "identity", "requestDigest", "createdAtMs"})
	if !ok {
		return dispatch{}, invalid()
	}
	var value dispatch
	version, _ := parsed.get("version")
	value.Version, ok = unsigned(version)
	operation, operationOK := requiredText(parsed, "operation")
	originator, originatorOK := optionalText(parsed, "originator")
	identity, identityOK := optionalText(parsed, "identity")
	digest, digestOK := optionalText(parsed, "requestDigest")
	created, createdOK := optionalUnsigned(parsed, "createdAtMs")
	input, _ := parsed.get("input")
	parsedIntent, intentOK := parseIntent(input)
	if !ok || !operationOK || !originatorOK || !identityOK || !digestOK || !createdOK || !intentOK {
		return dispatch{}, invalid()
	}
	value.Operation, value.Originator, value.Identity, value.RequestDigest, value.CreatedAtMs, value.Input =
		operation, originator, identity, digest, created, parsedIntent
	if value.RequestDigest != nil {
		if _, err := remoteprotocol.DecodeBinary(*value.RequestDigest, 32); err != nil {
			return dispatch{}, invalid()
		}
	}
	attribution := false
	switch {
	case value.Originator != nil && value.Identity == nil:
		attribution = *value.Originator == "anonymous"
	case value.Originator == nil && value.Identity != nil:
		attribution = remoteprotocol.CoreID(*value.Identity)
	}
	recipients := value.Input.RecipientIDs
	if value.Version != 1 || value.Operation != "dispatch.create" || !attribution ||
		(value.Input.Kind != "request" && value.Input.Kind != "announcement") || len(recipients) > 1 ||
		len(recipients) == 0 && (value.Input.ExpectedName == nil || value.CreatedAtMs == nil) ||
		!remoteprotocol.CoreID(value.Input.OperationID) {
		return dispatch{}, invalid()
	}
	for _, id := range recipients {
		if !remoteprotocol.CoreID(id) {
			return dispatch{}, invalid()
		}
	}
	return value, nil
}

func optionalUnsigned(parsed *object, name string) (*uint64, bool) {
	value, present := parsed.get(name)
	if !present || value.Kind() == 'n' {
		return nil, true
	}
	result, ok := unsigned(value)
	return &result, ok
}

func parseIntent(raw jsontext.Value) (intent, bool) {
	parsed, ok := strict(raw, []string{"operationId", "message", "kind"}, []string{"recipientIds", "expectedName", "remoteDevice"})
	if !ok {
		return intent{}, false
	}
	var value intent
	var idOK, messageOK, kindOK, nameOK bool
	value.OperationID, idOK = requiredText(parsed, "operationId")
	value.Message, messageOK = requiredText(parsed, "message")
	value.Kind, kindOK = requiredText(parsed, "kind")
	value.ExpectedName, nameOK = optionalText(parsed, "expectedName")
	if d, present := parsed.get("remoteDevice"); present {
		name, ok := text(d)
		if !ok || !remoteprotocol.ValidDeviceName(name) {
			return intent{}, false
		}
		value.RemoteDevice = &name
	}
	value.RecipientIDs = []string{}
	if recipients, present := parsed.get("recipientIds"); present && json.Unmarshal(recipients, &value.RecipientIDs) != nil {
		return intent{}, false
	}
	return value, idOK && messageOK && kindOK && nameOK && value.RecipientIDs != nil
}

// clientDispatch is a client's dispatch.create: only the anonymous
// originator; a caller never selects an identity.
func clientDispatch(payload []byte) (dispatch, error) {
	value, err := parseDispatch(payload)
	if err == nil && (value.Identity != nil || value.Input.RemoteDevice != nil) {
		return dispatch{}, invalid()
	}
	return value, err
}

// frozenDispatch is a journaled dispatch.create: the anonymous form a client
// sent, or the same send attributed to the person at this machine.
func frozenDispatch(frozen []byte) (dispatch, error) {
	value, err := parseDispatch(frozen)
	if err == nil && len(value.Input.RecipientIDs) == 0 {
		return dispatch{}, invalid()
	}
	return value, err
}

func permits(grant remoteprotocol.Grant, value intent) error {
	authority, err := grant.Authority()
	if err != nil {
		return remoteprotocol.NewError("REMOTE_STATE_UNAVAILABLE", "Stored grant authority is invalid.")
	}
	_, talk := slices.BinarySearch(grant.Scopes, "talk")
	for _, id := range value.RecipientIDs {
		talk = talk && authority.PermitsAgent(id)
	}
	if !talk {
		return remoteprotocol.NewError("REMOTE_SCOPE_DENIED", "Recipient is not permitted.")
	}
	return nil
}

// heldIntent validates a frozen send for the grant that owns it.
func heldIntent(grant remoteprotocol.Grant, id string, frozen []byte) (intent, error) {
	value, err := frozenDispatch(frozen)
	if err != nil {
		return intent{}, err
	}
	if value.Input.OperationID != id {
		return intent{}, invalid()
	}
	return value.Input, permits(grant, value.Input)
}

// HeldRecipients is the store's view of heldIntent.
func HeldRecipients(grant remoteprotocol.Grant, id string, frozen []byte) ([]string, error) {
	value, err := heldIntent(grant, id, frozen)
	return value.RecipientIDs, err
}

var _ remotestore.HeldIntent = HeldRecipients

// readInput admits {"version":1,"operation":<this operation>,"input":...}
// and returns input.
func readInput(permit *session.Permit) (jsontext.Value, error) {
	parsed, ok := strict(permit.Message.Envelope().Payload, []string{"version", "operation", "input"}, nil)
	if !ok {
		return nil, invalid()
	}
	version, _ := parsed.get("version")
	number, versionOK := unsigned(version)
	operation, operationOK := requiredText(parsed, "operation")
	if !versionOK || !operationOK || number != 1 || operation != permit.Message.Envelope().Operation {
		return nil, invalid()
	}
	input, _ := parsed.get("input")
	return input, nil
}

// field reads one required string member of a strict single-member input.
func field(raw jsontext.Value, name string) (string, error) {
	parsed, ok := strict(raw, []string{name}, nil)
	if !ok {
		return "", invalid()
	}
	value, ok := requiredText(parsed, name)
	if !ok {
		return "", invalid()
	}
	return value, nil
}
