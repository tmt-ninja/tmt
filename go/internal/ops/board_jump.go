package ops

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Jump to latest (conversation/jump.rs, #5920): while the reader is
// scrolled away from the bottom, a boxed button sits over the bottom right
// of the body; a body too small for the box gets one line, `↓ Latest`.

// newMessages is the messages painted now that were not painted when the
// reader left the bottom.
func newMessages(session *convSession) int {
	if session.seen == nil || session.rendered == nil {
		return 0
	}
	count := 0
	for _, entry := range session.rendered.timelineEntries {
		if !session.seen[entry] {
			count++
		}
	}
	return count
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
	if a.scrollOffset(PaneReplies)+scrollViewport(body, content) >= content {
		return
	}
	a.conversation.jumpHit = paintJump(buffer, newMessages(session), body, a.look)
}

func paintJump(buffer *tui.Buffer, count int, body tui.Rect, look Look) *tui.Rect {
	if body.Width == 0 || body.Height == 0 {
		return nil
	}
	label := "Jump to latest"
	if count > 0 {
		label += " · " + itoa(count) + " new"
	}
	width := uint16(2+clistyle.DisplayWidth(label)) + 4
	border := look.role(clistyle.RoleDim)
	if body.Height >= 4 && body.Width >= width+2 {
		area := tui.NewRect(body.Right()-width-1, body.Bottom()-3, width, 3)
		rule := strings.Repeat("─", int(width-2))
		overlayLines(buffer, area, []tui.Line{
			tui.StyledLine("╭"+rule+"╮", border),
			tui.LineFromSpans(tui.StyledSpan("│ ", border), tui.StyledSpan("↓ ", look.role(clistyle.RoleAccent)),
				tui.StyledSpan(label, look.role(clistyle.RoleText)), tui.StyledSpan(" │", border)),
			tui.StyledLine("╰"+rule+"╯", border),
		})
		return &area
	}
	short := tui.LineFromSpans(tui.StyledSpan(" ↓ ", look.role(clistyle.RoleAccent)), tui.StyledSpan("Latest ", look.role(clistyle.RoleText)))
	short.Style = look.selection()
	width = uint16(short.Width())
	if body.Width < width {
		return nil
	}
	area := tui.NewRect(body.Right()-width, body.Bottom()-1, width, 1)
	overlayLines(buffer, area, []tui.Line{short})
	return &area
}
