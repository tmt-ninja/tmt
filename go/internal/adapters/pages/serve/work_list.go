package serve

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagecheck"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
)

// The browser refuses a whole list that has a longer release.
const releaseBytes = 128

const unchecked = "unchecked"

// workContent is what a page's content says of its work.
type workContent struct {
	done, total           int
	blocked, needs, pulls bool
	owner                 string
}

// workContentOf takes it from a read page. needs says that something waits for the reader.
func workContentOf(v *page.View, needs bool) workContent {
	meta, _ := v.Content["meta"].(object)
	blocks, _ := v.Content["blocks"].(object)
	reason, _ := meta["blocked"].(string)
	w := workContent{blocked: reason != "", needs: needs}
	w.owner, _ = pageschema.PageOwner(meta)["id"].(string)
	source, _ := v.Content["html"].(string)
	parts, err := pagecheck.WorkParts(source)
	if err != nil {
		w.pulls = true // nobody knows what it links
		return w
	}
	links, known := pagePulls(parts, blocks)
	w.pulls = !known || len(links) > 0
	w.done, w.total = workCounts(parts, blocks)
	return w
}

// answers are all that workState can say of this content, whatever the facts
// are that nobody knows here: those of its pull requests, and those of an owner
// that nobody has observed.
func (w workContent) answers(seen map[string]observation) []string {
	pulls := [][]*pullObservation{nil}
	if w.pulls {
		yes, no := true, false
		pulls = [][]*pullObservation{{nil}, {{State: "open"}}, {{State: "closed"}}, {{State: "merged", Released: &no}}, {{State: "merged", Released: &yes}}}
	}
	owners := []*observation{nil}
	if w.owner != "" {
		now, long := time.Now().UnixMilli(), uint64(1)
		owners = []*observation{{State: "waiting"}, {State: "idle"}, {State: "unknown"}, {State: "working", Observed: now}, {State: "working", Observed: now, Last: &long}}
		if known, ok := seen[w.owner]; ok {
			owners = []*observation{&known}
		}
	}
	var out []string
	for _, facts := range pulls {
		for _, owner := range owners {
			if state := workState(w.done, w.total, w.blocked, w.needs, facts, owner); !slices.Contains(out, state) {
				out = append(out, state)
			}
		}
	}
	return out
}

// status is the one answer that there can be, and unchecked when there are more.
func (w workContent) status(seen map[string]observation) string { return onlyAnswer(w.answers(seen)) }

func onlyAnswer(answers []string) string {
	if len(answers) == 1 {
		return answers[0]
	}
	return unchecked
}

func isKnown(status string) bool { return status != "" && status != "unknown" && status != unchecked }

// sawWork is what one read of the list saw, against the times that are kept.
type sawWork struct {
	kept  spacestore.WorkTimes
	began spacestore.WorkTimes
	ended []spacestore.WorkMark
}

// time is since when an item is so, if anybody knows. at is its page's last activity.
func (s *sawWork) time(item, kind string, is, known bool, at *int64) (int64, bool) {
	mark := spacestore.WorkMark{Item: item, Kind: kind}
	since, kept := s.kept[mark]
	switch {
	case !known || is && kept:
		return since, kept
	case is && at != nil:
		s.began[mark] = min(*at, time.Now().UnixMilli())
		return s.began[mark], true
	case kept:
		s.ended = append(s.ended, mark)
	}
	return 0, false
}

// WorkFields are what the owner's list says of a page beside its content.
type WorkFields struct {
	Status  string           `json:"status,omitempty"`
	Release string           `json:"release,omitempty"`
	Done    *int64           `json:"doneAtMs,omitempty"`
	Blocked *int64           `json:"blockedSinceMs,omitempty"`
	Parent  object           `json:"parent,omitempty"`
	Work    object           `json:"work,omitempty"`
	todos   map[string]int64 // since when a to-do is done
}

// decided says whether status is sure enough to begin or end the time of a done page.
func (s *sawWork) fields(row *spacestore.CatalogPage, w workContent, facts OrderFacts, status, release string, decided bool) WorkFields {
	out := WorkFields{Status: status, todos: map[string]int64{}}
	if len(release) <= releaseBytes && !strings.ContainsFunc(release, unicode.IsControl) {
		out.Release = release
	}
	if at, ok := s.time(row.ID, "done", status == "done", decided, row.Updated); ok {
		out.Done = &at
	}
	if at, ok := s.time(row.ID, "blocked", w.blocked, true, row.Updated); ok {
		out.Blocked = &at
	}
	for _, todo := range facts.Todos {
		if at, ok := s.time(row.ID+":"+todo.ID, "done", todo.Checked, true, row.Updated); ok {
			out.todos[todo.ID] = at
		}
	}
	return out
}

// gone drops the times of to-dos that a page, whose to-dos are all known, no longer has.
func (s *sawWork) gone(read map[string]pageDisplay) {
	for mark := range s.kept {
		id, block, todo := strings.Cut(mark.Item, ":")
		if known, ok := read[id]; todo && ok && len(known.summary) > 0 && known.order.All &&
			!slices.ContainsFunc(known.order.Todos, func(t orderTodo) bool { return t.ID == block }) {
			s.ended = append(s.ended, mark)
		}
	}
}

// stamp keeps what changed. A list that starts or ends during a write leaves it
// to the next one, and a write that fails takes nothing from this one.
func (s *Server) stamp(ctx context.Context, token string, saw *sawWork) {
	if len(saw.began)+len(saw.ended) > 0 && s.writer.TryLock() {
		defer s.writer.Unlock()
		_ = s.owner.Store.StampWork(ctx, token, saw.began, saw.ended)
	}
}

// AddWork puts the fields into a summary, which may be none, and leaves the given bytes as they are.
func AddWork(summary json.RawMessage, fields WorkFields) json.RawMessage {
	added, err := json.Marshal(fields)
	if err != nil {
		return summary
	}
	if len(fields.todos) > 0 {
		var row map[string]json.RawMessage
		var todos []map[string]json.RawMessage
		if json.Unmarshal(summary, &row) == nil && json.Unmarshal(row["todos"], &todos) == nil {
			for _, todo := range todos {
				var id string
				_ = json.Unmarshal(todo["id"], &id)
				if at, ok := fields.todos[id]; ok {
					todo["doneAtMs"], _ = json.Marshal(at)
				}
			}
			row["todos"], _ = json.Marshal(todos)
			if raw, err := json.Marshal(row); err == nil {
				summary = raw
			}
		}
	}
	switch {
	case len(summary) <= len("{}"):
		return added
	case len(added) <= len("{}"):
		return summary
	}
	return slices.Concat(summary[:len(summary)-1], []byte(","), added[1:])
}

// OfflineWork is what a list without a serve says: the status that the content
// alone gives, and the release and the times that are kept. It keeps nothing.
func OfflineWork(v *page.View, row spacestore.CatalogPage, kept spacestore.KeptStatus, times spacestore.WorkTimes) WorkFields {
	meta, _ := v.Content["meta"].(object)
	summary := blockSummary(v, v.TodoIDs(), nil, new(int))
	verified := !hasQuestions(v) // only a serve checks the answers
	if meta["pageType"] != "blocks" {
		summary = htmlSummary(v, nil)
		verified = verified && summary != nil
	}
	facts, waiting := factsOf(summary)
	w := workContentOf(v, waiting)
	status := w.status(nil)
	if w.needs = true; !verified && w.status(nil) != status {
		status = unchecked
	}
	row.Updated = nil // so that no time begins here
	saw := sawWork{kept: times, began: spacestore.WorkTimes{}}
	return saw.fields(&row, w, facts, status, kept.Release, isKnown(status) || !slices.Contains(w.answers(nil), "done"))
}

// ServedWork asks the serve for its list, and says what it has of each page
// at a revision. late says that a serve runs and gave no list, in time or at all.
func ServedWork(ctx context.Context, root string) (out map[[2]string]WorkFields, late bool) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out = map[[2]string]WorkFields{}
	var list struct{ Pages []spacestore.CatalogPage }
	code, raw, err := Post(ctx, root, ListPath, []byte(`{"work":true}`))
	if err != nil || code != 200 || json.Unmarshal(raw, &list) != nil {
		return out, !errors.Is(err, ErrNotServing)
	}
	for _, row := range list.Pages {
		var fields WorkFields
		var summary struct {
			Todos []struct {
				ID   string
				Done *int64 `json:"doneAtMs"`
			}
		}
		if json.Unmarshal(row.Summary, &fields) != nil || json.Unmarshal(row.Summary, &summary) != nil || fields.Status == "" {
			continue
		}
		fields.Parent, fields.Work, fields.todos = nil, nil, map[string]int64{}
		for _, todo := range summary.Todos {
			if todo.Done != nil {
				fields.todos[todo.ID] = *todo.Done
			}
		}
		out[[2]string{row.ID, row.Revision}] = fields
	}
	return out, false
}
