package ops

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Plain-text reference completion over held board data (mentions.rs): no
// lookup performs IO and choosing never changes the composer's recipient.

const (
	// mentionTrigger prefixes a chosen mention: @name reads as a file to Claude Code.
	mentionTrigger = "tmt/"
	primaryTrigger = "@"
	triggerHint    = "@ / tmt/"
	// mentionIdentity labels a mention's fold with the identity it names.
	mentionIdentity = "tmt-mention:"
	workCandidateID = "work:"
	// legacyLinkTrigger is member_links.rs LEGACY_TRIGGER.
	legacyLinkTrigger = "#tmt:"
)

func (s workStatus) label() string {
	return [...]string{workBlocked: "Blocked", workStalled: "Possibly stalled", workNeedsYou: "Needs you", workWorking: "In progress",
		workWaitingCI: "Waiting for CI", workWaitingRelease: "Waiting for release", workDiscussing: "Discussing",
		workUnchecked: "Not checked yet", workUnknown: "Status unknown", workDone: "Done"}[s]
}

func (s workStatus) markedLabel() string { return s.mark() + " " + s.label() }

const (
	pageTokenPrefix       = "tmt/page/"
	legacyPageTokenPrefix = "tmt/colab/"
)

// token is how a message names the reference.
func (r *workReference) token() string {
	if strings.HasPrefix(r.number, "colab://") {
		return r.number
	}
	return pageTokenPrefix + r.number
}

// sorted is the unambiguous references in key order.
func (r workReferences) sorted() []*workReference {
	keys := make([]string, 0, len(r))
	for key, reference := range r {
		if reference != nil {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	out := make([]*workReference, len(keys))
	for index, key := range keys {
		out[index] = r[key]
	}
	return out
}

// mentionState is the open completion and what it completes.
type mentionState struct {
	completion tui.Completion
	// hash: a # token; work: in Talk, completing page work; todo: a ## token.
	hash, work, todo bool
	hits             []mentionHit
}

type mentionHit struct {
	area  tui.Rect
	index int
}

// mentioned is the identity a chosen mention's fold stands for.
func mentioned(fold tui.Fold) (string, bool) { return strings.CutPrefix(fold.Label, mentionIdentity) }

// messageField: the open input writes a message.
func (a *boardApp) messageField() bool { return a.input != nil && a.input.compose == composeTalk }

// updateMentions recomputes the completion for the token before the caret.
func (a *boardApp) updateMentions() {
	a.updateSkills()
	if !a.messageField() {
		a.mentions = mentionState{}
		return
	}
	completion := a.mentions.completion
	hash, work, todo := false, false, false
	editor := &a.input.text
	before := editor.String()[:editor.Cursor()]
	token := before
	if index := strings.LastIndexFunc(before, unicode.IsSpace); index >= 0 {
		_, size := utf8.DecodeRuneInString(before[index:])
		token = before[index+size:]
	}
	if query, ok := strings.CutPrefix(token, "#"); ok && !strings.HasPrefix(token, legacyLinkTrigger) {
		hash, work = true, true
		trigger := "#"
		if rest, double := strings.CutPrefix(query, "#"); double {
			trigger, query = "##", rest
		}
		todo = trigger == "##"
		var candidates []tui.Candidate
		if references := a.work.references(); references != nil {
			for _, reference := range references.sorted() {
				if reference.todo != todo {
					continue
				}
				kind := "Page"
				switch {
				case reference.todo:
					kind = "To-do"
				case reference.block != "":
					kind = "Section"
				}
				label := reference.number + " " + reference.title + " " + reference.status.label()
				switch {
				case strings.HasPrefix(reference.number, "colab://"):
					label = reference.title
				case strings.EqualFold(reference.number, query):
					// An exact number uses the engine's exact-label rank.
					label = reference.number
				}
				candidates = append(candidates, tui.Candidate{ID: workCandidateID + reference.number, Kind: kind, Label: label})
			}
		}
		completion.Update(editor, candidates, trigger)
	} else {
		trigger := mentionTrigger
		if strings.HasPrefix(token, primaryTrigger) {
			trigger = primaryTrigger
		}
		// Only message fields name terminals: a cron body or status reason never does.
		candidates := a.references.candidates
		if terminals := a.terminalCandidates(); len(terminals) > 0 {
			candidates = append(slices.Clone(candidates), terminals...)
		}
		completion.Update(editor, candidates, trigger)
	}
	a.mentions = mentionState{completion: completion, hash: hash, work: work, todo: todo}
}

// acceptReference inserts the chosen candidate.
func (a *boardApp) acceptReference() bool {
	completion := &a.mentions.completion
	span, candidate, ok := completion.Chosen()
	if !ok {
		return false
	}
	editor := &a.input.text
	accepted := false
	if number, isWork := strings.CutPrefix(candidate.ID, workCandidateID); isWork {
		if references := a.work.references(); references != nil {
			if reference := references.get(number); reference != nil {
				accepted = editor.ReplaceRange(span, reference.token()+" ", messageLimit)
			}
		}
	} else {
		accepted = insertMention(editor, span, candidate, messageLimit)
	}
	if accepted {
		completion.Close()
	}
	return accepted
}

// insertMention replaces the token with the candidate's tmt/<name> as an
// expanded mention fold, then a space, all or nothing.
func insertMention(editor *tui.Editor, span tui.ByteRange, candidate tui.Candidate, limit int) bool {
	if strings.HasPrefix(candidate.ID, terminalCandidateID) {
		// A folded terminal reads as `member > name` in the draft; the message
		// carries the reference itself, which editing inside turns back into text.
		next := editor.Clone()
		if !next.ReplaceRange(span, "", limit) || !next.InsertFolded(candidate.Insertion, candidate.Label, limit) || !next.Insert(" ", limit) {
			return false
		}
		*editor = next
		return true
	}
	identity, ok := strings.CutPrefix(candidate.ID, "agent:")
	if !ok {
		return false
	}
	next := editor.Clone()
	if !next.ReplaceRange(span, "", limit) || !next.InsertFolded(candidate.Insertion, mentionIdentity+identity, limit) {
		return false
	}
	index := slices.IndexFunc(next.Folds(), func(fold tui.Fold) bool {
		_, isMention := mentioned(fold)
		return fold.Source.Start == span.Start && isMention
	})
	if index < 0 || !next.SetExpanded(next.Folds()[index].ID, true) || !next.Insert(" ", limit) {
		return false
	}
	*editor = next
	return true
}

// mentionKey moves, accepts or dismisses an open completion.
func (a *boardApp) mentionKey(key tui.KeyEvent) bool {
	completion := &a.mentions.completion
	if !completion.Open() {
		return false
	}
	switch key.Code.Kind {
	case tui.KeyUp:
		completion.MoveBy(-1)
	case tui.KeyDown:
		completion.MoveBy(1)
	case tui.KeyPageUp:
		completion.MoveBy(-6)
	case tui.KeyPageDown:
		completion.MoveBy(6)
	case tui.KeyEnter, tui.KeyTab:
		if key.Code.Kind == tui.KeyEnter && a.mentions.work && len(completion.Matches) == 0 {
			completion.Close()
			return false
		}
		a.acceptReference()
	case tui.KeyEsc:
		completion.Dismiss(&a.input.text)
	default:
		return false
	}
	return true
}

// mentionDetail is a picker row's squad (with · lead) and its STATE label.
func (a *boardApp) mentionDetail(candidate string) (string, *activityLabel) {
	// A terminal's detail column is what runs in it; its state cell is painted apart.
	if terminal, ok := strings.CutPrefix(candidate, terminalCandidateID); ok {
		running := ""
		if _, row := a.terminals.find(terminal); row != nil {
			shown := row.shell
			if row.busy {
				shown = row.program
			}
			if shown != nil {
				running = sanitize(*shown)
			}
		}
		return running, nil
	}
	id, ok := strings.CutPrefix(candidate, "agent:")
	snapshot := a.snapshot()
	if !ok || snapshot == nil {
		return "", nil
	}
	var squad *OpsSquad
	for index := range snapshot.Roster.Squads {
		if slices.Contains(snapshot.Roster.Squads[index].Members, id) {
			squad = &snapshot.Roster.Squads[index]
			break
		}
	}
	var label *activityLabel
	if member := snapshot.Roster.Members[id]; member != nil {
		activity := MemberActivity{Activity: member.Activity, Waiting: member.Waiting}
		if squad != nil {
			if state, ok := squad.MemberStates[id]; ok {
				activity.Waiting, activity.IdleOver = state.Waiting, state.IdleOver
			}
		}
		computed := a.conflictLabel(id, activity.label(a.activityStale(), a.nowMS))
		label = &computed
	}
	name := ""
	if squad != nil {
		name = singleLine(squad.Name)
		if squad.Lead != nil && *squad.Lead == id {
			name += " · lead"
		}
	}
	return name, label
}

// paintMentions draws the open picker below or above the composer band.
func (a *boardApp) paintMentions(buffer *tui.Buffer) {
	a.mentions.hits = nil
	completion := &a.mentions.completion
	if !completion.Open() || a.inputViewport == nil {
		return
	}
	editor := *a.inputViewport
	screen := buffer.Area
	count := min(max(len(completion.Matches), 1), 6)
	height := min(uint16(count)+1, screen.Height)
	anchor := editor
	if a.inputBand != nil {
		anchor = *a.inputBand
	}
	anchor = anchor.Intersect(screen)
	var y uint16
	switch {
	case satSub16(screen.Bottom(), anchor.Bottom()) >= height:
		y = anchor.Bottom()
	case satSub16(anchor.Y, screen.Y) >= height:
		y = anchor.Y - height
	default:
		y = min(editor.Bottom(), satSub16(screen.Bottom(), height))
	}
	width := min(anchor.Width, 68)
	x := min(anchor.X, satSub16(screen.Right(), width))
	look := a.look
	start := max(completion.Selected-(count-1), 0)
	nameCells := 0
	for _, candidate := range completion.Matches {
		nameCells = max(nameCells, clistyle.DisplayWidth(candidate.Label))
	}
	nameCells = min(nameCells, 24)
	const squadCells = 20
	track := look.role(clistyle.RoleText).Patch(look.role(clistyle.RoleTrack))
	for row := uint16(0); row < height; row++ {
		rect := tui.NewRect(x, y+row, width, 1)
		index := start + int(row)
		var line tui.Line
		switch {
		case row == height-1 && a.mentions.hash:
			info := "Checklist · # · ↑↓ choose · Tab insert"
			switch {
			case a.mentions.work && a.mentions.todo:
				info = "Pages · ## to-dos · ↑↓ choose · ⏎ insert"
			case a.mentions.work:
				info = "Pages · # pages and sections · ↑↓ choose · ⏎ insert"
			}
			line = tui.StyledLine(info, look.role(clistyle.RoleMuted))
		case row == height-1:
			sent := ""
			if a.input != nil && a.input.compose == composeTalk {
				sent = ", sent to " + a.input.to
			}
			// A narrow picker drops the key hints before it cuts the recipient.
			info := "text only" + sent
			for _, candidate := range []string{"Agents · " + triggerHint + " · ↑↓ choose · Tab insert · text only" + sent,
				"Agents · " + triggerHint + " · Tab insert · text only" + sent, triggerHint + "  Tab insert  text only" + sent} {
				if clistyle.DisplayWidth(candidate) <= int(width) {
					info = candidate
					break
				}
			}
			line = tui.StyledLine(info, look.role(clistyle.RoleMuted))
		case index < len(completion.Matches):
			line = a.mentionRow(completion, index, index == completion.Selected, width, nameCells, squadCells)
			a.mentions.hits = append(a.mentions.hits, mentionHit{rect, index})
		default:
			empty := "No matching agent"
			switch {
			case a.mentions.work:
				empty = "No matching work or checklist item"
			case a.mentions.hash:
				empty = "No matching checklist item"
			case a.references.err != nil:
				empty = "Agent inventory unavailable"
			}
			line = tui.StyledLine(empty, look.role(clistyle.RoleMuted))
		}
		// An opaque fill keeps the pane text under short rows from leaking.
		for column := rect.X; column < rect.Right(); column++ {
			cell := buffer.At(column, rect.Y)
			if cell == nil {
				continue
			}
			cell.Reset()
			if row != height-1 && index == completion.Selected && len(completion.Matches) > 0 {
				cell.SetStyle(track)
			}
		}
		tui.PaintLeft(buffer, rect, line)
	}
}

func (a *boardApp) mentionRow(completion *tui.Completion, index int, selected bool, width uint16, nameCells, squadCells int) tui.Line {
	look := a.look
	candidate := completion.Matches[index]
	style := look.role(clistyle.RoleText)
	if selected {
		style = style.Patch(look.role(clistyle.RoleTrack))
	}
	muted := style.Patch(look.role(clistyle.RoleMuted))
	cursor := "  "
	if selected {
		cursor = "› "
	}
	spans := []tui.Span{tui.StyledSpan(cursor, style)}
	if number, isWork := strings.CutPrefix(candidate.ID, workCandidateID); isWork {
		if references := a.work.references(); references != nil {
			if reference := references.get(number); reference != nil {
				state := reference.status.markedLabel()
				lead := reference.number + " "
				if strings.HasPrefix(reference.number, "colab://") {
					lead = candidate.Kind + " · "
				}
				titleCells := max(int(width)-(2+len(lead)+2+clistyle.DisplayWidth(state)), 0)
				spans = append(spans, tui.StyledSpan(lead+fit(reference.title, titleCells), style), tui.StyledSpan("  "+state, muted))
				return tui.LineFromSpans(spans...)
			}
		}
	}
	// A terminal is not a tmt/ name: its row keeps the column without the prefix.
	prefix := mentionTrigger
	switch {
	case a.mentions.hash:
		prefix = "#"
	case strings.HasPrefix(candidate.ID, terminalCandidateID):
		prefix = "    "
	}
	spans = append(spans, tui.StyledSpan(prefix, style))
	at := 0
	for _, matched := range completion.MatchedRanges(index) {
		spans = append(spans, tui.StyledSpan(candidate.Label[at:matched.Start], style),
			tui.StyledSpan(candidate.Label[matched.Start:matched.End], style.WithModifier(tui.ModifierBold)))
		at = matched.End
	}
	spans = append(spans, tui.StyledSpan(candidate.Label[at:], style))
	if a.mentions.hash {
		return tui.LineFromSpans(spans...)
	}
	// The name column, then the agent's squad and STATE cell, as in Agents.
	shown := clistyle.DisplayWidth(candidate.Label)
	spans = append(spans, tui.StyledSpan(strings.Repeat(" ", max(nameCells-shown, 0)+2), style))
	squad, label := a.mentionDetail(candidate.ID)
	spans = append(spans, tui.StyledSpan(squad+strings.Repeat(" ", max(squadCells-clistyle.DisplayWidth(squad), 0))+"  ", style.Patch(look.role(clistyle.RoleDim))))
	if terminal, ok := strings.CutPrefix(candidate.ID, terminalCandidateID); ok {
		if _, row := a.terminals.find(terminal); row != nil {
			// The board's terminal-row words, with the shared marks.
			mark, word := clistyle.MarkIdle, "idle"
			if row.busy {
				mark, word = clistyle.MarkRunning, "running"
			}
			spans = append(spans, tui.StyledSpan(mark.Glyph(a.glyphs()), muted), tui.StyledSpan(" "+word, muted))
		}
	} else if label != nil {
		mark := stateMark(&label.state, look, a.glyphs())
		mark.Style = style.Patch(mark.Style)
		words := " " + label.state
		if label.age != nil {
			words += " " + *label.age
		}
		spans = append(spans, mark, tui.StyledSpan(words, muted))
	}
	return tui.LineFromSpans(spans...)
}
