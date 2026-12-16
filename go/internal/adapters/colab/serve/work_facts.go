package serve

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// workFacts answers POST /api/work-facts for the owner's page status. It
// applies Rust's ordered rules (work_index::computed_state) only where no
// pull request or owner-activity fact could change the answer: a block
// page with no linked pull request and no assigned agent. Anything else is
// reported unknown, never guessed; reading GitHub and agent activity is
// not ported yet.
func (s *Server) workFacts(ctx context.Context, body []byte) (any, error) {
	var req map[string]json.RawMessage
	if json.Unmarshal(body, &req) != nil {
		return nil, colabstore.ErrInvalid
	}
	var id string
	if json.Unmarshal(req["pageId"], &id) != nil || !colabmodel.ValidGeneratedID(id) {
		return nil, colabstore.ErrInvalid
	}
	c, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	var last any
	found := false
	for _, row := range c.Pages {
		if row.ID == id {
			found = true
			if row.Updated != nil {
				last = *row.Updated
			}
		}
	}
	if !found {
		return nil, colabstore.ErrDenied
	}
	now := time.Now().UnixMilli()
	unknown := object{"pageId": id, "known": false, "pulls": []any{}, "state": "unknown", "activity": nil, "asOfMs": now, "lastActivityAtMs": last}
	v, err := s.owner.Read(ctx, id)
	if err != nil {
		return nil, err
	}
	meta, _ := v.Content["meta"].(object)
	if meta["pageType"] != "blocks" {
		// HTML to-dos and sections need the page checker.
		return unknown, nil
	}
	content, err := json.Marshal(v.Content)
	if err != nil {
		return nil, err
	}
	if _, agent := meta["agent"]; agent || strings.Contains(string(content), "/pull/") {
		return unknown, nil
	}
	if !s.writer.TryLock() {
		return unknown, nil
	}
	states, err := s.owner.QuestionStates(ctx, v, true)
	s.writer.Unlock()
	if err != nil {
		return unknown, nil
	}
	blocks, _ := v.Content["blocks"].(object)
	done, total := 0, 0
	for _, todo := range v.TodoIDs() {
		block, _ := blocks[todo].(object)
		if _, deleted := block["deleted"]; deleted {
			continue
		}
		total++
		if props, _ := block["props"].(object); props["checked"] == true {
			done++
		}
	}
	blocked := false
	if b, ok := meta["blocked"].(string); ok && strings.TrimSpace(b) != "" {
		blocked = true
	}
	state := workState(done, total, blocked, openQuestions(states) > 0)
	out := object{"pageId": id, "known": true, "pulls": []any{}, "state": state, "activity": nil, "asOfMs": now, "lastActivityAtMs": last}
	if state == "needs-you" && !blocked {
		// The outline marks the questions; the page's own status is what
		// it would be without them.
		out["ownState"] = workState(done, total, blocked, false)
	}
	return out, nil
}

// workState is Rust's computed_state for a page with no pull request and
// no owner activity: done needs at least one to-do, all checked.
func workState(done, total int, blocked, needsYou bool) string {
	switch {
	case total > 0 && done == total:
		return "done"
	case blocked:
		return "blocked"
	case needsYou:
		return "needs-you"
	}
	return "discussing"
}
