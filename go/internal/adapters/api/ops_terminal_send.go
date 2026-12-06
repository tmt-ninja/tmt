//go:build darwin || linux

package api

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

const (
	opsTerminalSendsList   = "terminalSends.list"
	opsTerminalSendsAnswer = "terminalSends.answer"
	// terminalSendViaBytes is native VIA_BYTES.
	terminalSendViaBytes = 64
)

// TerminalSendLine is native api/terminal_send.rs line: one nonblank line of
// terminal script text, so no LF, CR or TAB.
func TerminalSendLine(text string) (string, bool) {
	if strings.ContainsAny(text, "\n\r\t") || !ptyprotocol.ValidCommand(text) {
		return "", false
	}
	return text, true
}

// terminalSendRequestText is native terminal_send::request_text.
func terminalSendRequestText(member, terminal, line string) string {
	return "Type one line into " + member + " › " + terminal + ", then Enter:\n" + line
}

func (s *requestSession) terminalSends() ports.TerminalSendStore {
	return storage.NewRequestService(s.store, dispatchWallClock{})
}

func terminalSendGone() *Fault {
	return &Fault{Code: "TERMINAL_NOT_FOUND", Message: "No running terminal has this id; nothing was typed."}
}

// terminalSendRefusal keeps a store refusal's code and message; anything
// else is unavailable.
func terminalSendRefusal(err error) *Fault {
	var typed *core.RequestFailure
	if errors.As(err, &typed) {
		return &Fault{Code: typed.Code, Message: typed.Message}
	}
	return unavailable()
}

// identityName is native terminal_send.rs name: a live identity's name,
// else the id itself.
func (s *requestSession) identityName(ctx context.Context, id core.IdentityID) (string, *Fault) {
	name := string(id)
	err := s.store.Read(ctx, func(tx ports.StoreTx) error {
		identity, retired, err := tx.Identities().FindHistoricalIdentity(id)
		if err == nil && identity != nil && !retired {
			name = string(identity.Name)
		}
		return err
	})
	if err != nil {
		return "", unavailable()
	}
	return name, nil
}

// TerminalSend is native api/terminal_send.rs send for the CLI: sender is the
// caller's verified identity, never an envelope field. The owning member
// and the configured person type at once through terminal.run's admission;
// anyone else's line becomes a request to the person.
func (s Server) TerminalSend(ctx context.Context, sender core.IdentityID, terminalID, line string) ([]byte, *Fault) {
	session := s.newRequestSession()
	value, fault := session.terminalSend(ctx, sender, terminalID, line)
	closeErr := session.close()
	if fault != nil {
		return nil, fault
	}
	if closeErr != nil {
		return nil, unavailable()
	}
	body, err := json.Marshal(value, json.Deterministic(true))
	if err != nil {
		return nil, unavailable()
	}
	return body, nil
}

func (s *requestSession) terminalSend(ctx context.Context, sender core.IdentityID, terminalID, line string) (any, *Fault) {
	if s.dispatchDelivery.Settings == nil {
		return nil, unavailable()
	}
	settings, err := s.dispatchDelivery.Settings()
	if err != nil {
		return nil, &Fault{Code: "CONFIG_ERROR", Message: "Could not load delivery settings."}
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	member, label, ok := pty.TerminalOwner(ctx, s.root, terminalID)
	if !ok {
		return nil, terminalSendGone()
	}
	person, err := ReadConfiguredPerson(ctx, s.store, settings.UserName)
	if err != nil {
		return nil, unavailable()
	}
	if sender == member || person != nil && person.ID == sender {
		if _, fault := s.runOpsAuxiliary(ctx, member, terminalID, line); fault != nil {
			return nil, fault
		}
		return struct {
			State      string `json:"state"`
			TerminalID string `json:"terminalId"`
		}{"typed", terminalID}, nil
	}
	if person == nil {
		return nil, &Fault{Code: "TERMINAL_SEND_NO_PERSON", Message: "No person is configured to allow the line; nothing was stored."}
	}
	memberName, fault := s.identityName(ctx, member)
	if fault != nil {
		return nil, fault
	}
	input := core.DispatchInput{
		OperationID:  core.DispatchOperationID(newOpsUUID()),
		RecipientIDs: []core.IdentityID{person.ID},
		Message:      terminalSendRequestText(memberName, label, line),
		Kind:         core.RequestKindRequest, Origin: core.RequestOriginAutomation,
		Originator: core.Originator{Kind: core.OriginatorVerified, IdentityID: &sender},
		Mode:       core.RequestDeliveryRequest,
	}
	_, send, err := s.terminalSends().CreateTerminalSend(ctx, input, core.NewTerminalSend{
		TerminalID: terminalID, MemberIdentityID: member, SenderIdentityID: sender, Line: line,
	}, settings.RetentionDays)
	if err != nil {
		return nil, terminalSendRefusal(err)
	}
	return struct {
		State       string         `json:"state"`
		SendID      core.RequestID `json:"sendId"`
		TerminalID  string         `json:"terminalId"`
		ExpiresAtMs uint64         `json:"expiresAtMs"`
	}{"pending", send.RequestID, terminalID, send.ExpiresAtMs}, nil
}

// terminalSendDocument is native terminal_send.rs document, in its order.
type terminalSendDocument struct {
	SendID      core.RequestID  `json:"sendId"`
	TerminalID  string          `json:"terminalId"`
	MemberID    core.IdentityID `json:"memberId"`
	Member      string          `json:"member"`
	SenderID    core.IdentityID `json:"senderId"`
	Sender      string          `json:"sender"`
	Line        string          `json:"line"`
	CreatedAtMs uint64          `json:"createdAtMs"`
	ExpiresAtMs uint64          `json:"expiresAtMs"`
	State       string          `json:"state"`
	Terminal    *string         `json:"terminal,omitempty"`
	Failure     *string         `json:"failure,omitempty"`
	AnsweredVia *string         `json:"answeredVia,omitempty"`
	SettledAtMs *uint64         `json:"settledAtMs,omitempty"`
}

func (s *requestSession) terminalSendDocument(ctx context.Context, send core.TerminalSend, terminal *string) (terminalSendDocument, *Fault) {
	member, fault := s.identityName(ctx, send.MemberIdentityID)
	if fault != nil {
		return terminalSendDocument{}, fault
	}
	sender, fault := s.identityName(ctx, send.SenderIdentityID)
	if fault != nil {
		return terminalSendDocument{}, fault
	}
	return terminalSendDocument{SendID: send.RequestID, TerminalID: send.TerminalID, MemberID: send.MemberIdentityID,
		Member: member, SenderID: send.SenderIdentityID, Sender: sender, Line: send.Line, CreatedAtMs: send.CreatedAtMs,
		ExpiresAtMs: send.ExpiresAtMs, State: string(send.State), Terminal: terminal, Failure: send.Failure,
		AnsweredVia: send.AnsweredVia, SettledAtMs: send.SettledAtMs}, nil
}

// respondTerminalSendsList is native terminal_send.rs list: expired lines
// settle first, then every listed send with its terminal label when the
// terminal still runs under its member.
func (s *requestSession) respondTerminalSendsList(ctx context.Context, request Request) (any, *Fault) {
	if !emptyObject(request.Input) {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	sends, err := s.terminalSends().ListTerminalSends(ctx)
	if err != nil {
		return nil, unavailable()
	}
	documents := make([]terminalSendDocument, 0, len(sends))
	for _, send := range sends {
		var terminal *string
		if owner, label, ok := pty.TerminalOwner(ctx, s.root, send.TerminalID); ok && owner == send.MemberIdentityID {
			terminal = &label
		}
		document, fault := s.terminalSendDocument(ctx, send, terminal)
		if fault != nil {
			return nil, fault
		}
		documents = append(documents, document)
	}
	return struct {
		Sends []terminalSendDocument `json:"sends"`
	}{documents}, nil
}

// respondTerminalSendsAnswer is native terminal_send.rs answer: one pending,
// unexpired send, once. Allow rechecks the terminal's owner, then types
// through the member's terminal.run admission; a refusal there settles it
// failed with that code, and nothing was typed.
func (s *requestSession) respondTerminalSendsAnswer(ctx context.Context, request Request) (any, *Fault) {
	var input struct {
		SendID core.RequestID `json:"sendId"`
		Allow  *bool          `json:"allow"`
		Via    *string        `json:"via"`
	}
	if !decodeObject(request.Input, &input) || input.Allow == nil || !validOpsRequestID(input.SendID) {
		return nil, invalid()
	}
	if input.Via != nil {
		via, ok := ptyprotocol.DisplayName(*input.Via)
		if !ok || len(via) > terminalSendViaBytes {
			return nil, invalid()
		}
		input.Via = &via
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	sends := s.terminalSends()
	send, err := sends.AnswerTerminalSend(ctx, input.SendID, *input.Allow, input.Via)
	if err != nil {
		return nil, terminalSendRefusal(err)
	}
	if send.State != core.TerminalSendAllowed {
		return s.terminalSendDocument(ctx, send, nil)
	}
	member, fault := s.identityName(ctx, send.MemberIdentityID)
	if fault != nil {
		return nil, fault
	}
	typing := core.TerminalSendTyping{Member: member, Terminal: send.TerminalID}
	failure := func(code string) { typing.Failure = &code }
	switch owner, label, ok := pty.TerminalOwner(ctx, s.root, send.TerminalID); {
	case ok && owner == send.MemberIdentityID:
		typing.Terminal = label
		if _, fault := s.runOpsAuxiliary(ctx, send.MemberIdentityID, send.TerminalID, send.Line); fault != nil {
			failure(fault.Code)
		}
	case ok:
		failure("TERMINAL_STALE")
	default:
		failure("TERMINAL_NOT_FOUND")
	}
	if err := sends.FinishTerminalSend(ctx, input.SendID, typing); err != nil {
		return nil, unavailable()
	}
	settled, err := sends.TerminalSend(ctx, input.SendID)
	if err != nil || settled == nil {
		return nil, unavailable()
	}
	// Native answer (api/terminal_send.rs:232-263): an allowed send's
	// document names the terminal it was typed into, or its id when the
	// terminal is stale or gone.
	return s.terminalSendDocument(ctx, *settled, &typing.Terminal)
}

// terminalSendsFor reads the terminal send behind each listed request; only
// a terminal send's request has one.
func (s *requestSession) terminalSendsFor(ctx context.Context, ids []core.RequestID) (map[core.RequestID]*core.TerminalSend, *Fault) {
	sends := map[core.RequestID]*core.TerminalSend{}
	store := s.terminalSends()
	for _, id := range ids {
		send, err := store.TerminalSend(ctx, id)
		if err != nil {
			return nil, unavailable()
		}
		if send != nil {
			sends[id] = send
		}
	}
	return sends, nil
}

// opsRequestTerminalSend is native request_history.rs's terminalSend object;
// a pending line past its expiry reads expired (history.rs terminal_send).
func opsRequestTerminalSend(send core.TerminalSend, now uint64) orderedObject {
	state := send.State
	if state == core.TerminalSendPending && now >= send.ExpiresAtMs {
		state = core.TerminalSendExpired
	}
	value := orderedObject{
		{"terminalId", send.TerminalID}, {"memberId", send.MemberIdentityID}, {"line", send.Line},
		{"state", state}, {"expiresAtMs", send.ExpiresAtMs}, {"settledAtMs", send.SettledAtMs},
	}
	if send.Failure != nil {
		value.set("failure", *send.Failure)
	}
	if send.AnsweredVia != nil {
		value.set("answeredVia", *send.AnsweredVia)
	}
	return value
}
