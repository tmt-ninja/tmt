package ops

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Row tools own their draft separately from Talk. Reading or annotating a
// response never settles an open question.
type rowDialog struct {
	rowRecipient
	kind           string
	busy, settled  bool
	notice         string
	hits           tui.DialogHits
	offset         int
	reader         tui.Editor
	source         *messageKey
	selecting      bool
	note           boardInput
	status         *statusPreview
	state, reason  tui.Editor
	clear, replace bool
	focus          int
	result         statusOutcome
	fields         []int
	waiting        int
}

func (d *rowDialog) settledAction() bool {
	return d.settled || d.result.unknown || d.result.intent != nil && d.result.intent.accepted
}
func (d *rowDialog) closeOnly() bool {
	return d.settledAction() || d.kind == "update-status" && d.status == nil || d.kind == "view-reply" && d.reader.IsEmpty()
}

func (a *boardApp) rowRecipient(target OpsTarget, verb string, member bool) (rowRecipient, bool) {
	squad, ok := a.targetSquad(target)
	if !ok || a.viewerID() == nil || a.view.me == nil || !target.HasRoom && verb != "view-reply" {
		return rowRecipient{}, false
	}
	row := a.targetRow(target)
	if row == nil || row.Get("id") != target.Identity {
		return rowRecipient{}, false
	}
	r := rowRecipient{target: target, squad: squad, name: str(row, "name"), actor: *a.viewerID(), sender: *a.view.me}
	if verb == "annotate" {
		to := &target
		if !member {
			to = a.squadLead(target.Room)
			r.lead = true
		}
		if to == nil || a.targetRow(*to) == nil {
			return rowRecipient{}, false
		}
		r.to, r.recipient = str(a.targetRow(*to), "name"), to.Identity
		if r.to == "" {
			return rowRecipient{}, false
		}
	}
	return r, r.name != "" && r.actor != "" && r.sender != ""
}

func (a *boardApp) rowReply() *convReply {
	if target := a.messageTarget(); target != nil {
		if detail := a.conversationDetail(*target); detail != nil {
			return detail.reply
		}
	}
	return nil
}

func (a *boardApp) openRowDialog(action *Action) {
	target := a.messageTarget()
	if target == nil || a.loading {
		a.say("Select a visible member first.")
		return
	}
	literal, _ := firstLiteral(action)
	r, ok := a.rowRecipient(*target, action.Verb, literal == "member")
	if !ok {
		a.say("This action needs an observed sender, squad member and recipient.")
		return
	}
	d := &rowDialog{rowRecipient: r, kind: action.Verb}
	a.rowTool = d
	switch d.kind {
	case "update-status":
		waiting, _ := Arr(a.targetRow(*target).Get("waitingOnYou"))
		d.waiting = len(waiting)
		d.busy = true
		a.submit("", func(core *Core) func(*boardApp) {
			p, err := r.read(core)
			return func(a *boardApp) {
				if a.rowTool != d {
					return
				}
				d.hits = tui.DialogHits{}
				d.busy, d.status = false, p
				if err != nil {
					d.notice = err.Message
				}
			}
		})
	case "view-reply":
		reply := a.rowReply()
		if reply == nil || reply.key == nil {
			a.rowTool = nil
			a.say("No response is available for the selected agent yet.")
			return
		}
		key := *reply.key
		d.source = &key
		if reply.source {
			d.loadReply(reply.body)
			return
		}
		d.busy = true
		a.submit("", func(core *Core) func(*boardApp) {
			text, err := key.read(core)
			return func(a *boardApp) {
				if a.rowTool != d {
					return
				}
				d.busy = false
				if err != nil {
					d.notice = err.Message
					return
				}
				a.applyMessage(key, text, nil)
				d.loadReply(text)
			}
		})
	}
}

func (d *rowDialog) loadReply(text string) {
	d.reader = tui.NewEditor(text)
	d.reader.Key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyHome}, Modifiers: tui.KeyModControl}, 80, messageLimit)
}

func (a *boardApp) currentRowDialog(d *rowDialog) bool {
	target := a.messageTarget()
	if a.loading || target == nil || *target != d.target {
		return false
	}
	r, ok := a.rowRecipient(*target, d.kind, !d.lead)
	return ok && r == d.rowRecipient
}

func (a *boardApp) attachRowReply(d *rowDialog) {
	reply := a.rowReply()
	if !a.currentRowDialog(d) || reply == nil || reply.key == nil || !reply.key.sameSource(*d.source) || !reply.source || reply.body != d.reader.String() {
		d.notice = "The response changed. Reopen before quoting."
		return
	}
	span := d.reader.Selection()
	if !d.selecting {
		span = tui.ByteRange{End: d.reader.Len()}
	}
	if span.IsEmpty() {
		d.notice = "Select text with Shift and the arrow keys."
		return
	}
	source := quoteSource{exact: true, key: *d.source, start: span.Start, end: span.End}
	text := d.reader.String()[span.Start:span.End]
	if !d.target.HasRoom {
		a.composeTalk(d.target, d.name, "")
		if !a.input.insertQuote(text, d.name, source) {
			d.notice = "Quote exceeds the draft limit."
			return
		}
		a.rememberDraft()
		a.rowTool = nil
		return
	}
	r, ok := a.rowRecipient(d.target, "annotate", false)
	if !ok {
		d.notice = "No observed lead is available for this note."
		return
	}
	if !d.note.insertQuote(text, d.name, source) {
		d.notice = "Quote exceeds the draft limit."
		return
	}
	d.rowRecipient, d.kind, d.notice, d.offset, d.selecting = r, "annotate", "", 0, false
	d.hits = tui.DialogHits{}
}

func (a *boardApp) sendRowNote(d *rowDialog) {
	if !a.currentRowDialog(d) {
		d.notice = "Target changed. Nothing sent. Draft retained."
		return
	}
	if strings.TrimSpace(d.note.text.String()) == "" {
		d.notice = "Write a note before sending."
		return
	}
	if !a.quotesCurrent(d.target, &d.note) {
		d.notice = "The response source changed. Nothing sent. Draft retained."
		return
	}
	starts := false
	for _, fold := range d.note.text.Folds() {
		if fold.Source.Start == 0 && d.note.inlineQuotes[fold.ID].exact {
			starts = true
		}
	}
	r := d.rowRecipient
	body := inlineBody(&r.squad, &r.name, a.sentBody(&d.note), starts)
	if len(body) > messageLimit {
		d.notice = "Note exceeds 1 MiB. Draft retained."
		return
	}
	d.busy = true
	a.submit("", func(core *Core) func(*boardApp) {
		_, err := r.read(core)
		var sent *accepted
		attempted := err == nil
		if attempted {
			sent, err = sendTalk(core, r.squad, r.sender, r.to, body)
		}
		return func(a *boardApp) {
			if a.rowTool != d {
				return
			}
			d.busy = false
			if err != nil {
				d.notice = err.Message
				d.settled = attempted && (err.Request != "" || err.Code == "SQUAD_CORE_UNAVAILABLE" || err.Code == "API_UNAVAILABLE" || err.Code == "STORAGE_UNAVAILABLE")
				return
			}
			a.rowTool = nil
			a.say(sent.describe("Note on "+r.name, r.to))
		}
	})
}

func (a *boardApp) applyRowStatus(d *rowDialog) {
	if !a.currentRowDialog(d) {
		d.notice = "Target changed. Reopen the action."
		return
	}
	if d.status == nil || d.result.unknown || d.busy {
		return
	}
	edit := statusEdit{d.rowRecipient, *d.status, d.clear, d.replace, d.state.String(), d.reason.String()}
	intent := d.result.intent
	if intent != nil && intent.accepted {
		return
	}
	d.busy = true
	a.submit("", func(core *Core) func(*boardApp) {
		var result statusOutcome
		if intent != nil {
			result = edit.retry(core, *intent)
		} else {
			result = edit.apply(core)
		}
		return func(a *boardApp) {
			if a.rowTool != d {
				return
			}
			d.hits = tui.DialogHits{}
			d.busy, d.result, d.notice = false, result, result.message
			if result.intent != nil {
				d.focus = 3
			}
			if result.conflict {
				d.status, d.focus, d.clear, d.replace, d.offset = result.refreshed, 0, false, false, 0
			}
			if result.intent != nil || result.unknown {
				a.refreshWanted = true
			}
		}
	})
}
