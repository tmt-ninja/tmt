package ops

import (
	"math/big"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The composer's info line (input_field/info.rs): the recipient with its
// unread count, the run marker and context use on the left, and the
// keep-reply, cut, mention or run keys and checklist on the right.

type runVisibility int

const (
	runPublic runVisibility = iota
	runPrivate
)

// shellPrefix is the draft's ! or !! marker and the command after it,
// ignoring blank lines and indentation before the marker (composer.rs).
func shellPrefix(text string) (runVisibility, string, bool) {
	text = strings.TrimLeft(text, " \t\n\r")
	visibility, rest := runPrivate, ""
	switch {
	case strings.HasPrefix(text, "!!"):
		rest = text[2:]
	case strings.HasPrefix(text, "！！"):
		rest = text[len("！！"):]
	case strings.HasPrefix(text, "!"):
		visibility, rest = runPublic, text[1:]
	case strings.HasPrefix(text, "！"):
		visibility, rest = runPublic, text[len("！"):]
	default:
		return 0, "", false
	}
	return visibility, strings.TrimPrefix(rest, " "), true
}

// unreadCount is a recipient's unread answers; more when the count is a
// lower bound.
type unreadCount struct {
	total uint64
	more  bool
}

// contextUse is an agent's context tokens and its window when known.
type contextUse struct {
	used   uint64
	window uint64
}

type composerInfo struct {
	glyphs       clistyle.Glyphs
	name         string
	focused      bool
	cut          bool
	shell        *runVisibility
	shiftEnter   bool
	checklist    bool
	keepReply    bool
	keepReplyKey string
	unread       *unreadCount
	context      *contextUse
}

// composerInfo is composer.rs composer_info for the projection.
func (a *boardApp) composerInfo(projection *composerProjection, checklist bool) composerInfo {
	info := composerInfo{
		glyphs:     a.glyphs(),
		name:       projection.recipient,
		focused:    projection.focused,
		shiftEnter: a.keyboardEnhanced,
		checklist:  !a.modalOpen() && a.ctrlLIsChecklist() && checklist,
	}
	// The member header names a member conversation's unread count.
	if target := a.conversationTarget(); target == nil || target.Kind != TargetMember {
		var count unreadCount
		if projection.key != nil {
			count = a.unreadCount(projection.key.recipient)
		}
		info.unread = &count
	}
	talk := a.input == nil || a.input.compose == composeTalk
	info.keepReply = projection.keepReply
	if projection.text != nil {
		if a.input != nil && a.input.compose == composeTalk && projection.focused {
			selection := projection.text.Selection()
			info.cut = selection.Start != selection.End
		}
		if visibility, _, ok := shellPrefix(projection.text.String()); ok && talk {
			info.shell = &visibility
		}
	}
	if a.keepReplyCapable() && talk && info.shell == nil && projection.key != nil {
		info.keepReplyKey = a.composerKeepReplyKey()
	}
	return info
}

func (i composerInfo) left(window, words bool, look Look) tui.Line {
	nameRole, textRole := clistyle.RoleDim, clistyle.RoleDim
	if i.focused {
		nameRole, textRole = clistyle.RoleText, clistyle.RoleMuted
	}
	spans := []tui.Span{tui.StyledSpan(singleLine(i.name), look.role(nameRole).WithModifier(tui.ModifierBold))}
	if i.unread != nil {
		spans = append(spans, tui.RawSpan("  "))
		switch {
		case i.focused && i.unread.total > 0:
			spans = append(spans, tui.StyledSpan(clistyle.MarkDecision.Glyph(i.glyphs), look.role(clistyle.RoleUnread)))
		case i.focused:
			spans = append(spans, tui.StyledSpan(clistyle.MarkRunning.Glyph(i.glyphs), look.role(clistyle.RoleMuted)))
		case i.unread.total > 0:
			spans = append(spans, tui.StyledSpan(clistyle.MarkRunning.Glyph(i.glyphs), look.role(clistyle.RoleDim)))
		default:
			spans = append(spans, tui.StyledSpan(clistyle.MarkOffline.Glyph(i.glyphs), look.role(clistyle.RoleDim)))
		}
		label := " " + itoa(int(i.unread.total))
		if i.unread.more {
			label += "+"
		}
		if words {
			label += " unread"
		}
		spans = append(spans, tui.StyledSpan(label, look.role(textRole)))
	}
	if i.shell != nil {
		name := singleLine(i.name)
		label := " · !! run · only you"
		if *i.shell == runPublic && words {
			label = " · ! run · " + name + " sees the result"
		} else if *i.shell == runPublic {
			label = " · ! run for " + name
		}
		role := clistyle.RoleDim
		if i.focused {
			role = clistyle.RoleWaiting
		}
		spans = append(spans, tui.StyledSpan(label, look.role(role)))
	}
	if i.context != nil {
		used := formatTokens(new(big.Int).SetUint64(i.context.used))
		text := " · ctx " + used
		if limit := i.context.window; limit > 0 {
			percent := min((i.context.used*100+limit/2)/limit, 100)
			text = " · ctx " + itoa(int(percent)) + "% · " + used
			if window {
				text += " / " + formatTokens(new(big.Int).SetUint64(limit))
			}
		}
		spans = append(spans, tui.StyledSpan(text, look.role(textRole)))
	}
	return tui.LineFromSpans(spans...)
}

type composerActionHits struct {
	keep, checklist tui.Rect
	draft           *draftKey
	notes           *checklistKey
}

type composerHints struct {
	tui.Line
	keepWidth, checklistWidth uint16
}

func (i composerInfo) hints(words bool, gap string, look Look) composerHints {
	type item struct {
		key, label string
		role       clistyle.Role
	}
	var items []item
	if i.keepReplyKey != "" {
		mark := clistyle.MarkKeepReply.Glyph(i.glyphs)
		label := ""
		switch {
		case words && i.keepReply:
			label = " " + mark + " keep reply"
		case words:
			label = " keep reply"
		case i.keepReply:
			label = " " + mark
		}
		role := clistyle.RoleMuted
		if i.keepReply {
			role = clistyle.RoleWaiting
		}
		items = append(items, item{i.keepReplyKey, label, role})
	}
	word := func(text string) string {
		if words {
			return text
		}
		return ""
	}
	if i.cut {
		items = append(items, item{"^X", word(" cut"), clistyle.RoleMuted})
	}
	if i.shell != nil {
		newline := "Alt+Enter"
		if i.shiftEnter {
			newline = "⇧⏎"
		}
		items = append(items, item{"⏎", word(" run"), clistyle.RoleMuted}, item{newline, word(" new line"), clistyle.RoleMuted})
	} else {
		items = append(items, item{"@", word(" mention"), clistyle.RoleMuted})
	}
	if i.checklist {
		items = append(items, item{"^L", word(" checklist"), clistyle.RoleMuted})
	}
	keyRole := clistyle.RoleDim
	if i.focused {
		keyRole = clistyle.RoleAccent
	}
	var spans []tui.Span
	var hints composerHints
	for index, entry := range items {
		if index > 0 {
			spans = append(spans, tui.RawSpan(gap))
		}
		labelRole := clistyle.RoleDim
		if i.focused {
			labelRole = entry.role
		}
		spans = append(spans, tui.StyledSpan(entry.key, look.role(keyRole)))
		if entry.label != "" {
			spans = append(spans, tui.StyledSpan(entry.label, look.role(labelRole)))
		}
		if index == 0 && i.keepReplyKey != "" {
			hints.keepWidth = uint16(clistyle.DisplayWidth(entry.key + entry.label))
		}
		if index == len(items)-1 && i.checklist {
			hints.checklistWidth = uint16(clistyle.DisplayWidth(entry.key + entry.label))
		}
	}
	hints.Line = tui.LineFromSpans(spans...)
	return hints
}

// paint records the visible actions and returns the unread chip, if present.
func (i composerInfo) paint(buffer *tui.Buffer, area tui.Rect, look Look, hover bool, actions *composerActionHits) *tui.Rect {
	if area.IsEmpty() || area.Height < 2 {
		return nil
	}
	line := tui.NewRect(area.X, area.Bottom()-1, area.Width, 1)
	width := int(line.Width)
	fullLeft := i.left(true, true, look)
	wide, full, keys := i.hints(true, "    ", look), i.hints(true, "  ", look), i.hints(false, "  ", look)
	var left tui.Line
	var right composerHints
	switch {
	case fullLeft.Width()+wide.Width()+2 <= width:
		left, right = fullLeft, wide
	case fullLeft.Width()+full.Width()+2 <= width:
		left, right = fullLeft, full
	case fullLeft.Width()+keys.Width()+2 <= width:
		left, right = fullLeft, keys
	default:
		left = i.left(false, true, look)
		if left.Width()+keys.Width()+2 > width {
			left = i.left(false, false, look)
		}
		right = keys
		if keys.Width()+2 > width {
			role := clistyle.RoleDim
			if i.focused {
				role = clistyle.RoleAccent
			}
			right = composerHints{Line: tui.StyledLine("@", look.role(role))}
		}
	}
	rightWidth := uint16(min(right.Width(), width))
	leftArea := tui.NewRect(line.X, line.Y, satSub16(line.Width, rightWidth+2), 1)
	var unread *tui.Rect
	if i.unread != nil && i.unread.total > 0 {
		before := left.Spans[0].Width() + left.Spans[1].Width()
		chip := left.Spans[2].Width() + left.Spans[3].Width()
		rect := tui.NewRect(leftArea.X+uint16(before), line.Y, uint16(chip), 1).Intersect(leftArea)
		if !rect.IsEmpty() {
			unread = &rect
		}
	}
	tui.PaintLeft(buffer, leftArea, left)
	if unread != nil && hover && i.focused {
		style := tui.ScreenChip(look.Theme, tui.ChipKindSecondary, tui.ChipStateHot, look.Depth)
		for x := unread.X; x < unread.Right(); x++ {
			buffer.At(x, unread.Y).SetStyle(style)
		}
	}
	tui.PaintLeft(buffer, tui.NewRect(line.Right()-rightWidth, line.Y, rightWidth, 1), right.Line)
	if right.keepWidth > 0 {
		actions.keep = tui.NewRect(line.Right()-rightWidth, line.Y, right.keepWidth, 1)
	}
	if right.checklistWidth > 0 {
		actions.checklist = tui.NewRect(line.Right()-right.checklistWidth, line.Y, right.checklistWidth, 1)
	}
	return unread
}
