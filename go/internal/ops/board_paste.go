package ops

import (
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// A paste goes where keys go (app.rs paste): the shown overlay's focused
// field, else the open input. Terminal, search and composer pastes join
// with their surfaces.

func (a *boardApp) paste(text string) {
	if a.reminderFormFocused() {
		a.reminderEvent(tui.Event{Kind: tui.EventPaste, Paste: text})
		return
	}
	if m := a.menu; m != nil && m.find != nil {
		if !hasControl(text, "") && m.find.editor.Insert(sanitize(text), 128) {
			m.filterRows()
		}
		return
	}
	if a.settings != nil && a.menu == nil {
		a.settings.paste(text)
		return
	}
	if a.keptBrowserActive() {
		if f := a.kept.filter; f != nil && f.editing && !hasControl(text, "") && f.editor.Insert(sanitize(text), 128) {
			a.kept.matchExcerpts()
		}
		return
	}
	if a.palette != nil {
		a.palettePaste(text)
		return
	}
	if a.kept.picker != nil {
		return
	}
	// A paste closes the paste preview and the painted chips.
	a.composer.pastePreview, a.composer.pasteHits = nil, nil
	switch {
	case a.rowTool != nil:
		a.rowDialogEvent(tui.Event{Kind: tui.EventPaste, Paste: text})
	case a.namePrompt != nil:
		a.nameEvent(tui.Event{Kind: tui.EventPaste, Paste: text})
	case a.isFramed() || a.typingSelectedTerminal():
		if _, dialog := a.frameDialog(); !dialog && a.terminal.menu == nil {
			a.sendTerminalBytes(tui.TerminalPasteBytes(text, a.terminal.modes()))
		}
	case a.confirm == nil && a.standalone.shown && a.standalone.page != nil:
		a.standaloneEvent(tui.Event{Kind: tui.EventPaste, Paste: text})
	case a.confirm == nil && (a.cronPaste(text) || a.digestPaste(text)):
	case a.confirm == nil && a.planFormShown():
		a.activityPlanEvent(tui.Event{Kind: tui.EventPaste, Paste: text})
	case a.confirm == nil && a.roomChecklistShown():
		a.roomChecklistEvent(tui.Event{Kind: tui.EventPaste, Paste: text})
	case a.confirm == nil && a.notesOverlay != nil:
		// The checklist sheet owns a paste as it owns keys (#7444); the
		// Checklist page takes none.
		if a.notesModal() {
			a.notesEvent(tui.Event{Kind: tui.EventPaste, Paste: text})
		}
	case a.confirm == nil && a.providerAnswer.shown():
		a.providerAnswerEvent(tui.Event{Kind: tui.EventPaste, Paste: text})
	case a.newMember != nil && a.newMember.shown:
		a.newMemberPaste(text)
	case a.switchTool != nil && a.switchTool.shown:
		c := a.switchTool
		if c.stage == switchForm && c.focus < 2 && !hasControl(text, "") {
			c.fields[c.focus].Insert(text, 1024)
			if c.focus == 0 {
				c.fields[1] = tui.NewEditor("")
			}
		}
	case a.recovery != nil && a.recovery.active:
		a.recoveryEvent(tui.Event{Kind: tui.EventPaste, Paste: text})
	case a.idleEditor != nil && a.idleEditor.shown:
		a.idleAlertEvent(tui.Event{Kind: tui.EventPaste, Paste: text})
	case a.modalOpen():
	case a.searching && a.input == nil:
		a.searchPaste(text)
	// A dropped file goes to the selected conversation's composer whatever
	// has focus, opening it with its draft (app.rs paste drop_files, #7781).
	case a.input == nil && a.dropFiles(text):
	case a.input != nil && a.input.compose == composeTalk:
		a.talkPaste(text)
	case a.input != nil:
		if !a.input.text.Insert(text, inputLimit) {
			a.say("Paste exceeds " + strconv.Itoa(inputLimit) + " bytes; draft unchanged.")
		}
	}
}

func (a *boardApp) newMemberPaste(text string) {
	c := a.newMember
	if hasControl(text, "") {
		return
	}
	if e := c.edit; e != nil {
		switch {
		case c.list != nil:
			c.list.filter.Insert(text, 1024)
			c.list.row = 0
		case c.stage == memberStageForm && e.dialog.Focus.Kind == tui.FocusField:
			fields := e.fields(&c.draft, c.loaded)
			if index := e.dialog.Focus.Index; index < len(fields) {
				switch field := fields[index]; {
				case field.kind == "member" && field.slot == slotName:
					c.draft.fields[slotName].Insert(text, 1024)
				case field.kind == "after":
					e.after.Insert(text, 64)
				}
			}
		}
		return
	}
	switch {
	case c.stage == memberStageTemplate && c.focus == 0:
		c.template.Insert(text, 16384)
	case c.list != nil:
		c.list.filter.Insert(text, 1024)
		c.list.row = 0
	case c.stage == memberStageForm && c.at.kind == "slot" && c.at.slot.typed():
		c.draft.fields[c.at.slot].Insert(text, 1024)
	}
}
