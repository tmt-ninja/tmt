package ops

import (
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The recipient's skills menu in the composer (skills.rs, #5532, #5924):
// / at a token start lists what the member's agent reports through Core's
// skills.list. A chosen skill is a fold over /name, written in the
// recipient's syntax only when the message is sent.

const (
	skillTrigger = "/"
	skillFold    = "tmt-skill:"
	// skillRefresh: a held report is asked again, by stamp, this often.
	skillRefresh = 30 * time.Second
	// skillRows is the menu rows above its hint, titles included.
	skillRows = 6
)

type skillSection int

const (
	sectionTMT skillSection = iota
	sectionOwn
	sectionProject
)

func (s skillSection) kind() string { return [...]string{"tmt", "own", "project"}[s] }

func (s skillSection) title() string { return [...]string{"TMT", "Agent's own", "This project"}[s] }

type skill struct {
	name, description string
	group             skillSection
}

// skillReport is one member's skills.list answer; every name and
// description is display data. sigil is 0 when the agent takes no skill
// invocation and gets a sentence.
type skillReport struct {
	sigil  rune
	skills []skill
	stamp  string
}

func parseSkillReport(value any) *skillReport {
	report := &skillReport{}
	switch kind, _ := Str(Path(value, "syntax", "kind")); kind {
	case "prefix":
		sigil, _ := Str(Path(value, "syntax", "sigil"))
		runes := []rune(sigil)
		if len(runes) != 1 {
			return nil
		}
		report.sigil = runes[0]
	case "unsupported":
	default:
		return nil
	}
	skills, ok := Arr(Path(value, "skills"))
	if !ok {
		return nil
	}
	for _, entry := range skills {
		group, ok := map[string]skillSection{"tmt": sectionTMT, "user": sectionOwn, "plugin": sectionOwn, "project": sectionProject}[func() string {
			text, _ := Str(Path(entry, "source", "group"))
			return text
		}()]
		name, hasName := Str(Path(entry, "name"))
		if !ok || !hasName {
			continue
		}
		description, _ := Str(Path(entry, "description"))
		report.skills = append(report.skills, skill{name: name, description: description, group: group})
	}
	stamp, ok := Str(Path(value, "rootsStamp"))
	if !ok {
		return nil
	}
	report.stamp = stamp
	return report
}

// sent is how a chosen skill is written for this recipient.
func (r *skillReport) sent(name string) string {
	if r.sigil == 0 {
		return "Please use " + name + ":"
	}
	return string(r.sigil) + name
}

// sentAs is the hint's example of what a chosen skill becomes.
func (r *skillReport) sentAs() string {
	if r.sigil == 0 {
		return "sent as a sentence"
	}
	return "sent as " + string(r.sigil) + "name"
}

func (r *skillReport) candidates() []tui.GroupedCandidate {
	out := make([]tui.GroupedCandidate, len(r.skills))
	for index, skill := range r.skills {
		out[index] = tui.GroupedCandidate{Candidate: tui.Candidate{ID: "skill:" + strconv.Itoa(index), Kind: skill.group.kind(),
			Label: skill.name, Insertion: skillTrigger + skill.name}, Detail: skill.description}
	}
	return out
}

func (r *skillReport) skill(id string) *skill {
	index, err := strconv.Atoi(strings.TrimPrefix(id, "skill:"))
	if err != nil || !strings.HasPrefix(id, "skill:") || index < 0 || index >= len(r.skills) {
		return nil
	}
	return &r.skills[index]
}

// skillEntry is a held report; report is nil when nothing can be shown.
type skillEntry struct {
	report *skillReport
	at     time.Time
}

type skillsState struct {
	completion tui.Completion
	hits       []mentionHit
	cache      map[string]skillEntry
	pending    string
}

// offer is the next read for the open composer's recipient: the first, or a
// stamped refresh once the held report is older than skillRefresh.
func (s *skillsState) offer(recipient string, now time.Time) (string, *string, bool) {
	if recipient == "" || s.pending != "" {
		return "", nil, false
	}
	var stamp *string
	if entry, held := s.cache[recipient]; held {
		if now.Sub(entry.at) < skillRefresh {
			return "", nil, false
		}
		if entry.report != nil {
			stamp = &entry.report.stamp
		}
	}
	s.pending = recipient
	return recipient, stamp, true
}

// report is (nil, false) while the first read is out; (nil, true) when
// nothing can be shown.
func (s *skillsState) report(recipient string) (*skillReport, bool) {
	entry, held := s.cache[recipient]
	return entry.report, held
}

func (s *skillsState) hold(recipient string, report *skillReport, now time.Time) {
	if s.cache == nil {
		s.cache = map[string]skillEntry{}
	}
	s.cache[recipient] = skillEntry{report: report, at: now}
}

// readSkills is skills.rs complete on the lane: unchanged keeps the held
// report; an older Core or a failure shows no skills, never an error.
func readSkills(core *Core, identity string, stamp *string) (report *skillReport, unchanged bool) {
	input := Obj("identityId", identity)
	if stamp != nil {
		input.Set("ifStamp", *stamp)
	}
	value, err := core.API("skills.list", input)
	switch {
	case err != nil:
		return nil, false
	case Path(value, "unchanged") == true && stamp != nil:
		return nil, true
	}
	return parseSkillReport(value), false
}

// offerSkillsRead asks for the open composer's recipient's skills.
func (a *boardApp) offerSkillsRead() {
	recipient, _ := a.skillRecipient()
	identity, stamp, ok := a.skills.offer(recipient, time.Now())
	if !ok {
		return
	}
	a.submit("", func(core *Core) func(a *boardApp) {
		report, unchanged := readSkills(core, identity, stamp)
		return func(a *boardApp) {
			if a.skills.pending == identity {
				a.skills.pending = ""
			}
			if entry, held := a.skills.cache[identity]; unchanged && held {
				entry.at = time.Now()
				a.skills.cache[identity] = entry
				return
			}
			a.skills.hold(identity, report, time.Now())
		}
	})
}

// skillRecipient is the open Talk draft's agent; a plain program gets no menu (#5787).
func (a *boardApp) skillRecipient() (string, string) {
	input := a.input
	if input == nil || input.compose != composeTalk || input.draftKey == nil {
		return "", ""
	}
	if agent, ok := a.references.agents[input.draftKey.recipient]; ok && agent.parameters != nil {
		if _, plain := Str(agent.parameters.Get("plainProgram")); plain {
			return "", ""
		}
	}
	return input.draftKey.recipient, input.to
}

// skillShaped is the query after / while the token before the caret can
// still be a skill: lowercase, digits, - and : only.
func skillShaped(editor *tui.Editor) (string, bool) {
	before := editor.String()[:editor.Cursor()]
	token := before
	if index := strings.LastIndexFunc(before, unicode.IsSpace); index >= 0 {
		_, size := utf8.DecodeRuneInString(before[index:])
		token = before[index+size:]
	}
	query, ok := strings.CutPrefix(token, skillTrigger)
	if !ok {
		return "", false
	}
	for _, b := range []byte(query) {
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '-' || b == ':') {
			return "", false
		}
	}
	return query, true
}

func (a *boardApp) updateSkills() {
	completion := a.skills.completion
	recipient, _ := a.skillRecipient()
	if recipient == "" || a.input == nil {
		a.skills.completion, a.skills.hits = tui.Completion{}, nil
		return
	}
	editor := &a.input.text
	query, shaped := skillShaped(editor)
	report, held := a.skills.report(recipient)
	switch {
	case shaped && !held:
		// Still loading: the menu says so while the token stays skill-shaped.
		completion.Update(editor, nil, skillTrigger)
	case shaped && report != nil && len(report.skills) > 0:
		completion.UpdateGrouped(editor, report.candidates(), skillTrigger)
	case shaped && query == "" && report != nil:
		// Nothing reported: say so on the bare trigger, then step aside.
		completion.Update(editor, nil, skillTrigger)
	default:
		// An empty trigger never matches: this closes and keeps a dismissal.
		completion.Update(editor, nil, "")
	}
	a.skills.completion, a.skills.hits = completion, nil
}

// insertSkill replaces the token with a skill fold over /name, then a space.
func insertSkill(editor *tui.Editor, span tui.ByteRange, candidate tui.Candidate) bool {
	name, ok := strings.CutPrefix(candidate.Insertion, skillTrigger)
	if !ok {
		return false
	}
	next := editor.Clone()
	if !next.ReplaceRange(span, "", messageLimit) || !next.InsertFolded(candidate.Insertion, skillFold+name, messageLimit) {
		return false
	}
	for _, fold := range next.Folds() {
		if fold.Source.Start == span.Start && strings.HasPrefix(fold.Label, skillFold) {
			if !next.SetExpanded(fold.ID, true) || !next.Insert(" ", messageLimit) {
				return false
			}
			*editor = next
			return true
		}
	}
	return false
}

func (a *boardApp) skillKey(key tui.KeyEvent) bool {
	completion := &a.skills.completion
	if !completion.Open() {
		return false
	}
	choosing := len(completion.Matches) > 0
	switch {
	case key.Code.Kind == tui.KeyUp && choosing:
		completion.MoveBy(-1)
	case key.Code.Kind == tui.KeyDown && choosing:
		completion.MoveBy(1)
	case key.Code.Kind == tui.KeyPageUp && choosing:
		completion.MoveBy(-6)
	case key.Code.Kind == tui.KeyPageDown && choosing:
		completion.MoveBy(6)
	case (key.Code.Kind == tui.KeyEnter || key.Code.Kind == tui.KeyTab) && choosing:
		if span, candidate, ok := completion.Chosen(); ok && insertSkill(&a.input.text, span, candidate) {
			completion.Close()
		}
	case key.Code.Kind == tui.KeyEsc:
		completion.Dismiss(&a.input.text)
	default:
		return false
	}
	return true
}

type skillRow struct {
	title bool
	group skillSection
	index int
}

// paintSkills draws the open menu below or above the composer band.
func (a *boardApp) paintSkills(buffer *tui.Buffer) {
	a.skills.hits = nil
	completion := &a.skills.completion
	if !completion.Open() || a.inputViewport == nil {
		return
	}
	recipient, to := a.skillRecipient()
	if recipient == "" {
		return
	}
	report, held := a.skills.report(recipient)
	var rows []skillRow
	last := -1
	for index, candidate := range completion.Matches {
		if report != nil {
			if skill := report.skill(candidate.ID); skill != nil && int(skill.group) != last {
				rows = append(rows, skillRow{title: true, group: skill.group})
				last = int(skill.group)
			}
		}
		rows = append(rows, skillRow{index: index})
	}
	screen := buffer.Area
	count := min(max(len(rows), 1), skillRows)
	anchor := *a.inputViewport
	if a.inputBand != nil {
		anchor = *a.inputBand
	}
	anchor = anchor.Intersect(screen)
	above, below := satSub16(anchor.Y, screen.Y), satSub16(screen.Bottom(), anchor.Bottom())
	height := min(uint16(count)+1, max(above, below))
	if height == 0 {
		return
	}
	y := anchor.Y - height
	if below >= height {
		y = anchor.Bottom()
	}
	width := min(anchor.Width, 76)
	x := min(anchor.X, satSub16(screen.Right(), width))
	look := a.look
	selectedRow := 0
	for index, row := range rows {
		if !row.title && row.index == completion.Selected {
			selectedRow = index
			break
		}
	}
	shown := int(height) - 1
	start := max(selectedRow-max(shown-1, 0), 0)
	if start > 0 && start < len(rows) && !rows[start].title && rows[start-1].title && selectedRow < start-1+shown {
		start--
	}
	nameCells := 0
	for _, candidate := range completion.Matches {
		nameCells = max(nameCells, clistyle.DisplayWidth(candidate.Label))
	}
	nameCells = min(nameCells, 24)
	track := look.role(clistyle.RoleText).Patch(look.role(clistyle.RoleTrack))
	for row := uint16(0); row < height; row++ {
		rect := tui.NewRect(x, y+row, width, 1)
		at := start + int(row)
		selected := row != height-1 && at < len(rows) && !rows[at].title && rows[at].index == completion.Selected
		var line tui.Line
		switch {
		case row == height-1:
			sent := "sent as /name"
			if report != nil {
				sent = report.sentAs()
			}
			// A narrow menu drops the key hints before it cuts the recipient.
			info := sent + " to " + to
			for _, candidate := range []string{"Skills · " + skillTrigger + " · ↑↓ choose · ⏎/Tab insert · " + sent + " to " + to,
				"Skills · " + skillTrigger + " · ⏎/Tab insert · " + sent + " to " + to, skillTrigger + "  ⏎/Tab insert  " + sent + " to " + to} {
				if clistyle.DisplayWidth(candidate) <= int(width) {
					info = candidate
					break
				}
			}
			line = tui.StyledLine(info, look.role(clistyle.RoleMuted))
		case at < len(rows) && rows[at].title:
			if int(row)+1 < shown {
				line = tui.StyledLine("  "+rows[at].group.title(), look.role(clistyle.RoleDim))
			}
		case at < len(rows):
			line = a.skillLine(completion, report, rows[at].index, selected, width, nameCells)
			a.skills.hits = append(a.skills.hits, mentionHit{rect, rows[at].index})
		default:
			empty := "No matching skill"
			switch {
			case !held:
				empty = "Loading skills"
			case report != nil && len(report.skills) == 0:
				empty = "No skills reported by " + to
			}
			line = tui.StyledLine(empty, look.role(clistyle.RoleMuted))
		}
		// An opaque fill keeps pane text out of short rows.
		left, right := max(satSub16(anchor.X, 1), screen.X), min(satAdd16(anchor.Right(), 1), screen.Right())
		for column := left; column < right; column++ {
			if cell := buffer.At(column, rect.Y); cell != nil {
				cell.Reset()
				if selected {
					cell.SetStyle(track)
				}
			}
		}
		tui.PaintLeft(buffer, rect, line)
	}
}

func (a *boardApp) skillLine(completion *tui.Completion, report *skillReport, index int, selected bool, width uint16, nameCells int) tui.Line {
	look := a.look
	candidate := completion.Matches[index]
	style := look.role(clistyle.RoleText)
	if selected {
		style = style.Patch(look.role(clistyle.RoleTrack))
	}
	marker := " "
	if selected {
		marker = "›"
	}
	spans := []tui.Span{tui.StyledSpan(marker+"   "+skillTrigger, style)}
	at := 0
	for _, matched := range completion.MatchedRanges(index) {
		spans = append(spans, tui.StyledSpan(candidate.Label[at:matched.Start], style),
			tui.StyledSpan(candidate.Label[matched.Start:matched.End], style.WithModifier(tui.ModifierBold)))
		at = matched.End
	}
	spans = append(spans, tui.StyledSpan(candidate.Label[at:], style))
	label := clistyle.DisplayWidth(candidate.Label)
	used := 5 + max(label, nameCells) + 2
	spans = append(spans, tui.StyledSpan(strings.Repeat(" ", max(nameCells-label, 0)+2), style))
	// The description ends with … inside the row; it never wraps.
	description := ""
	if report != nil {
		if skill := report.skill(candidate.ID); skill != nil {
			description = skill.description
		}
	}
	if room := int(width) - used; room > 0 && description != "" {
		spans = append(spans, tui.StyledSpan(strings.TrimRight(clistyle.Fit(description, room, clistyle.AlignLeft, clistyle.TruncateEnd), " "), style.Patch(look.role(clistyle.RoleMuted))))
	}
	return tui.LineFromSpans(spans...)
}
