package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Talk composer's input (app.rs compose, compose_row, input_key for
// Compose::Talk; composer.rs drafts): a message to the selected agent,
// edited in the conversation's band and kept per sender and recipient.

// composerDraft is a kept, unsent message (composer.rs Draft).
type composerDraft struct {
	text         tui.Editor
	inlineQuotes map[uint64]quoteSource
	keepReply    bool
}

type composerState struct {
	drafts map[draftKey]composerDraft
	// pending is each send's draft by its sequence, kept until Core answers.
	pending map[uint64]pendingDraft
	// pasteHits are the paste chips painted this frame; pastePreview the
	// open popup over one.
	pasteHits    []pasteHit
	pastePreview *pastePreview
	// files is what is known of this session's dropped files.
	files fileTable
}

type pendingDraft struct {
	key   draftKey
	draft composerDraft
	size  int // charge the larger of the draft and the expanded message
}

// targetSquad is the member's squad name, "" in Common pool (app/workspace.rs).
func (a *boardApp) targetSquad(target OpsTarget) (string, bool) {
	if target.Kind != TargetMember {
		return "", false
	}
	if !target.HasRoom {
		return "", true
	}
	snapshot := a.snapshot()
	if snapshot == nil {
		return "", false
	}
	for _, squad := range snapshot.Roster.Squads {
		if squad.RoomID == target.Room {
			return squad.Name, true
		}
	}
	return "", false
}

// unknownSender is what to tell a user whose board has no sender.
func (a *boardApp) unknownSender() string {
	return "Who is sending? Record yourself with tmt ops squad me <name>, or open the board from your named pane."
}

// composeMessage is Talk or Reply on the selected agent (app.rs compose).
func (a *boardApp) composeMessage() {
	target := a.messageTarget()
	snapshot := a.snapshot()
	if target == nil || snapshot == nil || snapshot.Rows[*target] == nil {
		a.say("This row has no stable member target.")
		return
	}
	row := snapshot.Rows[*target]
	name, ok := Str(row.Get("name"))
	if !ok {
		a.say("This row has no stable member target.")
		return
	}
	// A plain program has no chat (#5769).
	if _, plain := Str(row.Get("plainProgram")); plain {
		if a.jumpToTerminal(row) {
			return
		}
		a.say(name + " runs a plain program, not an AI agent; it has no chat. Use z to reach its terminal.")
		return
	}
	if a.view.me == nil {
		a.say(a.unknownSender())
		return
	}
	squad, ok := a.targetSquad(*target)
	if !ok {
		a.say("The retained membership is unavailable.")
		return
	}
	a.composeTalk(*target, name, squad)
}

// composeTalk opens the composer for target, named name, in squad, with
// its kept draft (compose_row, ask, attach_row).
func (a *boardApp) composeTalk(target OpsTarget, name, squad string) {
	a.rememberDraft()
	var key *draftKey
	row := a.snapshot().Rows[target]
	if id, ok := Str(row.Get("id")); ok && a.view.meID != nil {
		key = &draftKey{sender: *a.view.meID, recipient: id}
	}
	a.input = &boardInput{compose: composeTalk, to: name, squad: squad, target: &target, draftKey: key}
	a.restoreDraft()
	// The validated message path reveals and focuses its conversation.
	if message := a.messageTarget(); message != nil && *message == target {
		a.focus = 1
	}
}

// composerFocused: the Talk input owns the keys in the composer band.
func (a *boardApp) composerFocused() bool {
	projection := a.composerProjection()
	return projection != nil && projection.focused
}

// Set aside only a message we can restore under its original identities.
// Workspace fields belong to their owning form.
func (a *boardApp) setAsideTalk() bool {
	if a.input == nil {
		return true
	}
	if !a.messageField() || a.input.draftKey == nil {
		return false
	}
	a.rememberDraft()
	a.input = nil
	a.updateMentions()
	a.focus = 0
	return true
}

// rememberDraft keeps the open message under its key; an empty one is dropped.
func (a *boardApp) rememberDraft() {
	a.composer.pastePreview = nil
	input := a.input
	if input != nil {
		input.retainQuoteSources()
	}
	if input == nil || input.draftKey == nil {
		return
	}
	if input.text.IsEmpty() && !input.keepReply {
		delete(a.composer.drafts, *input.draftKey)
		return
	}
	if a.composer.drafts == nil {
		a.composer.drafts = map[draftKey]composerDraft{}
	}
	a.composer.drafts[*input.draftKey] = composerDraft{text: input.text.Clone(), inlineQuotes: cloneQuotes(input.inlineQuotes), keepReply: input.keepReply}
}

// restoreDraft fills an empty input from its kept draft.
func (a *boardApp) restoreDraft() {
	input := a.input
	if input == nil || input.draftKey == nil || !input.text.IsEmpty() || input.keepReply {
		return
	}
	if draft, ok := a.composer.drafts[*input.draftKey]; ok {
		input.text, input.inlineQuotes, input.keepReply = draft.text.Clone(), cloneQuotes(draft.inlineQuotes), draft.keepReply
	}
}

// talkKey is input_key for the open message (app.rs).
func (a *boardApp) talkKey(key tui.KeyEvent) {
	input := a.input
	// Enhanced reporting tells a held Enter from a new press: a repeat never sends.
	if key.Code.Kind == tui.KeyEnter && key.Modifiers == 0 && key.Kind != tui.KeyPress && input.draftKey != nil {
		return
	}
	a.updateMentions()
	if a.skillKey(key) || a.mentionKey(key) {
		return
	}
	defer a.updateMentions()
	if key.Code.Kind == tui.KeyEsc || key.Code.Kind == tui.KeyEnter {
		a.rememberDraft()
	}
	control := key.Modifiers.Contains(tui.KeyModControl)
	switch {
	case key.Code.Kind == tui.KeyEsc:
		conversation := input.draftKey
		a.input = nil
		if conversation != nil {
			a.focus = 0
			// Closing after a send leaves its feedback in the transcript.
			if session := a.conversation.sessions[keyOf(&conversation.sender, conversation.recipient)]; session != nil && len(session.outgoing) > 0 {
				a.notice = nil
				return
			}
		}
		a.say("Nothing sent.")
		return
	case key.Code.Kind == tui.KeyTab:
		return
	case (key.Code.Kind == tui.KeyPageUp || key.Code.Kind == tui.KeyPageDown) && input.draftKey != nil:
		a.pageChat(key.Code.Kind == tui.KeyPageUp)
		return
	case key.Code.Kind == tui.KeyEnter && (key.Modifiers.Contains(tui.KeyModShift) || key.Modifiers.Contains(tui.KeyModAlt)),
		control && key.Code.Kind == tui.KeyChar && (key.Code.Char == 'j' || key.Code.Char == 'n'):
		input.text.Insert("\n", messageLimit)
		return
	case key.Code.Kind == tui.KeyEnter:
		a.submitTalk()
		return
	case control && key.Code.Kind == tui.KeyChar && key.Code.Char == 'p':
		if input.draftKey != nil {
			a.previewPasteAtCursor()
			return
		}
		// A chosen mention stays text; only pasted and quoted ranges fold.
		cursor := input.text.Cursor()
		for _, fold := range input.text.Folds() {
			if _, mention := mentioned(fold); mention && (fold.Source.Start <= cursor && cursor < fold.Source.End || fold.Source.End == cursor) {
				return
			}
		}
		input.text.ToggleFold()
		return
	}
	width := uint16(80)
	if a.inputViewport != nil {
		width = a.inputViewport.Width
	}
	input.text.Key(key, width, messageLimit)
}
