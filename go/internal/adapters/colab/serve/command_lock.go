package serve

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageops"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

const commandLockPath = local + "page-lock"

// CommandLock asks the running serve to lock blocks for an agent. The command
// has read the page and judged the locks on it: Seen lists the live ones that do
// not keep it from its blocks, and Release those of agents that are gone.
type CommandLock struct {
	Version int      `json:"version"`
	Page    string   `json:"pageId"`
	Holder  string   `json:"holder"`
	Name    string   `json:"name"`
	Blocks  []string `json:"blocks"`
	Seen    []string `json:"seen,omitempty"`
	Release []string `json:"release,omitempty"`
}

// CommandLocked answers it. Taken is false when nothing was done, because the
// page is another one by now: the command reads it again.
type CommandLocked struct {
	Taken    bool   `json:"taken"`
	Lock     string `json:"lockId,omitempty"`
	Revision string `json:"revision,omitempty"`
}

// LockBlocks returns nil when nothing was done.
func LockBlocks(ctx context.Context, root string, lock CommandLock) (*CommandLocked, error) {
	lock.Version = 1
	raw, err := json.Marshal(lock)
	if err != nil {
		return nil, err
	}
	code, reply, err := Post(ctx, root, commandLockPath, raw)
	if errors.Is(err, ErrNotServing) {
		return nil, nil
	}
	if err != nil { // locking again replaces a lock that was made
		return nil, err
	}
	var out CommandLocked
	if code != http.StatusOK || strict(reply, &out) != nil || !out.Taken {
		return nil, nil
	}
	return &out, nil
}

type lockTurn struct {
	pagestore.Together[waitingLock]
}

type waitingLock struct {
	ctx  context.Context
	lock CommandLock
	out  CommandLocked
}

func (s *Server) commandLock(ctx context.Context, raw []byte) (any, error) {
	w := &waitingLock{ctx: ctx}
	if strict(raw, &w.lock) != nil || w.lock.Version != 1 || !colabmodel.ValidGeneratedID(w.lock.Page) || w.lock.Holder == "" || len(w.lock.Blocks) == 0 {
		return nil, colabstore.ErrInvalid
	}
	turn, _ := s.commandLocks.LoadOrStore(w.lock.Page, &lockTurn{})
	turn.(*lockTurn).Do(w, s.lockTogether)
	return w.out, nil
}

// lockTogether locks for all commands that wait for one page, in one
// publication. Each is checked against the page and the locks before it.
func (s *Server) lockTogether(all []*waitingLock) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(all[0].ctx), time.Minute)
	defer cancel()
	id := all[0].lock.Page
	s.writer.Lock()
	defer s.writer.Unlock()
	made := map[*waitingLock]string{}
	_, revision, err := s.publishLockRecords(ctx, id, func(v *page.View) ([]page.Record, error) {
		clear(made)
		blocks, _ := v.Content["blocks"].(object)
		locks := v.EditLocks()
		var records []page.Record
		for _, w := range all {
			if w.ctx.Err() != nil || !lockFits(w.lock, blocks, locks) {
				continue
			}
			named := []any{}
			for _, block := range w.lock.Blocks {
				named = append(named, block)
			}
			lock := colabmodel.NewGeneratedID()
			more, err := v.LockRecordsAfter(locks, s.local.ID, w.lock.Release, object{"id": w.lock.Holder, "name": w.lock.Name}, object{"blocks": named}, lock)
			if err != nil || len(records)+len(more) > 32 {
				continue
			}
			for _, r := range more {
				same := func(old object) bool {
					return old["holder"].(object)["id"] == r.Value["holder"].(object)["id"]
				}
				records = append(slices.DeleteFunc(records, func(old page.Record) bool { return same(old.Value) }), r)
				locks = append(slices.DeleteFunc(slices.Clone(locks), same), r.Value)
			}
			made[w] = lock
		}
		return records, nil
	})
	if err != nil {
		return
	}
	if len(made) == 0 {
		return
	}
	s.combineTails(ctx, id)
	if now, err := s.owner.Store.Snapshot(ctx, s.owner.Key, id); err == nil {
		revision = now.Revision
	}
	for w, lock := range made {
		w.out = CommandLocked{Taken: true, Lock: lock, Revision: revision}
	}
}

// lockFits reports that the blocks are there and that no lock which the command
// has not seen is on one of them, around it or inside it.
func lockFits(want CommandLock, blocks object, locks []object) bool {
	ids := map[string]bool{}
	for _, block := range want.Blocks {
		if blocks[block] == nil {
			return false
		}
		ids[block] = true
	}
	for _, lock := range locks {
		if lock["released"] == true || lock["holder"].(object)["id"] == want.Holder || slices.Contains(want.Seen, lock["lockId"].(string)) {
			continue
		}
		if pageops.Clash(blocks, lock, ids) {
			return false
		}
	}
	return true
}
