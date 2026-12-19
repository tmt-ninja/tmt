// Package proof is the throwaway proof of one owner per page (#8101): ordered
// changes with revisions instead of Yjs. It is not for main.
package proof

import (
	"errors"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// Delta is one change of a text, as the steps that walk through it once.
// Lengths count Unicode scalar values.
type Delta []Step

// Step keeps, deletes or inserts. Exactly one field is set.
type Step struct {
	Keep   int    `json:"k,omitempty"`
	Delete int    `json:"d,omitempty"`
	Insert string `json:"i,omitempty"`
}

var errDelta = errors.New("the change does not fit the text")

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
func (d Delta) hunks(length int) ([]colabschema.Hunk, error) {
	var out []colabschema.Hunk
	at, open := 0, false
	for _, s := range d {
		if s.Keep < 0 || s.Delete < 0 || at+s.Keep+s.Delete > length {
			return nil, errDelta
		}
		if s.Keep > 0 {
			at += s.Keep
			open = false
			continue
		}
		if !open {
			out = append(out, colabschema.Hunk{From: at, To: at})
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
	var out Delta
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
			return out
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

// Format sets or clears one mark on a range.
type Format struct {
	From  int    `json:"from"`
	To    int    `json:"to"`
	Mark  string `json:"mark"`
	Value any    `json:"value"`
}

func (f Format) over(d Delta) Format {
	f.From, f.To = d.Place(f.From, true), d.Place(f.To, false)
	return f
}
