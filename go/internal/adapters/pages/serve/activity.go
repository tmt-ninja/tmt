package serve

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
)

type pageDisplay struct {
	revision, id, title string
	links               workLinks
	summary             json.RawMessage
	order               OrderFacts
	work                workContent
}
type observation struct {
	State    string  `json:"state"`
	Last     *uint64 `json:"lastActivityMs"`
	Observed int64   `json:"observedAtMs"`
	cursor   uint64
}

type failedRead struct {
	revision string
	at       time.Time
}

// retryAfter is how long the lists leave failed pages alone after a slow failure.
const retryAfter = 30 * time.Second

type activityCache struct {
	// The list fold publishes an immutable snapshot under mu.
	pages map[string]pageDisplay
	// reading is held by the one list that reads pages. It keeps in failed the
	// pages that could not be read, and tries none of them again before retry.
	reading sync.Mutex
	failed  map[string]failedRead
	retry   time.Time
	topics  map[string]pageTopics
	refresh sync.Mutex
	mu      sync.Mutex
	rows    map[string]observation
}

func (s *Server) workActivity(ctx context.Context, device spacestore.DeviceContext, raw []byte) (object, error) {
	var req struct {
		Owners []string `json:"owners"`
	}
	if strict(raw, &req) != nil || req.Owners == nil || len(req.Owners) > 256 {
		return nil, spacestore.ErrInvalid
	}
	for _, id := range req.Owners {
		if id == "" || len(id) > 128 {
			return nil, spacestore.ErrInvalid
		}
	}
	catalog, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	// Only IDs already observed in a verified fold at this content revision
	// are eligible. A browser cannot use the route as a directory search.
	named := map[string]bool{}
	s.activity.mu.Lock()
	for _, p := range catalog.Pages {
		if entry, ok := s.activity.pages[p.ID]; ok && !p.Archived && entry.revision == p.Revision && entry.id != "" {
			named[entry.id] = true
		}
	}
	s.activity.mu.Unlock()
	ids := slices.DeleteFunc(req.Owners, func(id string) bool { return !named[id] })
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) > 0 && s.waitForActivity(ctx, ids) {
		s.refreshActivity(ctx, ids)
		s.activity.refresh.Unlock()
	}
	if err := s.owner.Store.AdmitDevice(ctx, s.owner.Key, device, pagemodel.SpaceScopePage, 0); err != nil {
		return nil, err
	}
	rows := map[string]observation{}
	s.activity.mu.Lock()
	defer s.activity.mu.Unlock()
	for _, id := range ids {
		if row, ok := s.activity.rows[id]; ok {
			rows[id] = row
		}
	}
	return object{"owners": rows}, nil
}

func (s *Server) coreAPI(ctx context.Context, operation string, input object, target any) bool {
	ok, _ := callCore(ctx, s.core, operation, input, target, 64<<10)
	return ok
}

func callCore(ctx context.Context, core, operation string, input object, target any, limit int) (bool, string) {
	raw, err := json.Marshal(object{"version": 1, "operation": operation, "input": input})
	if err != nil || ctx.Err() != nil {
		return false, ""
	}
	out, failure := invoke.Run(invoke.Request{Program: core, Args: []string{"api"}, Input: raw, Deadline: time.Now().Add(5 * time.Second), MaxStreamBytes: limit}, func() bool { return ctx.Err() != nil })
	if failure != nil {
		return false, ""
	}
	var result struct{ Error *struct{ Code string } }
	if json.Unmarshal(out.Stdout, &result) != nil {
		return false, ""
	}
	if result.Error != nil {
		return false, result.Error.Code
	}
	return out.Status.Success() && json.Unmarshal(out.Stdout, target) == nil, ""
}

// waitForActivity takes the refresh lock. While another caller has it, this one
// uses what is retained, and waits only for an owner that nobody has observed:
// a caller that went away, as a tab that reads its list again does, retains nothing.
func (s *Server) waitForActivity(ctx context.Context, ids []string) bool {
	if s.activity.refresh.TryLock() {
		return true
	}
	observed := func() bool {
		s.activity.mu.Lock()
		defer s.activity.mu.Unlock()
		return !slices.ContainsFunc(ids, func(id string) bool { _, ok := s.activity.rows[id]; return !ok })
	}
	for !observed() {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(20 * time.Millisecond):
		}
		if s.activity.refresh.TryLock() {
			if !observed() {
				return true
			}
			// The caller before this one has just observed them all.
			s.activity.refresh.Unlock()
		}
	}
	return false
}

// Never change the observation time on cursor hits or failed reads. An
// overlapping caller can read retained results while Core is responding.
func (s *Server) refreshActivity(ctx context.Context, ids []string) {
	var current struct{ Cursor *uint64 }
	if !s.coreAPI(ctx, "changes.cursor", object{}, &current) || current.Cursor == nil {
		return
	}
	a := &s.activity
	a.mu.Lock()
	stale := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { row, ok := a.rows[id]; return ok && row.cursor == *current.Cursor })
	a.mu.Unlock()
	var reply struct {
		Identities []struct {
			ID      string
			Found   bool
			Session struct {
				Activity struct {
					State string
					Last  json.RawMessage `json:"lastActivityMs"`
				}
			}
		}
	}
	if len(stale) == 0 || !s.coreAPI(ctx, "identities.status", object{"identityIds": stale}, &reply) {
		return
	}
	now := time.Now().UnixMilli()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.rows == nil {
		a.rows = map[string]observation{}
	}
	for _, r := range reply.Identities {
		if !r.Found || !slices.Contains(stale, r.ID) {
			continue
		}
		if _, ok := a.rows[r.ID]; !ok && len(a.rows) >= 1024 {
			continue
		}
		act := r.Session.Activity
		switch act.State {
		case "unknown", "working", "idle", "waiting", "ended":
			var last uint64
			row := observation{State: act.State, Observed: now, cursor: *current.Cursor}
			if string(act.Last) != "null" && json.Unmarshal(act.Last, &last) == nil {
				row.Last = &last
			}
			a.rows[r.ID] = row
		}
	}
}
