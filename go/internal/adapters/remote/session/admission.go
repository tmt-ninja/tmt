package session

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/lockwait"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// BindingAction is the route a signed message arrived on.
type BindingAction int

const (
	Append BindingAction = iota
	Subscribe
	Ack
)

func (action BindingAction) matches(envelope remoteprotocol.Envelope) bool {
	switch action {
	case Append:
		return envelope.Kind == "request"
	case Subscribe:
		return envelope.Kind == "control" && envelope.Operation == "subscribe"
	case Ack:
		return envelope.Kind == "control" && envelope.Operation == "ack"
	}
	return false
}

// Refusal is a refused message. A nil Signed refusal is unauthenticated and
// gets no reply; otherwise Signed is the machine-signed refusal to send.
type Refusal struct {
	Signed []byte
}

// Permit is one admitted message. It keeps the session busy until Release;
// releasing never refunds a consumed sequence or retries an effect.
type Permit struct {
	Message   remoteprotocol.SignedMessage
	Grant     remoteprotocol.Grant
	Authority remoteprotocol.Authority
	sessions  *Sessions
	busy      *atomic.Bool
}

// Release ends the message's in-flight claim on its session.
func (p *Permit) Release() { p.busy.Store(false) }

// OwnerBrowser reports whether the grant is the owner's own paired browser
// on the loopback door, whose pairing was confirmed at this machine's terminal.
// A device of the network entry never counts, whatever its member's role is.
func (p *Permit) OwnerBrowser() bool { return p.sessions.ownerBrowser(p.Grant) }

func (s *Sessions) ownerBrowser(grant remoteprotocol.Grant) bool {
	return grant.Kind == "browser" && grant.Origin == s.cfg.DoorOrigin && !remoteprotocol.NetworkOrigin(grant.Origin)
}

// chosenBrowser is the one answer to whether grant is the owner browser that
// the owner chose, now. It describes; an effect checks again in its own fence.
func (s *Sessions) chosenBrowser(ctx context.Context, store *remotestore.Store, grant remoteprotocol.Grant) (bool, error) {
	if !s.ownerBrowser(grant) {
		return false, nil
	}
	return store.Administers(ctx, grant)
}

// ChosenBrowser answers chosenBrowser for the message's live session.
func (p *Permit) ChosenBrowser(ctx context.Context) (chosen bool, err error) {
	_, err = p.WithStore(ctx, func(store *remotestore.Store) error {
		var err error
		chosen, err = p.sessions.chosenBrowser(ctx, store, p.Grant)
		return err
	})
	return chosen, err
}

// ChosenBrowser answers chosenBrowser for an owner request that a live session
// admitted.
func (s *Sessions) ChosenBrowser(ctx context.Context, device DeviceContext) (bool, error) {
	s.storeMu.Lock()
	defer s.storeMu.Unlock()
	grant, exists, err := s.cfg.Store.Grant(ctx, device.DeviceID)
	if err != nil || !exists || grant.Revision != device.GrantRevision {
		return false, err
	}
	return s.chosenBrowser(ctx, s.cfg.Store, grant)
}

// Response signs a reply to the permitted message.
func (p *Permit) Response(ctx context.Context, payload any) ([]byte, error) {
	return p.sessions.Response(ctx, p.Message, payload)
}

// OperationResponse signs operation metadata under its original ID to the
// device's live session, preferring the one this message came on.
func (p *Permit) OperationResponse(ctx context.Context, id string, payload any) ([]byte, bool, error) {
	session := p.Message.Envelope().SessionID
	return p.sessions.OperationResponse(ctx, p.Grant, id, payload, &session)
}

// Changed wakes journal waiters after the permit's owner committed a change.
func (p *Permit) Changed() { p.sessions.Changed() }

// Revalidate rechecks the persisted authority under the store fence.
// Admission is not an effect lease.
func (p *Permit) Revalidate(ctx context.Context) error {
	_, err := p.WithStore(ctx, func(*remotestore.Store) error { return nil })
	return err
}

// WithStore runs action under the live session and store fences after
// rechecking the session and the grant revision. It returns the live
// generation the action ran at.
func (p *Permit) WithStore(ctx context.Context, action func(*remotestore.Store) error) (uint64, error) {
	now, ok := wallNow()
	if !ok {
		return 0, remoteprotocol.StateUnavailable("clock before epoch")
	}
	return p.sessions.withLiveStore(ctx, p.Grant, p.Message, now, func(store *remotestore.Store, _ func() bool) error {
		return action(store)
	})
}

// Adopt commits sanitized metadata and frozen send ownership before the
// bounded Core call.
func (p *Permit) Adopt(ctx context.Context, frozen []byte, resources []string) (remotestore.Owned, error) {
	envelope := p.Message.Envelope()
	phase := "observed"
	if envelope.Operation == "dispatch.create" {
		phase = "dispatching"
		if p.Grant.Mode == "hold" {
			phase = "held"
		}
	}
	metadata, err := p.Response(ctx, remotestore.Receipt(envelope.ID, envelope.Operation, phase))
	if err != nil {
		return remotestore.Owned{}, err
	}
	now, ok := wallNow()
	if !ok {
		return remotestore.Owned{}, remoteprotocol.StateUnavailable("clock before epoch")
	}
	var owned remotestore.Owned
	_, err = p.WithStore(ctx, func(store *remotestore.Store) error {
		var err error
		owned, err = store.Adopt(ctx, p.Grant, p.Message, frozen, resources, metadata, now)
		return err
	})
	if err != nil {
		return remotestore.Owned{}, err
	}
	p.sessions.Changed()
	return owned, nil
}

func invalidControl() *remoteprotocol.Error {
	return remoteprotocol.NewError("REMOTE_INPUT_INVALID", "Invalid signed control payload.")
}

// subscribe long-polls the device's journal for up to waitMs.
func (p *Permit) subscribe(ctx context.Context) ([]byte, error) {
	var input struct {
		Cursor jsontext.Value `json:"cursor"`
		Limit  int            `json:"limit"`
		WaitMs uint64         `json:"waitMs"`
	}
	if !exactMembers(p.Message.Input, "cursor", "limit", "waitMs") ||
		json.Unmarshal(p.Message.Input, &input, json.RejectUnknownMembers(true)) != nil ||
		input.Limit < 1 || input.Limit > 50 || input.WaitMs > 25000 {
		return nil, invalidControl()
	}
	var cursor *string
	switch input.Cursor.Kind() {
	case 'n':
	case '"':
		var text string
		if json.Unmarshal(input.Cursor, &text) != nil {
			return nil, invalidControl()
		}
		cursor = &text
	default:
		return nil, invalidControl()
	}
	deadline := time.Now().Add(time.Duration(input.WaitMs) * time.Millisecond)
	for {
		now, ok := wallNow()
		if !ok {
			return nil, remoteprotocol.StateUnavailable("clock before epoch")
		}
		var page remotestore.Page
		generation, err := p.WithStore(ctx, func(store *remotestore.Store) error {
			var err error
			page, err = store.JournalPage(ctx, p.Grant, cursor, input.Limit, now)
			return err
		})
		if err != nil {
			return nil, err
		}
		if len(page.Entries) > 0 || !time.Now().Before(deadline) {
			return p.Response(ctx, page)
		}
		if err := p.sessions.Wait(generation, deadline); err != nil {
			return nil, err
		}
	}
}

// ack acknowledges observed journal entries through a cursor.
func (p *Permit) ack(ctx context.Context) ([]byte, error) {
	var input struct {
		Cursor string `json:"cursor"`
	}
	if !exactMembers(p.Message.Input, "cursor") || json.Unmarshal(p.Message.Input, &input, json.RejectUnknownMembers(true)) != nil {
		return nil, invalidControl()
	}
	now, ok := wallNow()
	if !ok {
		return nil, remoteprotocol.StateUnavailable("clock before epoch")
	}
	if _, err := p.WithStore(ctx, func(store *remotestore.Store) error { return store.Ack(ctx, p.Grant, input.Cursor, now) }); err != nil {
		return nil, err
	}
	return p.Response(ctx, struct {
		Cursor string `json:"cursor"`
	}{input.Cursor})
}

// exactMembers requires an object with every named member: a missing
// member is a refusal, not its zero value.
func exactMembers(input jsontext.Value, names ...string) bool {
	var members map[string]jsontext.Value
	if json.Unmarshal(input, &members) != nil || len(members) != len(names) {
		return false
	}
	for _, name := range names {
		if _, ok := members[name]; !ok {
			return false
		}
	}
	return true
}

// Admit decodes and admits one signed message for the journal or
// application owner; bindings never obtain authority to invoke Core.
func (s *Sessions) Admit(ctx context.Context, action BindingAction, requestOrigin *string, body []byte, payloadLimit int) (*Permit, *Refusal) {
	message, ok := remoteprotocol.DecodeSignedMessage(body, payloadLimit)
	if !ok {
		return nil, &Refusal{}
	}
	return s.AdmitMessage(ctx, action, requestOrigin, message)
}

// AdmitMessage is Admit for a message already decoded within its bound.
func (s *Sessions) AdmitMessage(ctx context.Context, action BindingAction, requestOrigin *string, message remoteprotocol.SignedMessage) (*Permit, *Refusal) {
	now, ok := wallNow()
	if !ok {
		return nil, &Refusal{}
	}
	grant, ok := s.authenticate(ctx, requestOrigin, message, now)
	if !ok {
		return nil, &Refusal{}
	}
	envelope := message.Envelope()
	busy, state, refusal := s.admitSession(ctx, grant, message)
	if refusal != nil {
		return nil, refusal
	}
	s.storeMu.Lock()
	err := s.cfg.Store.ChargeCall(ctx, grant.ClientID, now)
	s.storeMu.Unlock()
	if err != nil {
		return nil, s.refusal(ctx, message, errorCode(err), "Authenticated call budget exhausted.", nil)
	}
	if code, text := messagePolicy(action, grant, envelope); code != "" {
		if code == "REMOTE_SCOPE_DENIED" && text == "talk" {
			return nil, s.missingTalk(ctx, message)
		}
		return nil, s.refusal(ctx, message, code, text, nil)
	}
	if !busy.CompareAndSwap(false, true) {
		return nil, s.refusal(ctx, message, "REMOTE_REPLAY", "A message is already in flight.", nil)
	}
	sequence, _ := strconv.ParseUint(envelope.Sequence, 10, 64)
	s.storeMu.Lock()
	err = s.cfg.Store.ConsumeSequence(ctx, envelope.ClientID, envelope.SessionID, envelope.WindowID, sequence, now)
	s.storeMu.Unlock()
	if err != nil {
		busy.Store(false)
		return nil, s.refusal(ctx, message, errorCode(err), "Message sequence could not be admitted.", nil)
	}
	authority, err := grant.Authority()
	if err != nil {
		busy.Store(false)
		return nil, &Refusal{}
	}
	state.Touch()
	return &Permit{Message: message, Grant: grant, Authority: authority, sessions: s, busy: busy}, nil
}

// admitSession finds the message's live session, ending it when its door
// stopped, its revision changed or it expired.
func (s *Sessions) admitSession(ctx context.Context, grant remoteprotocol.Grant, message remoteprotocol.SignedMessage) (*atomic.Bool, *State, *Refusal) {
	envelope := message.Envelope()
	s.mu.Lock()
	session := s.live.bySession[envelope.SessionID]
	if session == nil {
		s.mu.Unlock()
		s.storeMu.Lock()
		code, limit, ended, err := s.cfg.Store.EndedReason(ctx, grant.ClientID, envelope.SessionID, s.cfg.WindowID)
		s.storeMu.Unlock()
		if err != nil || !ended {
			return nil, nil, &Refusal{}
		}
		return nil, nil, s.refusal(ctx, message, string(storedEnd(code)), "Session ended; reopen to continue.", limit)
	}
	if session.clientID != grant.ClientID {
		s.mu.Unlock()
		return nil, nil, &Refusal{}
	}
	reason := endReason("")
	switch {
	case s.live.stopped:
		reason = endServeStopped
	case session.grantRevision != grant.Revision:
		reason = endGrantChanged
	case s.expired(session):
		reason = endIdle
	}
	if reason != "" {
		err := s.remove(ctx, session.id, reason, nil)
		s.mu.Unlock()
		if err != nil {
			return nil, nil, &Refusal{}
		}
		return nil, nil, s.refusal(ctx, message, string(reason), "Session ended; reopen to continue.", nil)
	}
	s.mu.Unlock()
	return session.busy, session.state, nil
}

func messagePolicy(action BindingAction, grant remoteprotocol.Grant, envelope remoteprotocol.Envelope) (string, string) {
	if !action.matches(envelope) {
		return "REMOTE_INPUT_INVALID", "Route and signed operation disagree."
	}
	if remoteprotocol.NetworkOrigin(grant.Origin) {
		if action == Append && (envelope.Operation == "network.invite" || envelope.Operation == "network.status") {
			return "", ""
		}
		return "REMOTE_SCOPE_DENIED", "Network members have no Core scopes."
	}
	operation, ok := remoteprotocol.LookupOperation(envelope.Operation)
	if !ok {
		return "REMOTE_INPUT_INVALID", "Operation is not remotely callable."
	}
	if operation.Scope != "" && !permitsScope(grant, operation.Scope) {
		if operation.Scope == "talk" {
			return "REMOTE_SCOPE_DENIED", "talk"
		}
		return "REMOTE_SCOPE_DENIED", "Device scope does not admit this operation."
	}
	return "", ""
}

func errorCode(err error) string {
	var coded *remoteprotocol.Error
	if errors.As(err, &coded) {
		return coded.Code
	}
	return "REMOTE_STATE_UNAVAILABLE"
}

type wireError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Limit   *int   `json:"limit,omitzero"`
}

type errorPayload struct {
	Error wireError `json:"error"`
}

// refusal signs {"error":{"code","message"[,"limit"]}} for an authenticated
// message, or falls back to an unanswered refusal.
func (s *Sessions) refusal(ctx context.Context, message remoteprotocol.SignedMessage, code, text string, limit *int) *Refusal {
	return s.signedRefusal(ctx, message, errorPayload{Error: wireError{Code: code, Message: text, Limit: limit}})
}

func (s *Sessions) missingTalk(ctx context.Context, message remoteprotocol.SignedMessage) *Refusal {
	return s.signedRefusal(ctx, message, struct {
		Error struct {
			Code        string `json:"code"`
			Message     string `json:"message"`
			Scope       string `json:"scope"`
			SettingsURL string `json:"settingsUrl"`
		} `json:"error"`
	}{Error: struct {
		Code        string `json:"code"`
		Message     string `json:"message"`
		Scope       string `json:"scope"`
		SettingsURL string `json:"settingsUrl"`
	}{"REMOTE_SCOPE_DENIED", "Device scope does not admit this operation.", "talk", s.cfg.DoorOrigin + "/remote/settings"}})
}

func (s *Sessions) signedRefusal(ctx context.Context, message remoteprotocol.SignedMessage, payload any) *Refusal {
	response, err := s.Response(ctx, message, payload)
	if err != nil {
		return &Refusal{}
	}
	return &Refusal{Signed: response}
}

// withLiveStore holds the live and store fences through one durable action
// after rechecking the session and the grant revision.
func (s *Sessions) withLiveStore(ctx context.Context, expected remoteprotocol.Grant, message remoteprotocol.SignedMessage, now uint64,
	action func(*remotestore.Store, func() bool) error) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	envelope := message.Envelope()
	session := s.live.bySession[envelope.SessionID]
	if s.live.stopped || session == nil || session.clientID != expected.ClientID || s.expired(session) {
		s.storeMu.Lock()
		code, limit, ended, err := s.cfg.Store.EndedReason(ctx, expected.ClientID, envelope.SessionID, s.cfg.WindowID)
		s.storeMu.Unlock()
		if err != nil || !ended {
			code, limit = string(endIdle), nil
			if s.live.stopped {
				code = string(endServeStopped)
			}
		}
		return 0, &remoteprotocol.Error{Code: string(storedEnd(code)), Message: "Device session ended; reopen to continue.", Limit: limit}
	}
	s.storeMu.Lock()
	defer s.storeMu.Unlock()
	grant, exists, err := s.cfg.Store.Grant(ctx, expected.ClientID)
	if err != nil {
		return 0, err
	}
	if reason := authorityEnd(grant, exists, expected.Revision, now); reason != "" {
		return 0, remoteprotocol.NewError(string(reason), "Device authority changed or ended.")
	}
	if err := action(s.cfg.Store, func() bool { return !s.expired(session) }); err != nil {
		return 0, err
	}
	return s.live.generation, nil
}

// WithStoreOnly runs action under the store fence alone, for the local
// owner's held-send preview and cancellation.
func (s *Sessions) WithStoreOnly(action func(*remotestore.Store) error) error {
	s.storeMu.Lock()
	defer s.storeMu.Unlock()
	return action(s.cfg.Store)
}

// WithOperationStore runs an operation owner's action under the live and
// store fences while the door runs. The action rechecks the live grant at
// its own durable fence.
func (s *Sessions) WithOperationStore(action func(*remotestore.Store) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.live.stopped {
		return remoteprotocol.NewError(string(endServeStopped), "Door stopped.")
	}
	s.storeMu.Lock()
	defer s.storeMu.Unlock()
	return action(s.cfg.Store)
}

// OperationResponse publishes operation metadata under its original ID to
// the device's currently live session: the requested one, else the
// adopting one, else any live one. With none it signs historical metadata
// ordered by the journal cursor, which creates no live authority.
func (s *Sessions) OperationResponse(ctx context.Context, grant remoteprotocol.Grant, id string, payload any, responseSession *string) ([]byte, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.storeMu.Lock()
	origin, recorded, err := s.cfg.Store.OperationSession(ctx, grant.ClientID, id)
	s.storeMu.Unlock()
	if err != nil {
		return nil, false, err
	}
	if s.live.stopped {
		return nil, false, nil
	}
	available := func(id string) *entry {
		session := s.live.bySession[id]
		if session == nil || session.clientID != grant.ClientID || session.grantRevision != grant.Revision || s.expired(session) {
			return nil
		}
		return session
	}
	var session *entry
	if responseSession != nil {
		session = available(*responseSession)
	}
	if session == nil && recorded {
		session = available(origin)
	}
	if session == nil {
		for candidate := range s.live.bySession {
			if session = available(candidate); session != nil {
				break
			}
		}
	}
	sessionID, sequence := remoteprotocol.NewID(), uint64(1)
	if session != nil {
		sessionID = session.id
		s.storeMu.Lock()
		sequence, err = s.cfg.Store.ResponseSequence(ctx, grant.ClientID, session.id, s.cfg.WindowID)
		s.storeMu.Unlock()
		if err != nil {
			return nil, false, err
		}
	}
	now, ok := wallNow()
	if !ok {
		return nil, false, remoteprotocol.StateUnavailable("clock before epoch")
	}
	input := remoteprotocol.Envelope{Kind: "request", ID: id, MachineID: s.cfg.MachineID, WindowID: s.cfg.WindowID,
		ClientID: grant.ClientID, SessionID: sessionID, Sequence: "1", TimestampMs: now, Origin: grant.Origin,
		Operation: "dispatch.create", Payload: []byte("{}")}
	response, err := s.signedResponse(input, sessionID, sequence, payload, now)
	return response, err == nil, err
}

// WithTerminalStore bounds local writer admission. Never start the action
// after its deadline even if the previous holder unlocks at the boundary.
func (s *Sessions) WithTerminalStore(ctx context.Context, action func(*remotestore.Store) error) error {
	deadline := time.Now().Add(remotestore.AuthorityWait)
	if until, ok := ctx.Deadline(); ok && until.Before(deadline) {
		deadline = until
	}
	busy := remoteprotocol.NewError("REMOTE_MEMBER_BUSY", "Member authority is busy. No change started.")
	if !lockwait.Until(&s.storeMu, deadline) {
		return busy
	}
	defer s.storeMu.Unlock()
	if ctx.Err() != nil || !time.Now().Before(deadline) {
		return busy
	}
	return action(s.cfg.Store)
}
