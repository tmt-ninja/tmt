package ops

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Working state (#8040): the preamble an agent writes before its final
// answer and the tool it is running now. Core's session-only working.read
// re-derives it from the provider transcript; Ops holds it in memory only.

const (
	workingMaxItems      = 64
	workingMaxText       = 2048
	workingMaxName       = 64
	workingMaxLabel      = 48
	workingMaxIdentities = 16
)

type workingItem struct {
	id        string
	batch     *string
	text      string
	truncated bool
}

type workingTool struct {
	name, label string
	startedAtMS uint64
}

// workingView is one identity's working state as Ops holds it.
type workingView struct {
	available bool
	reason    string
	token     string
	items     []workingItem
	dropped   bool
	tool      *workingTool
}

// workingUpdate is one identity's answer to a working.read call.
type workingUpdate struct {
	view  workingView
	reset bool
}

// parseWorkingRead decodes a working.read answer. Any malformed identity
// rejects the whole answer, as the timeline decoder does.
func parseWorkingRead(document any) map[string]workingUpdate {
	rows, ok := Arr(Path(document, "identities"))
	if !ok || len(rows) > workingMaxIdentities {
		return nil
	}
	updates := make(map[string]workingUpdate, len(rows))
	for _, raw := range rows {
		row, _ := raw.(*Object)
		identity, okID := filledString(row.Get("identityId"))
		available, okAvailable := Bool(row.Get("available"))
		if !okID || !canonicalIdentity(identity) || !okAvailable {
			return nil
		}
		if _, seen := updates[identity]; seen {
			return nil
		}
		update := workingUpdate{view: workingView{available: available}}
		if !available {
			reason, okReason := filledString(row.Get("reason"))
			if !okReason {
				return nil
			}
			update.view.reason = reason
			updates[identity] = update
			continue
		}
		token, okToken := filledString(row.Get("token"))
		reset, okReset := Bool(row.Get("reset"))
		dropped, okDropped := Bool(row.Get("dropped"))
		items, okItems := Arr(row.Get("items"))
		if !okToken || !okReset || !okDropped || !okItems || len(items) > workingMaxItems {
			return nil
		}
		update.reset, update.view.token, update.view.dropped = reset, token, dropped
		for _, raw := range items {
			item, _ := raw.(*Object)
			id, okItemID := filledString(item.Get("itemId"))
			text, okText := Str(item.Get("text"))
			truncated, okTruncated := Bool(item.Get("truncated"))
			batch, okBatch := optionalNonEmpty(item, "inputBatchId")
			if !okItemID || !okText || len(text) > workingMaxText || !okTruncated || !okBatch {
				return nil
			}
			update.view.items = append(update.view.items, workingItem{id: id, batch: batch, text: text, truncated: truncated})
		}
		switch tool := row.Get("tool").(type) {
		case nil:
		case *Object:
			name, okName := filledString(tool.Get("name"))
			started, okStarted := U64(tool.Get("startedAtMs"))
			label, okLabel := optionalNonEmpty(tool, "label")
			if !okName || len(name) > workingMaxName || !okStarted || !okLabel || label != nil && len(*label) > workingMaxLabel {
				return nil
			}
			update.view.tool = &workingTool{name: name, startedAtMS: started}
			if label != nil {
				update.view.tool.label = *label
			}
		default:
			return nil
		}
		updates[identity] = update
	}
	return updates
}

// merge applies one answer: a reset replaces the held items, otherwise new
// items append (a repeated id is ignored) and the oldest leave past the cap.
func (v *workingView) merge(update workingUpdate) {
	if !update.view.available {
		*v = update.view
		return
	}
	held := v.items
	if update.reset || !v.available {
		held = nil
	}
	seen := make(map[string]bool, len(held))
	for _, item := range held {
		seen[item.id] = true
	}
	dropped := v.dropped && !update.reset || update.view.dropped
	for _, item := range update.view.items {
		if !seen[item.id] {
			seen[item.id] = true
			held = append(held, item)
		}
	}
	if over := len(held) - workingMaxItems; over > 0 {
		held, dropped = append([]workingItem(nil), held[over:]...), true
	}
	*v = workingView{available: true, token: update.view.token, items: held, dropped: dropped, tool: update.view.tool}
}

// paintWorking paints the held preamble of one batch (nil: items no
// painted batch claimed) dim, under one "working" mark, in transcript order.
func (s *convSession) paintWorking(paint *convPaint, batch *string, painted map[string]bool) {
	if s.working == nil {
		return
	}
	marked := false
	for _, item := range s.working.items {
		if painted[item.id] || batch != nil && !sameOptional(item.batch, batch) {
			continue
		}
		painted[item.id] = true
		if !marked {
			paint.separate()
			paint.caption("working")
			marked = true
		}
		paint.body(item.text, true, s.context.name, noteSource{kind: "working", author: s.context.name})
		if item.truncated {
			paint.caption("… working note truncated")
		}
	}
}

// workingStatusText is the bottom status line: the running tool, or the
// turn itself between tools. Elapsed is local, from startedAtMs.
func workingStatusText(tool *workingTool, turnStartedMS *uint64, nowMS uint64, motion bool, width int) string {
	var parts []string
	var started uint64
	switch {
	case tool != nil:
		parts, started = []string{singleLine(tool.name)}, tool.startedAtMS
		if tool.label != "" {
			parts = append(parts, singleLine(tool.label))
		}
	case turnStartedMS != nil:
		parts, started = []string{"working"}, *turnStartedMS
	default:
		return ""
	}
	elapsed := uint64(0)
	if nowMS > started {
		elapsed = (nowMS - started) / 1000
	}
	parts = append(parts, workingElapsed(elapsed))
	return strings.TrimRight(fit(feedbackGlyph(nowMS, motion)+" "+strings.Join(parts, " · "), width), " ")
}

func workingElapsed(seconds uint64) string {
	switch {
	case seconds < 60:
		return fmt.Sprintf("%ds", seconds)
	case seconds < 3600:
		return fmt.Sprintf("%dm%02ds", seconds/60, seconds%60)
	default:
		return fmt.Sprintf("%dh%02dm", seconds/3600, seconds/60%60)
	}
}

// workingStatusLine styles the status line as an action in progress.
func workingStatusLine(text string, look Look) tui.Line {
	return tui.StyledLine(" "+text, look.role(clistyle.RoleMuted))
}

// paintWorkingStatus fits the line to its row.
func paintWorkingStatus(buffer *tui.Buffer, area tui.Rect, text string, look Look) {
	tui.PaintLeft(buffer, area, workingStatusLine(strings.TrimRight(fit(text, max(int(area.Width)-1, 1)), " "), look))
}

// workingReadEvery paces working.read; elapsed time is drawn locally.
const workingReadEvery = time.Second

// workingReads holds what working.read returned, in this board's memory.
type workingReads struct {
	views   map[string]*workingView
	reading bool
	next    time.Time
	// unsupported: this Core cannot answer working.read; stop asking.
	unsupported bool
}

// workingIdentities are the open conversation's agent, then working agents,
// at most workingMaxIdentities.
func (a *boardApp) workingIdentities() []string {
	var ids []string
	if id, ok := a.conversationMemberID(); ok {
		ids = append(ids, id)
	}
	snapshot := a.snapshot()
	if snapshot == nil {
		return ids
	}
	for _, id := range snapshot.Roster.memberIDs() {
		if len(ids) == workingMaxIdentities {
			break
		}
		if member := snapshot.Roster.Members[id]; member != nil && member.Activity.Phase == PhaseWorking && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// workingReadJob asks the read lane's session for working state once a
// second while some agent of interest exists.
func (a *boardApp) workingReadJob(now time.Time) (LaneJob, bool) {
	w := &a.working
	if w.unsupported || w.reading || now.Before(w.next) {
		return LaneJob{}, false
	}
	ids := a.workingIdentities()
	if len(ids) == 0 {
		return LaneJob{}, false
	}
	since := Obj()
	var list []any
	for _, id := range ids {
		list = append(list, id)
		if view := w.views[id]; view != nil && view.available && view.token != "" {
			since.Set(id, view.token)
		}
	}
	w.reading = true
	return LaneJob{work: func(core *Core) func(*boardApp) {
		value, err := core.APIWithin("working.read", Obj("identityIds", list, "since", since), 2*time.Second)
		return func(a *boardApp) {
			w := &a.working
			w.reading, w.next = false, time.Now().Add(workingReadEvery)
			if err != nil {
				// An older Core or a one-shot transport never answers it.
				w.unsupported = err.Code == "WORKING_SESSION_ONLY" || err.Code == "API_INPUT_INVALID"
				return
			}
			updates := parseWorkingRead(value)
			if updates == nil {
				return
			}
			if w.views == nil {
				w.views = map[string]*workingView{}
			}
			for id, update := range updates {
				view := w.views[id]
				if view == nil {
					view = &workingView{}
					w.views[id] = view
				}
				before := len(view.items)
				view.merge(update)
				a.workingChanged(id, view, update.reset || len(view.items) != before)
			}
		}
	}}, true
}

// workingChanged hands the view to the agent's conversations; a changed
// preamble rebuilds their transcripts.
func (a *boardApp) workingChanged(id string, view *workingView, items bool) {
	for key, session := range a.conversation.sessions {
		if key.agent != id {
			continue
		}
		session.working = view
		if items {
			session.stale = true
		}
	}
}

// workingTool is the agent's running tool, for its Agents row.
func (a *boardApp) workingToolOf(id string) *workingTool {
	if view := a.working.views[id]; view != nil && view.available {
		return view.tool
	}
	return nil
}

// workingStatus is the chat's bottom line for this agent, "" when it shows
// nothing: the running tool, or the turn itself while the agent works
// between tools. It keeps the board clock moving while shown.
func (a *boardApp) workingStatus(target OpsTarget, row *Object, session *convSession) string {
	if session == nil || session.working == nil || !session.working.available {
		return ""
	}
	var turn *uint64
	if id, ok := Str(row.Get("id")); ok && a.snapshot() != nil {
		if member := a.snapshot().Roster.Members[id]; member != nil && member.Activity.Phase == PhaseWorking {
			turn = member.Activity.SinceMS
		}
	}
	tool := session.working.tool
	if tool == nil && turn == nil {
		return ""
	}
	now := nowMS()
	motion := a.motionAllowed(target)
	if motion {
		a.clock.spins(now)
	} else {
		a.clock.changesAt(now - now%1000 + 1000)
	}
	return workingStatusText(tool, turn, now, motion, 1<<15)
}

// workingStatusFor is workingStatus for a conversation target.
func (a *boardApp) workingStatusFor(target OpsTarget) string {
	row := a.targetRow(target)
	id, ok := Str(row.Get("id"))
	if row == nil || !ok {
		return ""
	}
	return a.workingStatus(target, row, a.conversation.sessions[keyOf(a.viewerID(), id)])
}
