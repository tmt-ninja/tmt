package ops

import (
	"cmp"
	"slices"
)

// What an agent writes between its steps stands in the chat where it was
// written: after what was said before it and above what came later (#9489).
// Core gives the time of each note. A Core before that gives none: such a note
// stands above the answer of its turn, and until then at the end.

// notesOf sets out the notes that the chat shows, in the order of their times.
func (s *convSession) notesOf(p *convPaint) {
	if s.working == nil || !s.working.available {
		return
	}
	defer p.foldNotes()
	for index, note := range s.working.items {
		switch {
		case s.leavesOutNote(p.turns, note) || s.passed(p, index):
		case note.atMS == 0:
			p.untimed = append(p.untimed, note)
		default:
			p.notes = append(p.notes, note)
		}
	}
	slices.SortStableFunc(p.notes, func(a, b workingItem) int { return cmp.Compare(a.atMS, b.atMS) })
}

// foldNotes folds the oldest notes of each turn, wherever a message parts them:
// the latest of a turn stay. A turn is what lies between two answers, or the
// batch when Core gives no time.
func (p *convPaint) foldNotes() {
	later := map[string]int{}
	p.folded = map[string]bool{}
	fold := func(turn string, note workingItem) {
		if later[turn]++; later[turn] > workingNotesShown {
			p.folded[note.id] = true
		}
	}
	for _, note := range slices.Backward(p.notes) {
		ended := 0
		for _, at := range p.ends {
			if at <= note.atMS {
				ended++
			}
		}
		fold(itoa(ended), note)
	}
	for _, note := range slices.Backward(p.untimed) {
		batch := ""
		if note.batch != nil {
			batch = *note.batch
		}
		fold("batch "+batch, note)
	}
}

// noteBetween: a note was written between two messages of one turn.
func (s *convSession) noteBetween(p *convPaint, before, after timelineEntry) bool {
	from, to := s.inputTime(before.input), s.inputTime(after.input)
	return from != nil && to != nil && slices.ContainsFunc(p.notes, func(note workingItem) bool { return *from <= note.atMS && note.atMS < *to })
}

// notesThrough paints the notes that were written before a moment.
func (s *convSession) notesThrough(p *convPaint, moment uint64) {
	count := 0
	for count < len(p.notes) && p.notes[count].atMS < moment {
		count++
	}
	if count > 0 {
		notes := p.notes[:count]
		p.notes = p.notes[count:]
		s.paintNotes(p, notes, false)
	}
}

// untimedNotes paints the notes without a time that Core tied to this turn.
func (s *convSession) untimedNotes(p *convPaint, batch *string) {
	var notes, rest []workingItem
	for _, note := range p.untimed {
		if sameOptional(note.batch, batch) {
			notes = append(notes, note)
		} else {
			rest = append(rest, note)
		}
	}
	if p.untimed = rest; len(notes) > 0 {
		s.paintNotes(p, notes, false)
	}
}

// liveNotes paints what is left, below everything that was said.
func (s *convSession) liveNotes(p *convPaint) {
	notes := append(p.untimed, p.notes...)
	p.untimed, p.notes = nil, nil
	for _, note := range notes {
		p.liveNotes = append(p.liveNotes, note.id)
	}
	s.paintNotes(p, notes, true)
}
