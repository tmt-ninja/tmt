package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// newMessages is the messages painted now that were not painted when the
// reader left the bottom.
func newMessages(session *convSession) int {
	if session.seen == nil || session.rendered == nil {
		return 0
	}
	return session.rendered.newCount
}

// paintJumpOver paints the button over the finished frame.
func (a *boardApp) paintJumpOver(buffer *tui.Buffer) {
	a.conversation.jumpHit = nil
	// Never over a menu or dialog, nor for a reader this frame did not paint.
	if a.modalOpen() || a.menu != nil || !a.scrollVisible(PaneReplies) || a.conversation.responseArea == nil || a.conversation.active == nil {
		return
	}
	body := *a.conversation.responseArea
	session := a.conversation.sessions[*a.conversation.active]
	if session == nil || session.rendered == nil {
		return
	}
	content := len(session.rendered.mapped.lines)
	if a.scrollOffset(PaneReplies)+scrollViewport(body, content) < content {
		a.conversation.jumpHit = paintJump(buffer, newMessages(session), body, a.look)
	}
	a.paintTalkTrack(buffer, session, body)
}

// Share only the overflow indicator. Even in a very short reader the
// action must never cover a line, selection, link, or message control.
func paintJump(buffer *tui.Buffer, count int, body tui.Rect, look Look) *tui.Rect {
	if body.Height < 2 {
		return nil
	}
	label := "Jump to latest"
	if count > 0 {
		label += " · " + itoa(count) + " new"
	}
	if clistyle.DisplayWidth(label)+20 > int(body.Width) {
		label = "Latest"
		if count > 0 {
			label += " +" + itoa(count)
		}
	}
	label = " ↓ " + label + " "
	width := clistyle.DisplayWidth(label)
	if width > int(body.Width) {
		return nil
	}
	area := tui.NewRect(body.Right()-uint16(width), body.Bottom()-1, uint16(width), 1)
	style := look.role(clistyle.RoleAccent).Patch(look.wash(clistyle.RoleAccent, 18)).WithModifier(tui.ModifierBold)
	if count > 0 || !style.HasBg {
		style = roleChip("", clistyle.RoleAccent, look).Style.WithModifier(tui.ModifierBold)
	}
	overlayLines(buffer, area, []tui.Line{tui.StyledLine(label, style)})
	return &area
}

// A seek track for the locally loaded rows. Only the spare cells of the
// overflow row are used. Markers are looked up by key, not by scanning the
// transcript at every scroll position.
type talkTrack struct {
	area  tui.Rect
	key   sessionKey
	page  *renderedTranscript
	limit int
}

func (a *boardApp) paintTalkTrack(buffer *tui.Buffer, s *convSession, area tui.Rect) {
	r := s.rendered
	n := len(r.mapped.lines)
	view := scrollViewport(area, n)
	if view >= n || area.Height < 2 || area.Width < 36 || a.conversation.screenMode || a.kept.picker != nil {
		return
	}
	y := area.Bottom() - 1
	right := area.Right()
	if hit := a.conversation.jumpHit; hit != nil {
		right = hit.X
	}
	// Preserve the complete indicator, including any remapped key label.
	x := right
	for x > area.X && buffer.At(x-1, y).Symbol == " " {
		x--
	}
	offset := a.scrollOffset(PaneReplies)
	pct := itoa((offset+view)*100/n) + "%"
	w := min(38, int(right-x)-len(pct)-5)
	if w < 10 {
		return
	}
	start := right - uint16(w+len(pct)+2)
	bar := tui.NewRect(start, y, uint16(w), 1)
	a.conversation.track = &talkTrack{bar, *a.conversation.active, r, n - view}
	position := func(at int) int { return min(w-1, max(0, at)*w/n) }
	left, last := position(offset), position(offset+view-1)
	var kept [38]bool
	if a.kept.owns(a.conversation.active.agent) {
		for _, item := range a.kept.items {
			if orig, ok := r.originals[item.key]; ok {
				kept[position(orig[0])] = true
			}
		}
	}
	track, thumb, mark := "─", "━", "╂"
	if a.glyphs() != clistyle.GlyphsUnicode {
		track, thumb, mark = "-", "=", "+"
	}
	for i := 0; i < w; i++ {
		glyph, style := track, a.role(clistyle.RoleDim)
		if i >= left && i <= last {
			glyph, style = thumb, a.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold)
		}
		if kept[i] {
			glyph, style = mark, a.role(clistyle.RoleWaiting)
			if i >= left && i <= last {
				style = style.WithModifier(tui.ModifierReversed)
			}
		}
		buffer.SetString(start+uint16(i), y, glyph, style)
	}
	buffer.SetString(bar.Right()+1, y, pct, a.role(clistyle.RoleMuted))
}

func (a *boardApp) seekTalk(event tui.MouseEvent) bool {
	track := a.conversation.track
	if track == nil || !left(event, tui.MouseDown) || !track.area.Contains(tui.Position{X: event.Column, Y: event.Row}) {
		return false
	}
	member, ok := a.conversationMemberID()
	session := a.conversation.sessions[track.key]
	if !ok || track.key != keyOf(a.viewerID(), member) || a.conversation.active == nil || *a.conversation.active != track.key ||
		a.loading || a.input != nil || a.menu != nil || a.modalOpen() || a.searching || a.conversation.screenMode || session == nil || session.rendered != track.page {
		return true
	}
	dest := int(event.Column-track.area.X) * track.limit / (int(track.area.Width) - 1)
	a.kept.cancelReading()
	a.kept.unfocus()
	a.conversation.selection = nil
	a.focus = 1
	a.scrollPane(PaneReplies, scrollStep{lines: dest - a.scrollOffset(PaneReplies), bottom: dest == track.limit})
	return true
}
