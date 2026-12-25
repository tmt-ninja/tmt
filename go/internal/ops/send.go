package ops

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// User messages through Core's public ports (send.rs, send/chat.rs,
// send/dispatch.rs, requests.rs delivery feedback). Core owns delivery,
// question settlement and captured turn output.

func refusedAction(message string) *SquadError { return newError("SQUAD_ACTION_REFUSED", message) }

// disposition is what Core did with an accepted detached request;
// acceptance is neither a reply nor proof the recipient saw anything.
type disposition int

const (
	dispositionSent disposition = iota
	dispositionUncertain
	dispositionQueued
	dispositionOffline
	dispositionHeld
)

// feedbackState is Core's delivery state, apart from its words.
type feedbackState int

const (
	feedbackUnknown feedbackState = iota
	feedbackSent
	feedbackBatched
	feedbackDelivered
	feedbackAnswered
	feedbackWorking
	feedbackUnconfirmed
	feedbackNotSent
	// feedbackWaiting is Core's not_sent request that is kept and can still
	// go: it waits, it has not failed.
	feedbackWaiting
)

// waits: nothing reached the agent yet.
func (f *deliveryFeedback) waits() bool {
	return f != nil && (f.state == feedbackSent || f.state == feedbackBatched || f.state == feedbackWaiting)
}

// handedOver: Core said that the agent has the message.
func (f *deliveryFeedback) handedOver() bool {
	return f != nil && (f.state == feedbackDelivered || f.state == feedbackWorking || f.state == feedbackAnswered)
}

func readFeedbackState(value any) feedbackState {
	text, _ := Str(value)
	return map[string]feedbackState{"sent": feedbackSent, "batched": feedbackBatched, "delivered": feedbackDelivered,
		"answered": feedbackAnswered, "working": feedbackWorking, "unconfirmed": feedbackUnconfirmed, "not_sent": feedbackNotSent}[text]
}

// glyph is the state's mark, or "" for an unknown state.
func (s feedbackState) glyph(glyphs clistyle.Glyphs) string {
	var mark clistyle.Mark
	switch s {
	case feedbackSent, feedbackWaiting:
		mark = clistyle.MarkOffline
	case feedbackBatched:
		mark = clistyle.MarkIdle
	case feedbackAnswered:
		if glyphs == clistyle.GlyphsUnicode {
			return "↩"
		}
		mark = clistyle.MarkDone
	case feedbackDelivered:
		mark = clistyle.MarkDone
	case feedbackWorking:
		mark = clistyle.MarkRunning
	case feedbackUnconfirmed:
		return "?"
	case feedbackNotSent:
		mark = clistyle.MarkFailed
	default:
		return ""
	}
	return mark.Glyph(glyphs)
}

// deliveryFeedback is Core's display-ready delivery wording; emphasis is a
// byte range local progress authored.
type deliveryFeedback struct {
	state    feedbackState
	text     string
	emphasis *[2]int
	// explains: the later parts of text only say why, and name no next step.
	explains bool
}

// explainingReasons are Core's reasons with such a text.
var explainingReasons = map[string]bool{"answered_by_turn": true, "answered_by_folded_turn": true, "turn_ended_without_answer": true,
	"turn_ended_without_reply": true, "reply_not_recorded": true, "no_turn_started": true, "held_to_save_usage": true}

// String is the plain status with its mark.
func (f deliveryFeedback) String() string {
	mark := f.state.glyph(clistyle.GlyphsUnicode)
	if f.state == feedbackWorking {
		mark = "⠹"
	}
	if mark == "" {
		return f.text
	}
	return mark + " " + f.text
}

func satSub(a, b uint64) uint64 {
	if b > a {
		return 0
	}
	return a - b
}

// messageState is Core's words for a message's delivery; unknown states
// keep their text without a mark.
func messageState(item any) *deliveryFeedback {
	value := Path(item, "messageState")
	text, ok := Str(Path(value, "reason", "text"))
	if !ok || text == "" {
		return nil
	}
	code, _ := Str(Path(value, "reason", "code"))
	feedback := &deliveryFeedback{state: readFeedbackState(Path(value, "state")), text: text, explains: explainingReasons[code]}
	if feedback.state == feedbackNotSent && canSendNow(item) {
		feedback.state = feedbackWaiting
	}
	if remaining, ok := U64(Path(value, "remainingMs")); ok && feedback.state == feedbackBatched {
		feedback.text += " · " + requestAge(remaining, 0)
	}
	return feedback
}

// canSendNow: only Core's explicit true offers a send-now.
func canSendNow(item any) bool { return Path(item, "messageState", "canSendNow") == true }

// isWorking: Core says the agent is working on this message.
func isWorking(item any) bool {
	return readFeedbackState(Path(item, "messageState", "state")) == feedbackWorking
}

// showRequest reads one request's detail; it acknowledges nothing.
func showRequest(core *Core, id string) (any, *SquadError) {
	return core.API("requests.show", Obj("requestId", id))
}

// accepted is an accepted request and its disposition.
type accepted struct {
	request     string
	disposition disposition
	// messageState is Core's delivery wording, read with canSendNow and working.
	messageState *deliveryFeedback
	canSendNow   bool
	working      bool
	// passthrough: Core accepted it as typed pane input.
	passthrough bool
	// fallback is the capability reason a request was sent instead.
	fallback string
	// warning: the accepted operation's journal could not be removed.
	warning string
}

// acceptedTalk reads Core's talk document; anything not plainly sent is
// queued, so the board never claims a delivery Core did not report.
func acceptedTalk(document any) (*accepted, *SquadError) {
	request, ok := Str(Path(document, "requestId"))
	if !ok {
		return nil, newError("SQUAD_CORE_UNAVAILABLE", "tmt talk returned no request ID.")
	}
	result := &accepted{request: request, disposition: dispositionQueued, messageState: messageState(document),
		canSendNow: canSendNow(document), working: isWorking(document)}
	status, _ := Str(Path(document, "status"))
	switch {
	case Path(document, "deliveryState") == "uncertain":
		result.disposition = dispositionUncertain
	case Path(document, "notification") == "held":
		result.disposition = dispositionHeld
	case Path(document, "offline") == true:
		result.disposition = dispositionOffline
	case status == "sent" || status == "completed":
		result.disposition = dispositionSent
	}
	return result, nil
}

// describe is the board notice; what names the message, such as "Note on alpha".
func (a *accepted) describe(what, to string) string {
	if a.messageState != nil {
		return to + ": " + a.messageState.String()
	}
	request := a.request
	switch a.disposition {
	case dispositionSent:
		return what + " sent to " + to + " (" + request + ")."
	case dispositionUncertain:
		return what + " handed to " + to + " (" + request + "); delivery is unconfirmed, do not resend."
	case dispositionOffline:
		return what + " queued for " + to + " (" + request + "): offline, it waits for their inbox."
	case dispositionHeld:
		return what + " held for " + to + " (" + request + ") until their digest checklist ends."
	}
	return what + " queued in " + to + "'s inbox (" + request + ")."
}

// retained names a request Core accepted before failing, so nobody resends it.
func retained(err *SquadError) *SquadError {
	if err.Request != "" && !strings.Contains(err.Message, err.Request) {
		copied := *err
		copied.Message += " Request " + err.Request + " is retained; do not resend."
		return &copied
	}
	return err
}

// sendTalk is a detached request from me to to in the squad's room; text
// that is only whitespace sends nothing.
func sendTalk(core *Core, squad, me, to, text string) (*accepted, *SquadError) {
	if strings.TrimSpace(text) == "" {
		return nil, refusedAction("Nothing to send.")
	}
	sent, err := core.JSONWithOperands([]string{"talk", "--identity", me, "--room", roomName(squad), "--detach"}, []string{to, text})
	if err != nil {
		return nil, retained(err)
	}
	return acceptedTalk(sent)
}

// sendNow types one of the person's held messages now, once. The notice is
// the state Core reports afterwards, in detail; nil when that read failed.
func sendNow(core *Core, me, request, to string) (notice string, detail any, err *SquadError) {
	if _, err := core.JSON("send-now", request, "--identity", me); err != nil {
		return "", nil, err
	}
	notice = "Sent now to " + to + "."
	if shown, err := showRequest(core, request); err == nil {
		detail = shown
		if label := messageState(detail); label != nil {
			notice = to + ": " + label.String()
		}
	}
	return notice, detail, nil
}

// leadRecipient is one dispatch recipient and how notices name it.
type leadRecipient struct{ squad, id, name string }

// dispatchIntent is one frozen dispatch, journalled before dispatch.create
// so an uncertain acceptance is recovered before any explicit retry.
type dispatchIntent struct {
	operation  string
	sender     string
	recipients []leadRecipient
	input      *Object
	recover    bool
	accepted   bool
	queued     bool
}

func newDispatchIntent(sender string, recipients []leadRecipient, kind string, room, text string) (*dispatchIntent, *SquadError) {
	operation, err := newV4()
	if err != nil {
		return nil, newError("SQUAD_DISPATCH_IO", err.Error())
	}
	var ids []string
	for _, recipient := range recipients {
		ids = append(ids, recipient.id)
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	recipientIDs := make([]any, len(ids))
	for index, id := range ids {
		recipientIDs[index] = id
	}
	input := Obj("operationId", operation, "recipientIds", recipientIDs, "message", text, "kind", kind)
	if room != "" {
		input.Set("room", Obj("kind", "direct", "roomId", room))
	}
	return &dispatchIntent{operation: operation, sender: sender, recipients: recipients, input: input}, nil
}

func dispatchIO(err error) *SquadError { return newError("SQUAD_DISPATCH_IO", err.Error()) }

// journal writes the intent once, create-new and 0600; an existing journal
// must hold the same bytes.
func (i *dispatchIntent) journal(config *Config) (string, *SquadError) {
	directory := filepath.Join(filepath.Dir(config.Path()), "board-dispatches")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return "", dispatchIO(err)
	}
	path := filepath.Join(directory, i.operation+".json")
	recipients := make([]any, len(i.recipients))
	for index, recipient := range i.recipients {
		recipients[index] = Obj("squad", recipient.squad, "id", recipient.id, "name", recipient.name)
	}
	data := []byte(Encode(Obj("version", Num(1), "senderId", i.sender, "recipients", recipients, "input", i.input)))
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	switch {
	case errors.Is(err, fs.ErrExist):
		existing, readErr := os.ReadFile(path)
		if readErr != nil {
			return "", dispatchIO(readErr)
		}
		if !bytes.Equal(existing, data) {
			return "", refusedAction("Saved dispatch intent changed; refuse retry.")
		}
		return path, nil
	case err != nil:
		return "", dispatchIO(err)
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		var dir *os.File
		if dir, err = os.Open(directory); err == nil {
			err = dir.Sync()
			_ = dir.Close()
		}
	}
	if err != nil {
		return "", dispatchIO(err)
	}
	return path, nil
}

func (i *dispatchIntent) uncertain(err *SquadError, path string) *SquadError {
	return newError(err.Code, "Acceptance uncertain for operation "+i.operation+"; inspect dispatch.show before sending again. Saved intent: "+path)
}

// submit sends the frozen intent once, recovering an uncertain acceptance
// by reading the same operation before considering a retry.
func (i *dispatchIntent) submit(core *Core, config *Config) (string, any, string, *SquadError) {
	if i.accepted {
		return "", nil, "", refusedAction("Notification already accepted; nothing sent again.")
	}
	path, err := i.journal(config)
	if err != nil {
		return "", nil, "", err
	}
	var receipt any
	if i.recover {
		receipt, err = core.API("dispatch.show", Obj("operationId", i.operation))
		if err != nil && err.Code == "DISPATCH_NOT_FOUND" {
			i.recover = false
			return i.submit(core, config)
		}
		if err != nil {
			return "", nil, "", i.uncertain(err, path)
		}
	} else {
		receipt, err = core.APIWrite("dispatch.create", i.input, i.sender)
		switch {
		case err != nil && (err.Code == "SQUAD_CORE_UNAVAILABLE" || err.Code == "STORAGE_UNAVAILABLE" || err.Code == "API_UNAVAILABLE"):
			i.recover = true
			shown, showErr := core.API("dispatch.show", Obj("operationId", i.operation))
			if showErr != nil {
				return "", nil, "", i.uncertain(err, path)
			}
			receipt = shown
		case err != nil:
			if removeErr := os.Remove(path); removeErr != nil {
				return "", nil, "", dispatchIO(removeErr)
			}
			return "", nil, "", err
		}
	}
	outcome, err := dispatchAcceptance(i.operation, i.recipients, receipt)
	if err != nil {
		i.recover = true
		return "", nil, "", newError(err.Code, err.Message+" Saved intent: "+path)
	}
	i.accepted = true
	items, _ := Arr(Path(receipt, "items"))
	i.queued = true
	for _, item := range items {
		if Path(item, "acceptance") != "queued" {
			i.queued = false
		}
	}
	if removeErr := os.Remove(path); removeErr != nil {
		warning := "Accepted operation " + i.operation + "; could not remove saved intent: " + removeErr.Error()
		return outcome + " " + warning, receipt, warning, nil
	}
	return outcome, receipt, "", nil
}

// dispatchAcceptance checks the receipt names exactly the intent's
// recipients, and words each one's acceptance.
func dispatchAcceptance(operation string, recipients []leadRecipient, receipt any) (string, *SquadError) {
	ids := map[string]bool{}
	for _, recipient := range recipients {
		ids[recipient.id] = true
	}
	unavailable := refusedAction("Acceptance unavailable for operation " + operation + "; inspect dispatch.show before sending again.")
	items, ok := Arr(Path(receipt, "items"))
	if !ok || Path(receipt, "operationId") != operation || len(items) != len(ids) {
		return "", unavailable
	}
	seen := map[string]bool{}
	var outcomes []string
	for _, item := range items {
		id, ok := Str(Path(item, "recipientId"))
		if !ok || !ids[id] || seen[id] {
			return "", refusedAction("Acceptance does not match operation " + operation + "; inspect dispatch.show before sending again.")
		}
		seen[id] = true
		state := ""
		switch acceptance, _ := Str(Path(item, "acceptance")); {
		case acceptance == "queued":
			if _, isText := Str(Path(item, "requestId")); isText {
				state = "queued"
			}
		case acceptance == "recipientUnavailable":
			state = "unavailable"
		}
		if state == "" {
			return "", unavailable
		}
		var names []string
		for _, recipient := range recipients {
			if recipient.id == id {
				names = append(names, clistyle.Escape(recipient.name))
			}
		}
		slices.Sort(names)
		outcomes = append(outcomes, strings.Join(slices.Compact(names), "/")+": "+state)
	}
	return strings.Join(outcomes, "; "), nil
}

// messageLimit is the largest message body Core accepts (1 MiB).
const messageLimit = 1 << 20

// chatUnavailable is the passthrough capability's reason, or "" when the
// recipient takes typed input; a missing capability is an older Core.
func chatUnavailable(document any, recipient string) string {
	rows, _ := Arr(Path(document, "identities"))
	for _, row := range rows {
		if Path(row, "id") != recipient || Path(row, "found") != true {
			continue
		}
		capability, ok := Path(row, "canPassthrough").(*Object)
		if !ok {
			break
		}
		available, _ := Bool(capability.Get("available"))
		reason, hasReason := Str(capability.Get("reason"))
		switch {
		case available && !hasReason:
			return ""
		case reason == "no_pane":
			return "There is no live pane."
		case reason == "not_running":
			return "The session is not running."
		case reason == "awaiting_approval":
			return "The agent is waiting for your approval."
		}
		break
	}
	return "Direct messages are unavailable."
}

// sendChat is person-authored chat: typed pane input when the recipient
// can take it, else the fallback request. Core revalidates sender and pane.
func sendChat(core *Core, config *Config, sender, recipient, text, fallback string, keepReply bool) (*accepted, *SquadError) {
	if strings.TrimSpace(text) == "" {
		return nil, refusedAction("Nothing to send.")
	}
	status, err := core.API("identities.status", Obj("identityIds", []any{recipient}))
	if err != nil {
		return nil, err
	}
	reason := chatUnavailable(status, recipient)
	if reason == "" {
		person, err := core.JSON("identity", "meta", "ls", "--identity", sender)
		if err != nil {
			return nil, err
		}
		if Path(person, "identityId") != sender {
			return nil, refusedAction("The sender identity changed; nothing sent.")
		}
		if Path(person, "metadata", "user") != "true" {
			reason = "The sender is not marked as a person."
		}
	}
	passthrough := reason == ""
	body := fallback
	if passthrough {
		body = text
	}
	if len(body) > messageLimit {
		return nil, refusedAction("Message including its request context exceeds 1 MiB; nothing sent. Draft retained.")
	}
	intent, err := newDispatchIntent(sender, []leadRecipient{{id: recipient, name: recipient}}, "request", "", body)
	if err != nil {
		return nil, err
	}
	if passthrough {
		intent.input.Set("mode", "passthrough")
	}
	if keepReply {
		intent.input.Set("keepReply", true)
	}
	// The mode and source are frozen in the journal before dispatch.create.
	_, receipt, warning, err := intent.submit(core, config)
	if err != nil {
		return nil, err
	}
	result, err := chatAccepted(receipt, recipient, passthrough, reason)
	if err != nil {
		return nil, err
	}
	result.warning = warning
	// A failed observation never turns an acceptance into a send failure.
	if detail, showErr := showRequest(core, result.request); showErr == nil {
		result.messageState, result.canSendNow, result.working = messageState(detail), canSendNow(detail), isWorking(detail)
	}
	return result, nil
}

func chatAccepted(receipt any, recipient string, passthrough bool, reason string) (*accepted, *SquadError) {
	items, _ := Arr(Path(receipt, "items"))
	var item any
	for _, candidate := range items {
		if Path(candidate, "recipientId") == recipient {
			item = candidate
			break
		}
	}
	if item == nil {
		return nil, refusedAction("Dispatch acceptance is unavailable; do not resend.")
	}
	if Path(item, "acceptance") != "queued" {
		return nil, refusedAction("The recipient is unavailable; nothing was accepted. Draft retained.")
	}
	request, ok := Str(Path(item, "requestId"))
	if !ok || request == "" {
		return nil, refusedAction("No request was accepted for this recipient.")
	}
	// A recovered receipt has no wake: it stays queued until requests.show.
	result := &accepted{request: request, disposition: dispositionQueued, passthrough: passthrough, fallback: reason}
	switch status, _ := Str(Path(receipt, "wake", "status")); status {
	case "sent":
		result.disposition = dispositionSent
	case "uncertain":
		result.disposition = dispositionUncertain
	case "unavailable":
		result.disposition = dispositionOffline
	}
	return result, nil
}
