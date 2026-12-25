package ops

import (
	"maps"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

// The Talk send (app.rs submit, conversation/outgoing.rs begin_outgoing
// and finished_send): Enter freezes the body, opens an outgoing entry in
// the session, sends on the action lane and settles the entry and its
// draft by ticket. A `!` draft runs as a Talk run (board_standalone.go).

// sendCompleted is Core's answer for one send (outgoing.rs Completed).
type sendCompleted struct {
	ticket  *sendTicket
	outcome sendOutcome
	what    string
	to      string
}

// sendAccepted: Core took it, or kept the request before failing.
func (c sendCompleted) sendAccepted() bool {
	return c.outcome.accepted != nil || c.outcome.err != nil && c.outcome.err.Request != ""
}

func (c sendCompleted) notice(glyphs clistyle.Glyphs) string {
	if accepted := c.outcome.accepted; accepted != nil && accepted.warning != "" {
		return accepted.warning
	}
	if c.ticket == nil {
		if c.outcome.err != nil {
			return c.outcome.err.Message
		}
		return c.outcome.accepted.describe(c.what, c.to)
	}
	accepted := c.outcome.accepted
	if accepted == nil {
		return c.outcome.err.Message
	}
	name := sanitize(c.to)
	if accepted.disposition == dispositionSent && c.ticket.run != nil {
		return "Sent the result to " + name + "."
	}
	if accepted.messageState != nil {
		return name + ": " + feedbackLabel(*accepted.messageState, glyphs)
	}
	switch accepted.disposition {
	case dispositionSent:
		return "Sent to " + name
	case dispositionOffline:
		return name + " offline; queued"
	case dispositionHeld:
		return "Held for " + name + "; digest active"
	case dispositionUncertain:
		return "Delivery unknown; do not resend"
	}
	return "Queued for " + name
}

// messageTag is the retained row-annotation prefix (requests/message.rs tag).
func messageTag(squad, row string) string { return "[" + squad + " · " + row + "] " }

// inlineBody frames editor content for a send without chat (message.rs
// inline_body); a quote at the start gets its own line after the tag.
func inlineBody(squad, row *string, message string, startsQuote bool) string {
	if squad == nil || row == nil {
		return message
	}
	if startsQuote {
		return strings.TrimRight(messageTag(*squad, *row), " ") + "\n" + message
	}
	return messageTag(*squad, *row) + message
}

// sentBody is the message as sent: chosen skills in the recipient's
// syntax, mentions by their current name (chat_quotes.rs
// quoted_message_with). Quote chips join with quotes.
func (a *boardApp) sentBody(input *boardInput) string {
	text := input.text.String()
	var body strings.Builder
	end := 0
	for _, fold := range input.text.Folds() {
		if name, ok := strings.CutPrefix(fold.Label, skillFold); ok && input.draftKey != nil {
			if report, _ := a.skills.report(input.draftKey.recipient); report != nil {
				body.WriteString(text[end:fold.Source.Start])
				body.WriteString(report.sent(name))
				end = fold.Source.End
				continue
			}
		}
		if identity, ok := mentioned(fold); ok {
			if agent, known := a.references.agents[identity]; known {
				body.WriteString(text[end:fold.Source.Start])
				body.WriteString(mentionTrigger + agent.mention())
				end = fold.Source.End
				continue
			}
		}
		source, quote := input.inlineQuotes[fold.ID]
		if !quote {
			continue
		}
		body.WriteString(text[end:fold.Source.Start])
		if source.exact {
			body.WriteString(blockquote(text[fold.Source.Start:fold.Source.End]))
		} else {
			body.WriteString(inlineQuote(text[fold.Source.Start:fold.Source.End]))
		}
		end = fold.Source.End
		body.WriteString(quoteEnd(text[end:]))
	}
	body.WriteString(text[end:])
	return body.String()
}

// Follow the draft's identity across a move. Never substitute a selected
// member, a reused name or a different sender for the original pair.
func (a *boardApp) refreshTalkTarget(input *boardInput) bool {
	key := input.draftKey
	if input.target == nil || a.view == nil {
		return false
	}
	target := input.target
	if key != nil {
		if target.Identity != key.recipient || a.view.meID == nil || *a.view.meID != key.sender {
			return false
		}
		if a.targetRow(*target) == nil {
			target = a.memberLinkTarget(key.recipient)
		}
		if target == nil || Path(a.targetRow(*target), "id") != key.recipient {
			return false
		}
	}
	name, named := Str(a.targetRow(*target).Get("name"))
	squad, known := a.targetSquad(*target)
	if !named || !known {
		return false
	}
	input.target, input.to, input.squad = target, name, squad
	return true
}

// submitTalk sends the Talk draft.
func (a *boardApp) submitTalk() {
	input := a.input
	if input == nil || input.compose != composeTalk {
		return
	}
	if strings.TrimSpace(input.text.String()) == "" {
		a.say("Nothing sent.")
		return
	}
	if !a.refreshTalkTarget(input) {
		a.say("Could not verify the original sender and agent. Draft kept.")
		return
	}
	if _, command, shell := shellPrefix(input.text.String()); shell {
		if input.draftKey == nil {
			a.say("Select a member; nothing was run.")
			return
		}
		script, ok := ptyprotocol.Script(command)
		if !ok || len(input.text.Folds()) > 0 || len(input.inlineQuotes) > 0 {
			a.say("Enter a script of at most 4,096 bytes without attachments; nothing was run.")
			return
		}
		a.openTalkRun(script, *input)
		return
	}
	if a.view.me == nil {
		a.say(a.unknownSender())
		return
	}
	if !a.quotesCurrent(*input.target, input) {
		a.say("The response source changed. Nothing sent. Draft retained.")
		return
	}
	name, squad := input.to, input.squad
	shownSquad := squad
	if shownSquad == "" {
		shownSquad = "Common pool"
	}
	body := a.sentBody(input)
	if work := a.work.references(); work != nil {
		expanded := expandWorkReferences(body, work, messageLimit)
		if expanded == nil {
			a.say("Message including Work titles exceeds 1 MiB; nothing sent. Draft retained.")
			return
		}
		body = *expanded
	}
	startsQuote := false
	for _, fold := range input.text.Folds() {
		if _, quote := input.inlineQuotes[fold.ID]; quote && fold.Source.Start == 0 {
			startsQuote = true
		}
	}
	fallback := inlineBody(&shownSquad, &name, body, startsQuote)
	chat := input.draftKey != nil
	text := fallback
	if chat {
		text = body
	}
	if strings.TrimSpace(text) == "" {
		a.say("Nothing sent.")
		return
	}
	if len(text) > messageLimit {
		a.say("Message including quotes exceeds 1 MiB; nothing sent. Draft retained.")
		return
	}
	if input.keepReply && chat && !a.keepReplyCapable() {
		a.say("Kept replies require a newer Core; unmark keep reply before sending. Draft retained.")
		return
	}
	// The action lane runs jobs in submission order. Bound outstanding
	// drafts separately from history, which can evict older entries.
	if chat {
		size := max(len(text), input.text.Len())
		for _, p := range a.composer.pending {
			size += p.size
		}
		if len(a.composer.pending) >= outgoingMaxItems || size > outgoingMaxBytes {
			a.say("Send queue full. Draft kept. Press Enter after a message finishes.")
			return
		}
	}
	ticket := a.beginOutgoing(input, text)
	a.input.text.Clear()
	a.input.keepReply, a.input.inlineQuotes = false, nil
	me := *a.view.me
	a.submit("", func(core *Core) func(a *boardApp) {
		completed := sendCompleted{ticket: ticket, what: "Message", to: name}
		if chat {
			config, err := LoadConfig(core)
			if err == nil {
				completed.outcome.accepted, err = sendChat(core, config, ticket.sender, ticket.agent, text, fallback, ticket.keepReply)
			}
			completed.outcome.err = err
		} else {
			completed.outcome.accepted, completed.outcome.err = sendTalk(core, squad, me, name, text)
		}
		return func(a *boardApp) { a.finishedSend(completed) }
	})
}

// beginOutgoing opens the send's entry in its session and holds its draft
// until Core answers; nil without a draft identity.
func (a *boardApp) beginOutgoing(input *boardInput, text string) *sendTicket {
	return a.beginOutgoingRun(input, text, nil)
}

// beginOutgoingRun is beginOutgoing for a Talk run's result when run is set.
func (a *boardApp) beginOutgoingRun(input *boardInput, text string, run *uint64) *sendTicket {
	if input.draftKey == nil {
		return nil
	}
	key := *input.draftKey
	var incoming *convReply
	if input.target != nil {
		if id, ok := Str(a.targetRow(*input.target).Get("id")); ok && id == key.recipient {
			if detail := a.conversationDetail(*input.target); detail != nil {
				incoming = detail.reply
			}
		}
	}
	state := &a.conversation
	state.sequence++
	ticket := sendTicket{sender: key.sender, agent: key.recipient, sequence: state.sequence, text: text,
		squad: input.squad, keepReply: input.keepReply, run: run}
	session := state.session(keyOf(&key.sender, key.recipient))
	var leadIn *convReply
	if len(session.outgoing) == 0 {
		session.update(incoming)
		session.beforeSend = session.reply
	} else {
		leadIn, session.tail = session.tail, nil
	}
	if run == nil {
		session.splitUpdates(workingBoundary{sequence: ticket.sequence}, nil)
	}
	session.outgoing = append(session.outgoing, &outgoingEntry{ticket: ticket, startedMS: nowMS(), leadIn: leadIn})
	session.trimOutgoing()
	// A command can finish after the reader has scrolled into history.
	if run == nil || session.follow {
		session.setFollow(true)
		session.change = changeCurrent
	}
	session.stale = true
	if run != nil {
		// Run cards own their result, not the composer's pending drafts.
		return &ticket
	}
	if a.composer.pending == nil {
		a.composer.pending = map[uint64]pendingDraft{}
	}
	a.composer.pending[ticket.sequence] = pendingDraft{
		key: key, size: max(len(text), input.text.Len()),
		draft: composerDraft{text: input.text.Clone(), inlineQuotes: cloneQuotes(input.inlineQuotes), keepReply: input.keepReply},
	}
	return &ticket
}

// finishDraft drops a sent draft, or restores a refused one into an
// empty input for the same recipient.
func (a *boardApp) finishDraft(sequence uint64, success bool) {
	pending, ok := a.composer.pending[sequence]
	if !ok {
		return
	}
	delete(a.composer.pending, sequence)
	if success {
		if held, kept := a.composer.drafts[pending.key]; kept && held.text.Equal(&pending.draft.text) && maps.Equal(held.inlineQuotes, pending.draft.inlineQuotes) && held.keepReply == pending.draft.keepReply {
			delete(a.composer.drafts, pending.key)
		}
		return
	}
	if input := a.input; input != nil && input.draftKey != nil && *input.draftKey == pending.key && input.text.IsEmpty() && !input.keepReply {
		input.text, input.inlineQuotes, input.keepReply = pending.draft.text.Clone(), cloneQuotes(pending.draft.inlineQuotes), pending.draft.keepReply
	}
	if a.composer.drafts == nil {
		a.composer.drafts = map[draftKey]composerDraft{}
	}
	if _, kept := a.composer.drafts[pending.key]; !kept {
		a.composer.drafts[pending.key] = pending.draft
	}
}

// finishedSend settles the send Core answered.
func (a *boardApp) finishedSend(completed sendCompleted) {
	if recipient, ok := strings.CutPrefix(completed.what, "Checklist update/"); ok {
		a.notes.askFinished(recipient, completed.outcome.accepted, completed.outcome.err)
		text := ""
		if completed.outcome.err != nil {
			text = completed.outcome.err.Message
		} else {
			text = completed.outcome.accepted.describe("Checklist update", completed.to)
		}
		a.notice = &boardNotice{text: text}
		return
	}
	if completed.ticket == nil {
		a.notice = &boardNotice{text: completed.notice(a.glyphs()), failed: completed.outcome.err != nil}
		return
	}
	ticket := *completed.ticket
	session := a.conversation.sessions[keyOf(&ticket.sender, ticket.agent)]
	var entry *outgoingEntry
	if session != nil {
		for _, each := range session.outgoing {
			if each.ticket.equal(ticket) && each.outcome == nil {
				entry = each
			}
		}
	}
	notice := completed.notice(a.glyphs())
	if ticket.run != nil {
		// Settle the run even when its row left the session, so its card and
		// the next run never wait on a send Core already answered.
		accepted := completed.outcome.accepted
		delivered := completed.outcome.err == nil && accepted != nil && accepted.disposition == dispositionSent && accepted.warning == ""
		a.standalone.resultSent(*ticket.run, notice, delivered)
		a.syncTalkRunCard()
	}
	if ticket.run == nil {
		a.finishDraft(ticket.sequence, completed.sendAccepted())
	}
	if entry == nil {
		return
	}
	a.notice = &boardNotice{text: notice}
	entry.feedback = sendProgress{kind: progressSent}.feedback(completed.to, nowMS())
	outcome := completed.outcome
	entry.outcome = &outcome
	session.resolveUpdateSplit(entry)
	session.observeCaptures()
	session.stale = true
	if a.rowDetails.sentStale {
		a.selected.requested = nil // the history that waited for this receipt
	}
}

// chatFallback says the last send became a request because the agent could
// not take a direct message. It never says "sent" for a request that has not
// reached the agent; a refused one has only its status line.
func (a *boardApp) chatFallback(key draftKey, name string) string {
	session := a.conversation.sessions[keyOf(&key.sender, key.recipient)]
	if session == nil || len(session.outgoing) == 0 {
		return ""
	}
	last := session.outgoing[len(session.outgoing)-1]
	if last.outcome == nil || last.outcome.accepted == nil || last.outcome.accepted.fallback == "" {
		return ""
	}
	if state := last.outcome.accepted.messageState; state != nil {
		switch state.state {
		case feedbackNotSent:
			return ""
		case feedbackWaiting:
			return "Queued as a request: " + singleLine(name) + " could not be reached."
		}
	}
	return "Sent as a request: " + singleLine(name) + " can't take a direct message right now."
}
