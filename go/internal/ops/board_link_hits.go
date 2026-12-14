package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Painted link geometry (member_links.rs State, Hit and paint_hits): one
// hit per link fragment the viewport shows this frame. Pointer and keyboard
// use of these hits joins with the link popovers.

// linkHit is one painted link fragment.
type linkHit struct {
	area, surface tui.Rect
	target        linkTarget
	reader        bool
	occurrence    int
	// transcript is the conversation a web link or run belongs to.
	transcript *sessionKey
	// checklist is the item a checklist caption resolved to when painted.
	checklist *checklistItemRef
}

type checklistItemRef struct {
	key checklistKey
	id  ChecklistID
}

func (h linkHit) sameTranscriptURL(other linkHit) bool {
	return h.transcript != nil && other.transcript != nil && *h.transcript == *other.transcript && h.target.equal(other.target) && h.occurrence == other.occurrence
}

func (h linkHit) focuses(other linkHit) bool {
	if h.transcript != nil {
		return h.sameTranscriptURL(other)
	}
	return h.reader == other.reader && h.surface == other.surface && h.target.equal(other.target) && h.occurrence == other.occurrence
}

func (h linkHit) equal(other linkHit) bool {
	return h.area == other.area && h.surface == other.surface && h.target.equal(other.target) && h.reader == other.reader &&
		h.occurrence == other.occurrence && (h.transcript == nil) == (other.transcript == nil) && (h.transcript == nil || *h.transcript == *other.transcript)
}

// linkState is the frame's hits and the focused, hovered and copied links.
type linkState struct {
	hits            []linkHit
	focused         *linkHit
	pendingRunFocus *linkTarget
	hovered         *linkHit
	// copiedFence is the fence strip whose copy just succeeded.
	copiedFence *fenceKey
	// linkNote is the conversation link the open popover can add to the
	// checklist; popoverAnchor is where its popover hangs.
	linkNote      *linkNote
	popoverAnchor tui.Rect
	// popoverCommand is the command the open popover or full view holds;
	// menuTarget the member a mention menu acts on; pressed a press held
	// for its release.
	popoverCommand *shownCommand
	menuTarget     *OpsTarget
	pressed        *linkPress
}

func (s *linkState) beginFrame() { s.hits = nil }

func (s *linkState) finishFrame() {
	s.pendingRunFocus = nil
	if s.focused != nil && s.focused.transcript != nil && !s.contains(*s.focused) {
		s.focused = nil
	}
}

func (s *linkState) contains(hit linkHit) bool {
	for _, held := range s.hits {
		if held.equal(hit) {
			return true
		}
	}
	return false
}

// linkPaint is how one surface's links read.
type linkPaint struct {
	reader     bool
	role       clistyle.Role
	transcript *sessionKey
}

func (t linkTarget) inlineButton() bool {
	return t.kind == linkFenceCopy || t.kind == linkFenceRun || t.kind == linkTerminalSend || t.kind == linkTalkRun
}

// paintLinkHits clips each link to the cells the viewport shows, styles it
// and records its hit.
func (a *boardApp) paintLinkHits(buffer *tui.Buffer, area tui.Rect, offset, shown int, lines [][]paintedLink, presentation linkPaint) {
	state := &a.links
	look := a.look
	for index := offset; index < min(len(lines), offset+min(shown, int(area.Height))); index++ {
		for _, link := range lines[index] {
			// Checklist captions are links only in the reader, to an item of
			// the selected conversation's list.
			var checklist *checklistItemRef
			if link.target.kind == linkChecklist {
				if !presentation.reader {
					continue
				}
				key, item := a.checklistItemReference(link.target.value)
				if item == nil {
					continue
				}
				checklist = &checklistItemRef{key, item.Item.ID}
			}
			if link.column >= int(area.Width) {
				continue
			}
			width := uint16(min(link.width, int(area.Width)-link.column))
			if width == 0 {
				continue
			}
			hit := linkHit{surface: area, area: tui.NewRect(area.X+uint16(link.column), area.Y+uint16(index-offset), width, 1),
				target: link.target, reader: presentation.reader, occurrence: link.occurrence, checklist: checklist}
			if presentation.transcript != nil && (link.target.kind == linkURL) {
				transcript := *presentation.transcript
				hit.transcript = &transcript
			}
			if hit.reader && state.pendingRunFocus != nil && state.pendingRunFocus.equal(hit.target) {
				focused := hit
				state.focused, state.pendingRunFocus = &focused, nil
			}
			focused := state.focused != nil && state.focused.focuses(hit)
			if focused && hit.transcript != nil {
				bound := false
				for _, held := range state.hits {
					bound = bound || hit.sameTranscriptURL(held)
				}
				if !bound {
					// Bind to the first painted fragment, as keyboard cycling does.
					rebound := hit
					state.focused = &rebound
				}
			}
			if hit.target.inlineButton() {
				a.paintInlineButton(buffer, hit, focused)
				state.hits = append(state.hits, hit)
				continue
			}
			hover := state.hovered != nil && state.hovered.area == hit.area && state.hovered.target.equal(hit.target)
			style := look.role(presentation.role).WithoutModifier(tui.ModifierBold).WithModifier(tui.ModifierUnderlined)
			for x := hit.area.X; x < hit.area.Right(); x++ {
				cell := buffer.At(x, hit.area.Y)
				if cell == nil {
					continue
				}
				if link.target.kind == linkURL || link.target.kind == linkFile || link.target.kind == linkCommand {
					// A web link keeps the colour the renderer gave its label.
					if focused || hover {
						cell.SetStyle(look.selection().WithModifier(tui.ModifierUnderlined))
					}
					continue
				}
				fg := tui.Style{Fg: style.Fg, HasFg: true}
				if !style.HasFg {
					fg = tui.Style{Fg: tui.ResetColor, HasFg: true}
				}
				cell.SetStyle(fg)
				cell.SetStyle(tui.Style{}.WithoutModifier(tui.ModifierBold))
				if focused || hover {
					cell.SetStyle(style.Patch(look.selection()).WithoutModifier(tui.ModifierBold))
				} else {
					cell.SetStyle(style)
				}
			}
			state.hits = append(state.hits, hit)
		}
	}
}

func (a *boardApp) paintInlineButton(buffer *tui.Buffer, hit linkHit, focused bool) {
	look := a.look
	copied := hit.target.kind == linkFenceCopy && a.links.copiedFence != nil && a.links.copiedFence == hit.target.fence
	if copied {
		caption := "✓"
		if hit.area.Width >= 8 {
			caption = "✓ copied"
		}
		style := look.role(clistyle.RoleCode).Patch(look.role(clistyle.RoleTrack)).Patch(look.role(clistyle.RoleWorking))
		for x := hit.area.X; x < hit.area.Right(); x++ {
			buffer.SetString(x, hit.area.Y, " ", style)
		}
		buffer.SetString(hit.area.Right()-uint16(len([]rune(caption))), hit.area.Y, caption, style)
	}
	if focused && !copied {
		for x := hit.area.X; x < hit.area.Right(); x++ {
			if cell := buffer.At(x, hit.area.Y); cell != nil {
				cell.SetStyle(look.selection())
			}
		}
	}
}

// rowNameHits are the name links painted in the selected row.
func (a *boardApp) rowNameHits() []linkHit {
	index := -1
	for at, row := range a.rows() {
		if a.workspace.Selected != nil && row.Target == *a.workspace.Selected {
			index = at
		}
	}
	var hits []linkHit
	for _, hit := range a.links.hits {
		if hit.reader {
			continue
		}
		for _, row := range a.hits {
			if row.kind == hitRow && row.row == index && row.area.Intersect(hit.area) == hit.area {
				hits = append(hits, hit)
				break
			}
		}
	}
	return hits
}

// memberLinkHint is the key line while links own the arrows
// (member_links.rs member_link_hint).
func (a *boardApp) memberLinkHint() string {
	if a.input != nil {
		return ""
	}
	if a.focus == 0 {
		if focused := a.links.focused; focused != nil && !focused.reader {
			for _, hit := range a.rowNameHits() {
				if hit.area == focused.area && hit.target.equal(focused.target) {
					return "←→ name  ⏎ menu  Esc back"
				}
			}
		}
		return ""
	}
	for _, hit := range a.links.hits {
		if hit.reader {
			return "←→ mentions · Enter actions · Tab panes · Esc back"
		}
	}
	return ""
}

// fenceCopied marks a fence strip copied and says how much went
// (member_links.rs fence_copied); the mark's two-second expiry joins with
// the loop's wake clock.
func (a *boardApp) fenceCopied(key *fenceKey, lines int) {
	a.links.copiedFence = key
	unit := "lines"
	if lines == 1 {
		unit = "line"
	}
	a.notice = &boardNotice{text: "Copied " + itoa(lines) + " " + unit + "."}
}

// readerLinkDefaultKey: no input is open and event keeps its default.
func (a *boardApp) readerLinkDefaultKey(event string) bool {
	source, ok := a.bindingSources(a.scope())[event]
	return a.input == nil && !(ok && source != "workspace default")
}

// memberLinkOwnsEnter: a focused painted link of the focused pane takes Enter.
func (a *boardApp) memberLinkOwnsEnter() bool {
	focused := a.links.focused
	if !a.readerLinkDefaultKey("enter") || focused == nil {
		return false
	}
	for _, hit := range a.links.hits {
		if hit.reader == (a.focus == 1) && hit.equal(*focused) {
			return true
		}
	}
	return false
}

// linkNote is a conversation link and the Add to checklist form it seeds;
// no seed when no squad member is selected.
type linkNote struct {
	url  string
	seed *notesSeed
}
