package serve

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// summaryDetailsPage names the page of a summary details read, and whether
// it asks for the answer bindings too.
func summaryDetailsPage(path string) (string, bool, bool) {
	base, bindings := strings.CutSuffix(path, "/answer-bindings")
	rest, ok := strings.CutPrefix(base, "/api/pages/")
	if !ok {
		return "", false, false
	}
	id, ok := strings.CutSuffix(rest, "/summary-details")
	return id, bindings, ok && id != "" && !strings.Contains(id, "/")
}

// summaryDetails is the owner's display-only detail of one block page: its
// activity row and, on request, which form each counted or earlier answer
// was given for. A page whose details this owner cannot derive yet is
// unavailable, never an empty ready result.
func (s *Server) summaryDetails(ctx context.Context, id string, bindings bool) (any, error) {
	if !colabmodel.ValidGeneratedID(id) {
		return nil, colabstore.ErrInvalid
	}
	c, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	var fingerprint string
	found := false
	for _, row := range c.Pages {
		if row.ID == id {
			fingerprint, found = row.Fingerprint, true
		}
	}
	if !found || fingerprint == "" {
		return nil, colabstore.ErrDenied
	}
	unavailable := object{"pageId": id, "state": "unavailable"}
	// A fold reads committed state and never waits behind a write; only a
	// block page's answer bindings are recorded under the writer.
	v, err := s.owner.Read(ctx, id)
	if err != nil {
		return nil, err
	}
	meta, _ := v.Content["meta"].(object)
	_, shell := meta["shell"]
	if shell {
		return unavailable, nil
	}
	if !s.writer.TryLock() {
		return object{"pageId": id, "state": "pending"}, nil
	}
	defer s.writer.Unlock()
	states, err := s.owner.QuestionStates(ctx, v, true)
	if err != nil {
		return unavailable, nil
	}
	digest := sha256.Sum256([]byte(fingerprint))
	if meta["pageType"] != "blocks" {
		// An HTML page: its pending passages and readings from the same
		// projection as the list row. A registry owns the answer count.
		var registry []any
		if list, _ := meta["questions"].([]any); len(list) > 0 {
			registry = states
		}
		row, needs, readings, ok := htmlDetails(v, registry)
		if !ok {
			return unavailable, nil
		}
		ready := object{"pageId": id, "state": "ready", "fingerprint": hex.EncodeToString(digest[:]), "summary": row, "readings": readings, "needs": needs}
		if bindings && registry != nil {
			if list, err := s.answerBindings(ctx, v, states); err == nil && len(list) > 0 {
				ready["answerBindings"] = list
			}
		}
		return ready, nil
	}
	todos := v.TodoIDs()
	numbers := map[string]string{}
	if len(todos) > 0 {
		if numbers, err = s.owner.Store.TodoNumbers(ctx, s.owner.Key, id, todos); err != nil {
			return nil, err
		}
	}
	open := openQuestions(v, states)
	ready := object{"pageId": id, "state": "ready", "fingerprint": hex.EncodeToString(digest[:]),
		"summary": blockActivity(v, todos, numbers, open), "readings": []any{}, "needs": []any{}}
	if bindings {
		if list, err := s.answerBindings(ctx, v, states); err == nil && len(list) > 0 {
			ready["answerBindings"] = list
		}
	}
	return ready, nil
}

// answerBindings lists, for each question's counted and earlier answer, the
// form it was recorded against: its digest and prompt, or null when the
// answer was given before forms were recorded.
func (s *Server) answerBindings(ctx context.Context, v *page.View, states []any) ([]any, error) {
	recorded, err := s.owner.Store.AnswerForms(ctx, s.owner.Key, v.Conversations().PageID, v.Revision, nil)
	if err != nil {
		return nil, err
	}
	list := []any{}
	for _, item := range states {
		q, _ := item.(object)
		earlier, _ := q["earlierAnswer"].(object)
		for _, ref := range []any{q["answerRef"], earlier["answerRef"]} {
			r, _ := ref.(object)
			if r == nil {
				// The reference may be a typed value; read it through JSON.
				raw, _ := json.Marshal(ref)
				json.Unmarshal(raw, &r)
			}
			writer, _ := r["writer"].(string)
			message, _ := r["id"].(string)
			form, ok := recorded[colabstore.AnswerKey{Writer: writer, Message: message}]
			if writer == "" || message == "" || !ok || len(list) >= 100 {
				continue
			}
			if form == nil {
				list = append(list, []any{writer, message, nil, nil})
				continue
			}
			f, err := page.ParseForm([]byte(*form))
			if err != nil {
				continue
			}
			sum := sha256.Sum256([]byte(*form))
			list = append(list, []any{writer, message, hex.EncodeToString(sum[:]), f.Prompt})
		}
	}
	return list, nil
}
