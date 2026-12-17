package ops

import (
	"fmt"
	"strings"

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
