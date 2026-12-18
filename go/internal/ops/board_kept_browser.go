package ops

import (
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Search the excerpts returned with the current list. Typing and stepping
// through matches never schedule a read.
type keptFilter struct {
	editor  tui.Editor
	editing bool
	matches []keptSummary
}

func (s *keptState) visibleItems() []keptSummary {
	if s.filter != nil {
		return s.filter.matches
	}
	return s.items
}
func (s *keptState) matchExcerpts() {
	f := s.filter
	if f == nil {
		return
	}
	if len(s.items) == 0 {
		s.filter = nil
		s.full = false
		return
	}
	q := strings.TrimSpace(f.editor.String())
	f.matches = f.matches[:0]
	found := false
	for _, it := range s.items {
		if q == "" || matchesQuery(singleLine(it.excerpt), q) {
			if s.selectedKey != nil && it.key == *s.selectedKey {
				found = true
			}
			f.matches = append(f.matches, it)
		}
	}
	if found {
		return
	}
	s.selectedKey = nil
	if len(f.matches) > 0 {
		s.selectedKey = ptr(f.matches[0].key)
	}
	s.cancelReading()
}
func (s *keptState) startFilter() {
	s.cancelReading()
	s.unpinFocused = false
	if s.filter == nil {
		s.filter = &keptFilter{}
	}
	s.filter.editing = true
	s.matchExcerpts()
}
func (a *boardApp) readKeptItem() {
	s := &a.kept
	if it := s.selectedItem(); it != nil {
		s.jump = nil
		s.full, s.unpinFocused = true, false
		if s.filter != nil {
			s.filter.editing = false
		}
		a.keptShow(it.member, it.key)
	}
}
func (a *boardApp) keptBrowserActive() bool {
	s := &a.kept
	return s.focused && (s.full || s.filter != nil && s.filter.editing) && a.input == nil && a.tab == TabAgents && a.rightTab == RightTalk && a.focused() == PaneReplies && !a.conversation.screenMode && !a.modalOpen() && !a.searching
}
func (a *boardApp) keptBrowserKey(key tui.KeyEvent) bool {
	if !a.keptBrowserActive() {
		return false
	}
	s := &a.kept
	if s.full {
		p := &s.preview
		if key.Modifiers != 0 {
			return true
		}
		switch key.Code.Kind {
		case tui.KeyEsc, tui.KeyLeft:
			s.cancelReading()
		case tui.KeyUp:
			p.scroll(-1)
		case tui.KeyDown:
			p.scroll(1)
		case tui.KeyPageUp:
			p.scroll(-max(1, p.page-1))
		case tui.KeyPageDown:
			p.scroll(max(1, p.page-1))
		case tui.KeyHome:
			p.offset = 0
		case tui.KeyEnd:
			p.offset = p.limit
		case tui.KeyEnter:
			if it := s.selectedItem(); it != nil {
				s.cancelReading()
				a.jumpToKept(*it)
			}
		case tui.KeyChar:
			switch key.Code {
			case tui.CharKey('r'), tui.CharKey('q'), tui.CharKey(' '):
				s.cancelReading()
			case tui.CharKey('/'):
				s.startFilter()
			case tui.CharKey('j'):
				p.scroll(1)
			case tui.CharKey('k'):
				p.scroll(-1)
			case tui.CharKey('y'):
				if d := s.reader; d != nil && s.expandedKey != nil && *s.expandedKey == d.key && s.owns(d.member) {
					a.copyJob(d.text, copySelection)
				}
			}
		}
		return true
	}
	f := s.filter
	switch key.Code.Kind {
	case tui.KeyEsc:
		s.filter = nil
		s.reconcileSelection()
	case tui.KeyEnter:
		if item := s.selectedItem(); item != nil {
			f.editing = false
			if f.editor.String() == "" {
				s.filter = nil
			}
			a.jumpToKept(*item)
		}
	case tui.KeyUp, tui.KeyDown:
		if key.Code.Kind == tui.KeyUp {
			s.moveSelection(-1)
		} else {
			s.moveSelection(1)
		}
	default:
		before := f.editor.String()
		f.editor.Key(key, 0xffff, 128)
		if before != f.editor.String() {
			s.matchExcerpts()
		}
	}
	return true
}

// Cache confirmed copies for one member only. Never reuse text after
// its summary disappears or changes.
type keptCopy struct {
	summary keptSummary
	body    *keptDetail
}

func (s *keptState) rememberCopy(detail *keptDetail) {
	it := s.selectedItem()
	if it == nil || it.key != detail.key || it.member != detail.member {
		return
	}
	s.readerSummary = *it
	if len(detail.text) > 128<<10 {
		return
	}
	s.copies = slices.DeleteFunc(s.copies, func(c keptCopy) bool { return c.summary.key == it.key })
	if len(s.copies) >= 4 {
		s.copies = slices.Delete(s.copies, 0, 1)
	}
	s.copies = append(s.copies, keptCopy{*it, detail})
}
func (s *keptState) refreshBrowser() {
	if s.reader != nil && s.readerSummary.key != "" && !slices.Contains(s.items, s.readerSummary) {
		if s.expandedKey != nil && *s.expandedKey == s.reader.key {
			s.expandedKey = nil
		}
		s.reader, s.preview = nil, keptPreview{}
	}
	if s.full && s.opening == nil && s.expandedKey == nil {
		s.full = false
	}
	s.copies = slices.DeleteFunc(s.copies, func(c keptCopy) bool {
		if slices.Contains(s.items, c.summary) {
			return false
		}
		return true
	})
	s.matchExcerpts()
}
