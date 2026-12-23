package operations

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

const maxCheckLines = 2_147_483_647

type readRequest struct {
	resources []string
	agent     string
	lines     *uint64
	request   string
	owned     *remotestore.Owned
}

// parseRead admits a read's input and names its resources.
func (o *Operations) parseRead(ctx context.Context, permit *session.Permit) (readRequest, error) {
	var request readRequest
	envelope := permit.Message.Envelope()
	switch envelope.Operation {
	case "agents.list":
		if parsed, ok := strict(permit.Message.Input, nil, nil); !ok || len(parsed.names) != 0 {
			return request, invalid()
		}
	case "identities.status":
		input, err := readInput(permit)
		if err != nil {
			return request, err
		}
		parsed, ok := strict(input, []string{"identityIds"}, nil)
		if !ok {
			return request, invalid()
		}
		ids, _ := parsed.get("identityIds")
		if json.Unmarshal(ids, &request.resources) != nil || request.resources == nil || len(request.resources) > 256 {
			return request, invalid()
		}
	case "check":
		parsed, ok := strict(envelope.Payload, []string{"agentId"}, []string{"lines"})
		if !ok {
			return request, invalid()
		}
		agent, agentOK := requiredText(parsed, "agentId")
		lines, linesOK := optionalUnsigned(parsed, "lines")
		if !agentOK || !linesOK || lines != nil && *lines > maxCheckLines {
			return request, invalid()
		}
		request.agent, request.lines, request.resources = agent, lines, []string{agent}
	case "requests.show", "result":
		input := jsontext.Value(envelope.Payload)
		if envelope.Operation == "requests.show" {
			var err error
			if input, err = readInput(permit); err != nil {
				return request, err
			}
		}
		id, err := field(input, "requestId")
		if err != nil {
			return request, err
		}
		reference, ok := remotestore.RequestReference(id)
		if !ok {
			return request, invalid()
		}
		request.request, request.resources = id, []string{reference}
	case "dispatch.show", "operation.show":
		input := permit.Message.Input
		if envelope.Operation == "dispatch.show" {
			var err error
			if input, err = readInput(permit); err != nil {
				return request, err
			}
		}
		id, err := field(input, "operationId")
		if err != nil || !remoteprotocol.CoreID(id) {
			return request, invalid()
		}
		now, err := wallNow()
		if err != nil {
			return request, err
		}
		var owned remotestore.Owned
		if _, err := permit.WithStore(ctx, func(store *remotestore.Store) error {
			var err error
			owned, err = store.OwnedRecord(ctx, permit.Grant, id, now)
			return err
		}); err != nil {
			return request, err
		}
		if owned.Operation != "dispatch.create" {
			return request, invalid()
		}
		request.owned = &owned
	default:
		return request, invalid()
	}
	return request, nil
}

// read answers a Core observation. Observations own no durable write: both
// fences stay short, and authority is rechecked even when the read fails.
func (o *Operations) read(ctx context.Context, permit *session.Permit) ([]byte, error) {
	operation := permit.Message.Envelope().Operation
	request, err := o.parseRead(ctx, permit)
	if err != nil {
		return nil, err
	}
	if operation == "identities.status" || operation == "check" {
		for _, id := range request.resources {
			if !remoteprotocol.CoreID(id) {
				return nil, invalid()
			}
		}
		for _, id := range request.resources {
			if !permit.Authority.PermitsAgent(id) {
				return nil, remoteprotocol.NewError("REMOTE_SCOPE_DENIED", "Agent is not permitted.")
			}
		}
	}
	if err := permit.Revalidate(ctx); err != nil {
		return nil, err
	}
	payload, readErr := o.observe(permit, request)
	if err := permit.Revalidate(ctx); err != nil {
		return nil, err
	}
	if readErr != nil {
		return nil, readErr
	}
	if owned := request.owned; operation == "operation.show" && owned != nil &&
		(owned.Phase == "dispatching" || owned.Phase == "uncertain") && stateOf(payload) == "accepted" {
		metadata, _, err := permit.OperationResponse(ctx, owned.ID, payload)
		if err != nil {
			return permit.Response(ctx, uncertain(owned.ID))
		}
		if _, err := permit.WithStore(ctx, func(store *remotestore.Store) error {
			now, err := wallNow()
			if err != nil {
				return err
			}
			return store.SettleRecovery(ctx, permit.Grant, owned.ID, payload, metadata, now)
		}); err != nil {
			return permit.Response(ctx, uncertain(owned.ID))
		}
		permit.Changed()
	}
	return permit.Response(ctx, payload)
}

func stateOf(payload jsontext.Value) string {
	value, _ := member(payload, "state")
	state, _ := text(value)
	return state
}

func (o *Operations) observe(permit *session.Permit, request readRequest) (jsontext.Value, error) {
	switch permit.Message.Envelope().Operation {
	case "agents.list":
		return o.agents(permit)
	case "identities.status":
		return o.api(permit.Message.Envelope().Payload)
	case "requests.show":
		detail, err := o.api(permit.Message.Envelope().Payload)
		if err != nil {
			return nil, err
		}
		parsed, ok := decodeObject(detail)
		if !ok {
			return detail, nil
		}
		if state, ok := messageState(detail, permit.OwnerBrowser()); ok {
			parsed.set("messageState", state)
		} else {
			parsed.remove("messageState")
		}
		return parsed.encode(), nil
	case "check":
		return o.core.Check(request.agent, request.lines, o.stop)
	case "result":
		detail, err := o.api(apiInput("requests.show", struct {
			RequestID string `json:"requestId"`
		}{request.request}))
		return resultState(request.request, detail, err, permit.OwnerBrowser())
	case "operation.show":
		owned := *request.owned
		switch owned.Phase {
		case "held", "accepted", "cancelled", "refused":
			return ownedState(owned), nil
		}
		if owned.Frozen == nil {
			return nil, remoteprotocol.StateUnavailable("owned frozen intent absent")
		}
		if _, err := heldIntent(permit.Grant, owned.ID, owned.Frozen); err != nil {
			return nil, err
		}
		// Missing or malformed Core receipts stay uncertain; observation never sends.
		payload, err := o.resolve(owned.Frozen, false, permit.Grant)
		if err != nil {
			return uncertain(owned.ID), nil
		}
		return payload, nil
	case "dispatch.show":
		owned := *request.owned
		switch owned.Phase {
		case "held", "cancelled", "refused":
			return ownedState(owned), nil
		}
		receipt, err := o.api(permit.Message.Envelope().Payload)
		if err != nil {
			return uncertain(owned.ID), nil
		}
		id, _ := member(receipt, "operationId")
		if operation, ok := text(id); !ok || operation != owned.ID {
			return nil, invalid()
		}
		return receipt, nil
	}
	return nil, invalid()
}

// agents projects tmt list to the identities this grant may reach.
func (o *Operations) agents(permit *session.Permit) (jsontext.Value, error) {
	value, err := o.core.Agents(o.stop)
	if err != nil {
		return nil, err
	}
	observed, err := wallNow()
	if err != nil {
		return nil, err
	}
	var reply struct {
		Identities *[]jsontext.Value `json:"identities"`
	}
	if json.Unmarshal(value, &reply) != nil || reply.Identities == nil {
		return nil, invalid()
	}
	agents := []jsontext.Value{}
	for _, row := range *reply.Identities {
		parsed, ok := decodeObject(row)
		if !ok {
			return nil, invalid()
		}
		get := func(name string) jsontext.Value { value, _ := parsed.get(name); return value }
		id, idOK := text(get("id"))
		if !idOK {
			return nil, invalid()
		}
		if !permit.Authority.PermitsAgent(id) {
			continue
		}
		name, nameOK := text(get("name"))
		presence, presenceOK := text(get("presence"))
		if !nameOK || !presenceOK {
			return nil, invalid()
		}
		projected := &object{}
		projected.set("id", raw(id))
		projected.set("name", raw(name))
		projected.set("presence", raw(presence))
		// Core's mark for the person's own identity: clients decide what it
		// leaves out, and it grants or removes nothing here.
		if string(get("person")) == "true" {
			projected.set("person", raw(true))
		}
		if delivery, ok := parsed.get("delivery"); ok {
			projected.set("delivery", delivery)
		}
		if driver, ok := text(get("runningDriver")); ok && driver != "" && len(driver) <= runningDriverBytes && driverShape(driver) {
			projected.set("runningDriver", raw(driver))
		}
		if activity, ok := member(row, "session", "activity"); ok {
			if state, since, ok := activityShape(activity); ok {
				projected.set("activity", raw(struct {
					State   jsontext.Value `json:"state"`
					SinceMs jsontext.Value `json:"sinceMs"`
				}{state, since}))
			}
		}
		projected.set("observedAtMs", raw(observed))
		agents = append(agents, projected.encode())
	}
	return raw(struct {
		Identities []jsontext.Value `json:"identities"`
	}{agents}), nil
}

func driverShape(driver string) bool {
	for index := range len(driver) {
		char := driver[index]
		if (char < 'a' || char > 'z') && (char < '0' || char > '9') && char != '-' {
			return false
		}
	}
	return true
}

func activityShape(activity jsontext.Value) (jsontext.Value, jsontext.Value, bool) {
	state, stateOK := member(activity, "state")
	since, sinceOK := member(activity, "sinceMs")
	word, _ := text(state)
	switch word {
	case "working", "idle", "unknown", "ended":
	default:
		return nil, nil, false
	}
	if !stateOK || !sinceOK {
		return nil, nil, false
	}
	if since.Kind() != 'n' {
		if number, ok := unsigned(since); !ok || number > maxSafeInteger {
			return nil, nil, false
		}
	}
	return state, since, true
}

// resultState is the client view of a request's final.
func resultState(id string, detail jsontext.Value, err error, owner bool) (jsontext.Value, error) {
	if errorCode(err) == "REQUEST_NOT_FOUND" {
		unavailable := &object{}
		unavailable.set("state", raw("unavailable"))
		unavailable.set("requestId", raw(id))
		unavailable.set("reason", raw("REQUEST_NOT_FOUND"))
		if owner {
			unavailable.set("requestMessage", jsontext.Value("null"))
		}
		return unavailable.encode(), nil
	}
	if err != nil {
		return nil, err
	}
	requestRaw, _ := member(detail, "requestId")
	if request, ok := text(requestRaw); !ok || request != id {
		return nil, invalid()
	}
	statusRaw, _ := member(detail, "final", "status")
	status, _ := text(statusRaw)
	result := &object{}
	switch status {
	case "not_submitted":
		result.set("state", raw("pending"))
		result.set("requestId", raw(id))
		if state, ok := messageState(detail, owner); ok {
			result.set("messageState", state)
		}
	case "retained":
		responseRaw, _ := member(detail, "final", "response")
		response, ok := text(responseRaw)
		if !ok {
			return nil, invalid()
		}
		result.set("state", raw("replied"))
		result.set("requestId", raw(id))
		result.set("message", raw(response))
	case "not_required", "expired", "unavailable":
		result.set("state", raw("unavailable"))
		result.set("requestId", raw(id))
	default:
		return nil, invalid()
	}
	if owner {
		message := jsontext.Value("null")
		if promptStatus, _ := member(detail, "prompt", "status"); textIs(promptStatus, "retained") {
			messageRaw, _ := member(detail, "prompt", "message")
			prompt, ok := text(messageRaw)
			// Core owns the stored dispatch-text bound; verify its retained-byte evidence.
			bytesRaw, _ := member(detail, "prompt", "messageBytes")
			if size, sizeOK := unsigned(bytesRaw); !ok || !sizeOK || size != uint64(len(prompt)) {
				return nil, invalid()
			}
			message = raw(prompt)
		}
		result.set("requestMessage", message)
	}
	return result.encode(), nil
}

func textIs(value jsontext.Value, want string) bool {
	got, ok := text(value)
	return ok && got == want
}
