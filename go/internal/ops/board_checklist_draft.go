package ops

import (
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The unsent form of one conversation's checklist: a new note, or an edit
// of one item (board/conversation_checklist/draft.rs). It belongs to the
// conversation, not to the overlay, so closing the overlay keeps it.

// notesAim is what a form writes: a new item, or the item and revision an
// edit was started at; a conflict re-aims it.
type notesAim struct {
	edit     bool
	item     ChecklistID
	revision uint64
}

type notesDraft struct {
	seed *notesSeed
	aim  notesAim
	// fields are the note's words, then its link.
	fields [2]tui.Editor
	focus  int
	// reopened is shown again with text kept from before: a Discard line
	// follows the fields.
	reopened bool
	original [2]string
	isSent   bool
}

// notesContent is what a form means once sent.
type notesContent struct {
	title     string
	reference *string
}

// noteKind is an explicit kind for the Add to checklist entry points;
// ordinary forms infer it.
type noteKind uint8

const (
	noteTodo noteKind = iota
	noteLink
)

// notesSeed is an Add to checklist entry point's form.
type notesSeed struct {
	key       checklistKey
	actor     *string
	kind      noteKind
	title     string
	reference string
	source    noteSource
}

func notesEditor(text string) tui.Editor {
	editor := tui.Editor{}
	editor.Insert(text, searchMaxBytes)
	return editor
}

func isWebAddress(text string) bool {
	return (strings.HasPrefix(text, "https://") || strings.HasPrefix(text, "http://")) && strings.IndexFunc(text, unicode.IsSpace) < 0
}

func newNotesDraft(aim notesAim, title, reference string) *notesDraft {
	return &notesDraft{aim: aim, fields: [2]tui.Editor{notesEditor(title), notesEditor(reference)}, original: [2]string{title, reference}}
}

func addNotesDraft() *notesDraft { return newNotesDraft(notesAim{}, "", "") }

func editNotesDraft(item ChecklistID, revision uint64, title string, reference *string) *notesDraft {
	link := ""
	if reference != nil {
		link = *reference
	}
	return newNotesDraft(notesAim{edit: true, item: item, revision: revision}, title, link)
}

func seededNotesDraft(seed notesSeed) *notesDraft {
	draft := newNotesDraft(notesAim{}, seed.title, seed.reference)
	draft.seed = &seed
	draft.focus = 1 // Title follows the kind selector.
	return draft
}

func (d *notesDraft) text(field int) string { return d.fields[field].String() }

func (d *notesDraft) differsFromOriginal(title string, reference *string) bool {
	link := ""
	if reference != nil {
		link = *reference
	}
	return d.original[0] != title || d.original[1] != link
}

// untouched is nothing worth keeping: an empty new note, or an edit that
// changed nothing.
func (d *notesDraft) untouched() bool {
	if d.aim.edit {
		return d.text(0) == d.original[0] && d.text(1) == d.original[1]
	}
	return d.text(0) == "" && d.text(1) == ""
}

func (d *notesDraft) sent() bool { return d.isSent }
func (d *notesDraft) send()      { d.isSent = true }

// rejected keeps the words after Core refused the write, aimed at the item
// as it now stands.
func (d *notesDraft) rejected(preview *ChecklistPreview) {
	d.isSent = false
	if !d.aim.edit || preview == nil {
		return
	}
	for _, view := range preview.Current.Items {
		if view.Item.ID == d.aim.item {
			d.aim.revision = view.Item.Revision
			return
		}
	}
}

// content: a link typed in the second field makes a link titled by the
// note (by the link when the note is empty); a lone web address makes a
// link too; any other words make a todo.
func (d *notesDraft) content() (notesContent, string) {
	note, link := strings.TrimSpace(d.text(0)), strings.TrimSpace(d.text(1))
	if note == "" && link == "" {
		return notesContent{}, "Type a note or a link first."
	}
	titled := note
	if titled == "" {
		titled = link
	}
	if d.seed != nil {
		switch {
		case d.seed.kind == noteTodo && note == "":
			return notesContent{}, "Type a title first."
		case d.seed.kind == noteTodo:
			return notesContent{title: note}, ""
		case link == "":
			return notesContent{}, "Type a link first."
		}
		return notesContent{titled, &link}, ""
	}
	switch {
	case link != "":
		return notesContent{titled, &link}, ""
	case isWebAddress(note):
		return notesContent{note, &note}, ""
	}
	return notesContent{title: note}, ""
}

// field is the focused text field, if any.
func (d *notesDraft) field() (int, bool) {
	field := d.focus
	if d.seed != nil {
		field--
	}
	return field, field >= 0 && field < 2
}

// stops are the form's stops for ↑↓: Kind on a seeded form, Title, Link,
// then Discard when reopened.
func (d *notesDraft) stops() int {
	stops := 2
	if d.seed != nil {
		stops++
	}
	if d.reopened {
		stops++
	}
	return stops
}

func (d *notesDraft) onDiscard() bool { return d.reopened && d.focus+1 == d.stops() }

// pasteField pastes onto one line: control characters become spaces; an
// edit past the field's bound changes nothing (search_field.rs paste).
func pasteField(field *tui.Editor, text string) bool {
	text = strings.Map(func(c rune) rune {
		if isControl(c) {
			return ' '
		}
		return c
	}, sanitize(text))
	return field.Insert(text, searchMaxBytes)
}
