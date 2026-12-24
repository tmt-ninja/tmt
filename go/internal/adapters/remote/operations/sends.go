package operations

import (
	"context"
	"encoding/json/jsontext"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// sendNowAnswer is what a send-now came to.
type sendNowAnswer struct {
	state  string
	reason string
	text   string
}

// sendNow carries the person's ask, at their own paired browser, that a
// message this device sent be typed now. Core decides and types; this is
// refused with Core never called unless the grant is the owner's browser
// and this device sent the request. A repeat is answered from Core's own
// state; the audit row commits with the call's fence.
func (o *Operations) sendNow(ctx context.Context, permit *session.Permit) ([]byte, error) {
	if !permit.OwnerBrowser() {
		return nil, remoteprotocol.NewError("REMOTE_SCOPE_DENIED", "Send now is for the owner's own browser.")
	}
	input, err := readInput(permit)
	if err != nil {
		return nil, err
	}
	id, err := field(input, "requestId")
	if err != nil {
		return nil, err
	}
	reference, ok := remotestore.RequestReference(id)
	if !ok {
		return nil, invalid()
	}
	digest, err := remotestore.Intent(permit.Message)
	if err != nil {
		return nil, err
	}
	var answer sendNowAnswer
	if _, err := permit.WithStore(ctx, func(store *remotestore.Store) error {
		var err error
		answer, err = remotestore.SendNowFence(ctx, store, permit.Grant, permit.Message.Envelope().ID, reference, digest[:],
			wallNow, func() sendNowAnswer { return o.sendNowOutcome(id) })
		return err
	}); err != nil {
		return nil, err
	}
	// Read back after the fence committed, so the lock is not held for it.
	return permit.Response(ctx, o.sendNowReply(id, answer))
}

// sendNowOutcome reads Core's own answers, never a guess: sent only when
// Core typed it; refused with Core's code when it typed nothing; unconfirmed
// when it may have typed it, including every failure on this side of the
// call; unavailable when the person could not be resolved or Core answered
// with another error.
func (o *Operations) sendNowOutcome(id string) sendNowAnswer {
	person, err := o.api(apiInput("user.identity", empty{}))
	if err != nil {
		return sendNowAnswer{state: "unavailable", reason: errorCode(err)}
	}
	identityRaw, _ := member(person, "identityId")
	identity, ok := text(identityRaw)
	if !ok || !remoteprotocol.CoreID(identity) {
		return sendNowAnswer{state: "unavailable", reason: "REMOTE_CORE_UNAVAILABLE"}
	}
	done, err := o.api(raw(struct {
		Version   int    `json:"version"`
		Operation string `json:"operation"`
		Identity  string `json:"identity"`
		Input     struct {
			RequestID string `json:"requestId"`
		} `json:"input"`
	}{Version: 1, Operation: "requests.sendNow", Identity: identity, Input: struct {
		RequestID string `json:"requestId"`
	}{id}}))
	if err == nil {
		status, _ := member(done, "status")
		switch word, _ := text(status); word {
		case "sent", "already":
			return sendNowAnswer{state: word}
		}
		return sendNowAnswer{state: "unconfirmed"}
	}
	coded := &remoteprotocol.Error{}
	asError(err, &coded)
	code := errorCode(err)
	switch {
	case code == "DELIVERY_UNCERTAIN":
		return sendNowAnswer{"unconfirmed", code, coded.Message}
	case code == "REMOTE_CORE_UNAVAILABLE" || code == "REMOTE_CORE_UNCERTAIN" || code == "REMOTE_IO":
		return sendNowAnswer{state: "unconfirmed", reason: code}
	case strings.HasPrefix(code, "SEND_NOW_") || code == "DELIVERY_AWAITING_APPROVAL" || code == "DELIVERY_CHANNEL_UNAVAILABLE" || code == "PANE_IN_MODE":
		return sendNowAnswer{"refused", code, coded.Message}
	}
	return sendNowAnswer{state: "unavailable", reason: code}
}

// sendNowReply is the outcome plus Core's fresh messageState. A code or
// sentence that is not a plain bounded word or line is left out.
func (o *Operations) sendNowReply(id string, answer sendNowAnswer) jsontext.Value {
	reply := &object{}
	reply.set("state", raw(answer.state))
	reply.set("requestId", raw(id))
	if answer.reason != "" && len(answer.reason) <= 64 && strings.Trim(answer.reason, "ABCDEFGHIJKLMNOPQRSTUVWXYZ_") == "" {
		reply.set("reason", raw(answer.reason))
		if plainLine(answer.text) {
			reply.set("reasonText", raw(answer.text))
		}
	}
	detail, err := o.api(apiInput("requests.show", struct {
		RequestID string `json:"requestId"`
	}{id}))
	if err == nil {
		if state, ok := messageState(detail, true); ok {
			reply.set("messageState", state)
		}
	}
	return reply.encode()
}

// terminalSends lists or answers the lines agents asked to type into a
// member's terminal. Refused with Core never called unless the grant is the
// owner's own browser. The answer names this device as where it was given,
// never a client's claim; its audit row commits with the call.
func (o *Operations) terminalSends(ctx context.Context, permit *session.Permit) ([]byte, error) {
	if !permit.OwnerBrowser() {
		return nil, remoteprotocol.NewError("REMOTE_SCOPE_DENIED", "Allowing a terminal line is for the owner's own browser.")
	}
	input, err := readInput(permit)
	if err != nil {
		return nil, err
	}
	var reply jsontext.Value
	var callErr error
	if permit.Message.Envelope().Operation == "terminalSends.list" {
		if parsed, ok := strict(input, nil, nil); !ok || len(parsed.names) != 0 {
			return nil, invalid()
		}
		reply, callErr = o.api(apiInput("terminalSends.list", empty{}))
	} else {
		parsed, ok := strict(input, []string{"sendId", "allow"}, nil)
		if !ok {
			return nil, invalid()
		}
		send, sendOK := requiredText(parsed, "sendId")
		allowRaw, _ := parsed.get("allow")
		if !sendOK || allowRaw.Kind() != 't' && allowRaw.Kind() != 'f' {
			return nil, invalid()
		}
		reference, ok := remotestore.RequestReference(send)
		if !ok {
			return nil, invalid()
		}
		digest, err := remotestore.Intent(permit.Message)
		if err != nil {
			return nil, err
		}
		ask := raw(struct {
			Version   int    `json:"version"`
			Operation string `json:"operation"`
			Input     struct {
				SendID string `json:"sendId"`
				Allow  bool   `json:"allow"`
				Via    string `json:"via"`
			} `json:"input"`
		}{Version: 1, Operation: "terminalSends.answer", Input: struct {
			SendID string `json:"sendId"`
			Allow  bool   `json:"allow"`
			Via    string `json:"via"`
		}{send, allowRaw.Kind() == 't', permit.Grant.Name}})
		type answer struct {
			reply jsontext.Value
			err   error
		}
		var result answer
		if _, err := permit.WithStore(ctx, func(store *remotestore.Store) error {
			var err error
			result, err = remotestore.TerminalSendFence(ctx, store, permit.Grant, permit.Message.Envelope().ID, reference, digest[:],
				wallNow, func() answer { value, err := o.api(ask); return answer{value, err} })
			return err
		}); err != nil {
			return nil, err
		}
		reply, callErr = result.reply, result.err
	}
	if callErr != nil {
		return nil, callErr
	}
	return permit.Response(ctx, reply)
}
