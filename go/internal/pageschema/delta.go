package colabschema

import (
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

// Delta is one change of a text, as the steps that walk through it once. What
// follows the last step stays. Lengths count Unicode scalar values.
type Delta []Step

// Step keeps, deletes or inserts. Exactly one field is set.
type Step struct {
	Keep   int    `json:"k,omitempty"`
	Delete int    `json:"d,omitempty"`
	Insert string `json:"i,omitempty"`
}

var ErrDelta = errors.New("the change does not fit the text")

func (d Delta) add(s Step) Delta {
	if s == (Step{}) {
		return d
	}
	if n := len(d); n > 0 {
		last := &d[n-1]
		switch {
		case s.Keep > 0 && last.Keep > 0:
			last.Keep += s.Keep
			return d
		case s.Delete > 0 && last.Delete > 0:
			last.Delete += s.Delete
			return d
		case s.Insert != "" && last.Insert != "":
			last.Insert += s.Insert
			return d
		}
	}
	return append(d, s)
}

// hunks is the change as replacements, or an error when it runs past the text.
func (d Delta) hunks(length int) ([]Hunk, error) {
	var out []Hunk
	at, open := 0, false
	for _, s := range d {
		if s.Keep < 0 || s.Delete < 0 || at+s.Keep+s.Delete > length {
			return nil, ErrDelta
		}
		if s.Keep > 0 {
			at += s.Keep
			open = false
			continue
		}
		if !open {
			out = append(out, Hunk{From: at, To: at})
			open = true
		}
		h := &out[len(out)-1]
		at += s.Delete
		h.To = at
		h.Text += s.Insert
	}
	return out, nil
}

// Over moves d, made beside other on the same text, to after other. left says
// whose insertion comes first where both insert at one place.
func (d Delta) Over(other Delta, left bool) Delta {
	out := Delta{} // not nil when nothing of d is left: it is still a change
	a, b := walk{steps: d}, walk{steps: other}
	for {
		x, more := a.peek()
		y, others := b.peek()
		if more && x.Insert != "" && (left || !others || y.Insert == "") {
			out = out.add(x)
			a.take(0)
			continue
		}
		if others && y.Insert != "" {
			out = out.add(Step{Keep: utf8.RuneCountInString(y.Insert)})
			b.take(0)
			continue
		}
		if !more {
			return out.trim()
		}
		n := x.Keep + x.Delete
		if others {
			n = min(n, y.Keep+y.Delete)
			b.take(n)
		}
		a.take(n)
		if others && y.Delete > 0 {
			continue // it is gone, whatever d did with it
		}
		if x.Delete > 0 {
			out = out.add(Step{Delete: n})
		} else {
			out = out.add(Step{Keep: n})
		}
	}
}

// trim drops a last step that only keeps, so that one change has one form.
func (d Delta) trim() Delta {
	for len(d) > 0 && d[len(d)-1].Delete == 0 && d[len(d)-1].Insert == "" {
		d = d[:len(d)-1]
	}
	return d
}

// cut is the change of the text up to a place, and of the rest. An insertion at
// the place belongs to the first part, unless it replaces what comes next.
func (d Delta) cut(at int) (head, tail Delta) {
	head, tail = Delta{}, Delta{}
	from := 0
	for i, s := range d {
		if s.Insert != "" {
			if from < at || from == at && (i+1 == len(d) || d[i+1].Delete == 0) {
				head = head.add(s)
			} else {
				tail = tail.add(s)
			}
			continue
		}
		n := s.Keep + s.Delete
		first := min(n, max(at-from, 0))
		if s.Delete > 0 {
			head, tail = head.add(Step{Delete: first}), tail.add(Step{Delete: n - first})
		} else {
			head, tail = head.add(Step{Keep: first}), tail.add(Step{Keep: n - first})
		}
		from += n
	}
	return head.trim(), tail.trim()
}

// growth is how much longer the change makes a text.
func (d Delta) growth() (n int) {
	for _, s := range d {
		n += utf8.RuneCountInString(s.Insert) - s.Delete
	}
	return n
}

type walk struct {
	steps Delta
	done  int // of the first step
}

func (w *walk) peek() (Step, bool) {
	if len(w.steps) == 0 {
		return Step{}, false
	}
	s := w.steps[0]
	if s.Keep > 0 {
		s.Keep -= w.done
	} else if s.Delete > 0 {
		s.Delete -= w.done
	}
	return s, true
}

// take passes n of the first step, or a whole insertion.
func (w *walk) take(n int) {
	s := w.steps[0]
	w.done += n
	if s.Insert != "" || w.done == s.Keep+s.Delete {
		w.steps, w.done = w.steps[1:], 0
	}
}

// Place moves a position over d. An insertion exactly there pushes it on when
// after is set.
func (d Delta) Place(at int, after bool) int {
	from, to := 0, 0
	for _, s := range d {
		switch {
		case s.Insert != "":
			if from < at || from == at && after {
				to += utf8.RuneCountInString(s.Insert)
			}
		case s.Keep > 0:
			if from+s.Keep > at {
				return to + at - min(from, at)
			}
			from += s.Keep
			to += s.Keep
		default:
			if from+s.Delete > at {
				from = at // inside what was deleted
				return to
			}
			from += s.Delete
		}
	}
	return to + max(at-from, 0)
}

// deltaBetween is the change that makes one text the other.
func deltaBetween(from, to string) Delta {
	var d Delta
	at := 0
	for _, h := range TextHunks(from, to) {
		d = d.add(Step{Keep: h.From - at}).add(Step{Delete: h.To - h.From}).add(Step{Insert: h.Text})
		at = h.To
	}
	return d
}

// blank is the same change with a space for every letter.
func (d Delta) blank() Delta {
	d = slices.Clone(d)
	for i, s := range d {
		d[i].Insert = strings.Repeat(" ", utf8.RuneCountInString(s.Insert))
	}
	return d
}
