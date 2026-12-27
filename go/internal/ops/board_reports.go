package ops

import (
	"cmp"
	"slices"
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// For whom a text of the agent is (#9364). A reply is for whoever sent the
// message that it settles. The last text of a turn is for the person, also
// when others started the turn: such a report names them, and with "You +
// agent" it is one row that opens.

// senderNotKnown names a sender that Core did not record: a person's shell
// looks the same as a program.
const senderNotKnown = "sender not known"

// other: Core says that somebody else than the viewer sent it.
func (s timelineSender) other(viewer *string) bool {
	return viewer != nil && (s.identity != nil && *s.identity != *viewer || s.identity == nil && s.job != "")
}

func (s timelineSender) label() string {
	switch {
	case s.identity == nil && s.job != "":
		return s.job
	case s.name != nil:
		return *s.name
	}
	return senderNotKnown
}

// heading names the sender of a message that is not the viewer's.
func (s timelineSender) heading() string {
	if s.identity == nil && s.job == "" {
		return senderNotKnown
	}
	return "from " + s.label()
}

// addressees are the others that an answer is for, or nil when it is for the
// viewer or nobody can tell.
func (p *convPaint) addressees(page *timelinePage, entry timelineEntry, viewer *string) []string {
	if viewer == nil || p.whose.answers(entry) {
		return nil
	}
	if entry.kind == timelineReply {
		if sender, known := p.senders[entry.request]; known {
			if !sender.other(viewer) {
				return nil
			}
			return []string{sender.label()}
		}
	}
	var names []string
	for _, key := range entry.acknowledgements {
		if key.identity == *viewer {
			return nil
		}
		name := senderNotKnown
		if agent, ok := p.agent(key.identity); ok {
			name = agent
		} else if sender := p.senders[key.request]; sender.name != nil {
			name = *sender.name
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if len(names) > 0 && !entry.acknowledgementsTruncated {
		return names
	}
	if entry.kind != timelineFinal || entry.batch == nil {
		return nil
	}
	// Some agents have no reply command: Core records their last text also as
	// the reply. The two are one answer.
	final, held := page.responses[entry.responseID]
	if !held {
		return nil
	}
	names = nil
	for _, reply := range p.replies[*entry.batch] {
		if !reply.says(final) {
			continue
		}
		to := p.addressees(page, reply, viewer)
		if to == nil {
			return nil
		}
		for _, name := range to {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	return names
}

// says: the reply is this last text, word for word. A plan that the board put
// above it is not a part of it.
func (e timelineEntry) says(final recentItem) bool {
	return e.body != nil && e.body.text == final.text[final.planned:] && e.body.originalBytes == final.originalBytes-uint64(final.planned)
}

// repeats: this reply to another agent, or to a sender that nobody knows, is
// word for word the last text of its turn. That one is shown, headed to the
// viewer, or else to the agents that it answers.
func (p *convPaint) repeats(page *timelinePage, reply timelineEntry) bool {
	sender := p.senders[reply.request]
	unknown := sender.identity == nil && sender.job == ""
	return p.whose.viewer != nil && reply.batch != nil && (unknown || sender.other(p.whose.viewer)) &&
		slices.ContainsFunc(page.entries, func(entry timelineEntry) bool {
			final, held := page.responses[entry.responseID]
			return entry.kind == timelineFinal && sameOptional(entry.batch, reply.batch) && held && reply.says(final) &&
				(p.whose.answers(entry) || unknown && p.addressees(page, entry, p.whose.viewer) == nil ||
					slices.Contains(p.addressees(page, entry, p.whose.viewer), sender.label()))
		})
}

func (p *convPaint) agent(identity string) (string, bool) {
	if p.inventory == nil {
		return "", false
	}
	agent, ok := p.inventory.agents[identity]
	return agent.name, ok
}

// reportAfter names those who started the turn of a report, or nothing when
// the viewer did or may have: nothing is folded on a guess.
func (p *convPaint) reportAfter(entry timelineEntry, asked []timelineEntry, viewer *string) []string {
	if viewer == nil || p.whose.answers(entry) || entry.kind != timelineFinal || entry.batch == nil || slices.ContainsFunc(entry.acknowledgements, func(key timelineAcknowledgement) bool { return key.identity == *viewer }) {
		return nil
	}
	var names []string
	for _, input := range asked {
		if input.kind != timelineInputKind || !sameOptional(input.batch, entry.batch) {
			continue
		}
		if !input.input.sender.other(viewer) {
			return nil
		}
		if name := input.input.sender.label(); !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// reportKey is the place of a report, folded or not.
func reportKey(entry string) string { return "reply " + entry }

// reportRow is where a report starts in the transcript, for a click or Enter.
type reportRow struct {
	entry string
	row   int
}

// Below these widths the names behind a folded report become a number, and
// then only its age stays.
const (
	reportNamesRoom = 48
	reportCountRoom = 28
)

// reportStamp says after whose messages a report came, as long as the text
// before it keeps room.
func reportStamp(after []string, age string, width int) string {
	with := func(who string) string {
		if age == "" {
			return who
		}
		return who + " · " + age
	}
	room := func(text string) int { return width - clistyle.DisplayWidth(text) }
	names := make([]string, len(after))
	for index, name := range after {
		names[index] = singleLine(name)
	}
	if full := with("after " + strings.Join(names, ", ")); room(full) >= reportNamesRoom {
		return full
	}
	short := with("after " + fitCaption(names[0], headerNameCells))
	if len(names) > 1 {
		short = with("after " + itoa(len(names)) + " others")
	}
	if room(short) >= reportCountRoom {
		return short
	}
	return age
}

// reportTitle is the first line of a text as it is drawn, without its marks.
func (p *convPaint) reportTitle(text string) string {
	head, begun := []string{}, false
	for _, line := range strings.Split(lineBreaks(text), "\n") {
		if blank := strings.TrimSpace(line) == ""; blank && begun {
			break
		} else if !blank {
			begun = true
			head = append(head, line)
		}
	}
	source := strings.Join(head, "\n")
	if strings.TrimSpace(source) == strings.TrimSpace(text) {
		source = text // one drawing for the row and for the open text
	}
	for _, line := range p.drawing(source).lines {
		// The frame of a table or of a code block is no text.
		title := strings.TrimSpace(lineText(line))
		if cells, table := strings.CutPrefix(title, "│"); table {
			title = strings.Join(strings.Fields(strings.ReplaceAll(strings.TrimSuffix(cells, "│"), "│", "·")), " ")
		}
		title = strings.TrimPrefix(title, "▶ ") // the button that a command has
		if strings.ContainsFunc(title, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) {
			return title
		}
	}
	return cmp.Or(strings.Join(strings.Fields(sanitize(source)), " "), "(no text)")
}

// report paints the first row of a report: folded, it is all of it.
func (p *convPaint) report(entry timelineEntry, name string, after []string, text *string, at *uint64, folds, open bool) {
	p.endOurs()
	key := reportKey(entry.id)
	p.ours, p.oursOpen = append(p.ours, ourMessage{key: "us " + key, start: len(p.lines)}), true
	p.previousSender, p.previousRecipient = exchangeSender{}, ""
	muted := p.look.role(clistyle.RoleMuted)
	mark := " "
	if folds {
		mark = " " + map[bool]string{false: cardGlyph{ascii: p.glyphs != clistyle.GlyphsUnicode}.pick("▸", ">"), true: cardGlyph{ascii: p.glyphs != clistyle.GlyphsUnicode}.pick("▾", "v")}[open] + " "
	}
	const gap, edge = 3, 1
	width := p.width - clistyle.DisplayWidth(mark) - gap - edge
	stamp := reportStamp(after, p.clock.stamp("", at), width)
	room := max(width-clistyle.DisplayWidth(stamp), 0)
	left := tui.StyledSpan(fitCaption(singleLine(name), room), exchangeSender{name: name}.style(p.look))
	if folds && !open {
		title := "○ reply text unavailable"
		if text != nil {
			title = p.reportTitle(*text)
		}
		left = tui.StyledSpan(fitCaption(title, room), p.look.role(clistyle.RoleText))
	}
	pad := max(p.width-clistyle.DisplayWidth(mark)-left.Width()-clistyle.DisplayWidth(stamp)-edge, 0)
	line := tui.LineFromSpans(tui.StyledSpan(mark, muted), left, tui.RawSpan(strings.Repeat(" ", pad)), tui.StyledSpan(stamp+" ", muted))
	if !folds || open {
		line.Style = line.Style.Patch(p.look.wash(clistyle.RoleReview, 7))
	}
	var links []paintedLink
	if folds {
		links = []paintedLink{{width: p.width, target: linkTarget{kind: linkReport, value: entry.id}}}
		p.reports = append(p.reports, reportRow{entry.id, len(p.lines)})
	}
	p.line(line, links, key)
}

// folded: with the filter, this report is one row until the person opens it.
func (s *convSession) folded(entry string) bool { return s.onlyUs && !s.opened[entry] }

// toggleReport opens or closes a report. Its row stays where it is on the
// screen, unless the text below it needs the room.
func (a *boardApp) toggleReport(entry string) {
	if a.conversation.active == nil {
		return
	}
	s := a.conversation.sessions[*a.conversation.active]
	if s == nil || s.rendered == nil || !s.onlyUs {
		return
	}
	at := slices.IndexFunc(s.rendered.reports, func(report reportRow) bool { return report.entry == entry })
	if at < 0 {
		return
	}
	if s.opened == nil {
		s.opened = map[string]bool{}
	}
	if s.opened[entry] {
		delete(s.opened, entry)
	} else {
		s.opened[entry] = true
	}
	top := a.scrollOffset(PaneReplies)
	s.setFollow(false)
	s.giveBack()
	s.keptAnchor, s.stale, s.settling = nil, true, entry
	s.viewport = transcriptViewport{rendered: s.rendered, row: top, key: reportKey(entry), delta: top - s.rendered.reports[at].row}
	a.conversation.selection = nil
}

// showReport is the first row in view that shows the report just opened: all
// of it, or as much as there is room for under its first row.
func (s *convSession) showReport(offset, height int) int {
	at := slices.IndexFunc(s.rendered.reports, func(report reportRow) bool { return report.entry == s.settling })
	if at < 0 || !s.opened[s.settling] {
		return offset
	}
	end := s.rendered.originals["answer "+s.settling][1]
	return max(offset, min(s.rendered.reports[at].row, end-height))
}

// settle follows the chat again when a report that was opened or closed
// leaves its end in view.
func (s *convSession) settle(offset, shown, lines int) {
	if s.settling != "" && offset+shown >= lines {
		s.setFollow(true)
	}
	s.settling = ""
}

// chosenReport is the report on which [ or ] landed last, until another key
// or a press.
func (a *boardApp) chosenReport() string {
	s := a.usScope()
	if s == nil || s.rendered == nil || a.input != nil || a.conversation.chosen == "" {
		return ""
	}
	for _, report := range s.rendered.reports {
		if "us "+reportKey(report.entry) == a.conversation.chosen {
			return report.entry
		}
	}
	return ""
}
