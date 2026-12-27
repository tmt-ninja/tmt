package serve

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageops"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// A command hands its block batch to the running serve, which makes it through
// the page's one owner. Commands that wait for the same page take one turn: each
// change is checked and stored by itself, and one write-back signs them all.
// Commands that each prepared the whole page sent each other back to the start
// instead (#9252).

const commandEditPath = local + "page-edit"

// CommandEdit is one block batch. Its ops may still name blocks by reference.
type CommandEdit struct {
	Version int    `json:"version"`
	Page    string `json:"pageId"`
	// Agent is the name to show. Holder is the agent whose locks have to hold the
	// blocks, and NeedsLock says that the caller is one.
	Agent     string `json:"agent,omitempty"`
	Holder    string `json:"holder,omitempty"`
	NeedsLock bool   `json:"needsLock,omitempty"`
	Ops       []any  `json:"ops"`
}

// CommandEdited answers it. Taken is false when nothing was done: the caller
// then prepares the batch itself, and gets the refusal with its reason there.
type CommandEdited struct {
	Taken   bool                     `json:"taken"`
	Outcome colabstore.Outcome       `json:"outcome,omitzero"`
	Receipt colabschema.BlockReceipt `json:"receipt,omitzero"`
	// Release lists the caller's locks, and Released is the operation that
	// released them, if that was confirmed.
	Release  []string `json:"release,omitempty"`
	Released string   `json:"released,omitempty"`
	// Unsigned says that the change is stored, and could not be written back yet.
	Unsigned bool `json:"unsigned,omitempty"`
}

// ErrUncertain reports a request that reached the serve and got no answer.
var ErrUncertain = errors.New("COLAB_OUTCOME_UNKNOWN: Colab stopped before it answered, so the change may be on the page. Read the page before you run the command again.")

// errStillUnsigned reports a change that is stored and is not in the signed history.
var errStillUnsigned = errors.New("COLAB_OUTCOME_UNKNOWN: The change is saved. Colab could not add it to the page's signed history yet and tries again by itself. Do not repeat the change.")

// EditBlocks asks the running serve to make a block batch. It returns nil when
// nothing was done and the caller has to do it.
func EditBlocks(ctx context.Context, root string, edit CommandEdit) (*CommandEdited, error) {
	edit.Version = 1
	raw, err := json.Marshal(edit)
	if err != nil {
		return nil, err
	}
	code, reply, err := Post(ctx, root, commandEditPath, raw)
	if errors.Is(err, ErrNotServing) {
		return nil, nil
	}
	if errors.Is(err, ErrBusy) {
		return nil, err
	}
	if err != nil {
		return nil, ErrUncertain
	}
	if code != http.StatusOK { // also a serve from before this path
		return nil, nil
	}
	var out CommandEdited
	d := json.NewDecoder(bytes.NewReader(reply))
	d.UseNumber()
	if d.Decode(&out) != nil {
		return nil, ErrUncertain
	}
	if !out.Taken {
		return nil, nil
	}
	if out.Unsigned {
		return nil, errStillUnsigned
	}
	return &out, nil
}

type commandTurn struct {
	colabpage.Together[waitingEdit]
}

type waitingEdit struct {
	ctx  context.Context
	edit CommandEdit
	out  CommandEdited
}

func (s *Server) commandEdit(ctx context.Context, raw []byte) (any, error) {
	w := &waitingEdit{ctx: ctx}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	d.UseNumber()
	if d.Decode(&w.edit) != nil || w.edit.Version != 1 || !colabmodel.ValidGeneratedID(w.edit.Page) || len(w.edit.Ops) == 0 || w.edit.Agent != "" && !colabschema.ValidMetaValue("publisherAgent", w.edit.Agent) {
		return nil, colabstore.ErrInvalid
	}
	if slices.ContainsFunc(w.edit.Ops, func(op any) bool { _, ok := op.(object); return !ok }) {
		return nil, colabstore.ErrInvalid
	}
	if s.owner.Pages == nil {
		return w.out, nil
	}
	one, _ := s.commandEdits.LoadOrStore(w.edit.Page, &commandTurn{})
	turn := one.(*commandTurn)
	turn.Do(w, func(all []*waitingEdit) { s.editTogether(turn, all) })
	return w.out, nil
}

// editTogether makes the changes of the commands that wait for one page.
func (s *Server) editTogether(turn *commandTurn, all []*waitingEdit) {
	// One caller works for all of them, and may leave.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(all[0].ctx), time.Minute)
	defer cancel()
	id := all[0].edit.Page
	// Locks and other commands' edits wait, so what is checked here still holds
	// when the change is stored.
	s.writer.Lock()
	defer s.writer.Unlock()
	before := s.owner.Pages.LastWritten(id)
	stored, err := s.storeEdits(ctx, id, turn, all)
	if err != nil {
		s.owner.Pages.Report(&pageowner.Problem{Page: id, Err: err})
	}
	if len(stored) == 0 {
		s.combineTails(ctx, id) // the turn before may have left it
		return
	}
	if err = s.owner.WriteBack(ctx, id); err != nil {
		s.owner.Pages.Report(&pageowner.Problem{Page: id, Err: err})
		for _, w := range stored {
			w.out.Unsigned = true
		}
		return
	}
	s.releaseEdited(ctx, id, stored)
	s.hub.Lock()
	s.announceWritten(ctx)
	s.hub.Unlock()
	if turn.Waiting() == 0 { // else the next turn does it, and moves the page on anyway
		s.combineTails(ctx, id)
	}
	var out colabstore.Outcome
	if wrote := s.owner.Pages.LastWritten(id); wrote != nil && wrote != before {
		out = *wrote
	}
	// Combining moved the page on. This is the revision that a next command sees.
	if now, err := s.owner.Store.Snapshot(ctx, s.owner.Key, id); err == nil {
		out.Revision = now.Revision
	}
	for _, w := range stored {
		status := w.out.Outcome.Status
		w.out.Outcome = out
		w.out.Outcome.Status = status
	}
}

// storeEdits checks and stores each change by itself, in the order they came,
// and returns those that are stored. The others are left to their callers. It
// also takes commands that come while it works, up to a limit, so that they do
// not wait for a write-back of their own.
func (s *Server) storeEdits(ctx context.Context, id string, turn *commandTurn, all []*waitingEdit) (stored []*waitingEdit, err error) {
	v, err := s.owner.Read(ctx, id)
	if err != nil {
		return nil, nil // the caller reads it too, and says why it cannot
	}
	owner, err := s.owner.Pages.Open(ctx, id, time.Now())
	if err != nil {
		return nil, nil
	}
	if err = owner.Admit(ctx, s.local.ID); err != nil {
		return nil, err
	}
	content, _ := v.Content["blocks"].(object)
	locks := v.EditLocks()
	for n := 0; n < len(all); n++ {
		if n == len(all)-1 && len(all) < 64 {
			all = append(all, turn.Take()...)
		}
		w := all[n]
		if w.ctx.Err() != nil {
			continue
		}
		now, base := owner.View()
		blocks := maps.Clone(content) // deleted ones too
		maps.Copy(blocks, now.Blocks)
		if pageops.ResolveOps(id, blocks, w.edit.Ops) != nil {
			continue
		}
		var release []string
		if w.edit.NeedsLock {
			held := false
			if release, _, held = pageops.Locked(locks, w.edit.Holder, blocks, w.edit.Ops, nil); !held || w.edit.Holder == "" {
				continue
			}
		}
		sub, joined, err := owner.JoinCommand(ctx, s.local.ID, w.edit.Agent, commandWriter(s.local.ID), uint64(time.Now().UnixMilli()))
		if err != nil {
			return stored, err
		}
		change := colabschema.PageChange{Number: joined.Last + 1, Base: base, Ops: []colabschema.PageOp{{Edit: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": w.edit.Ops}}}}}
		done, receipt, err := owner.Edit(ctx, sub, change, s.attribution())
		owner.Leave(sub)
		if err != nil {
			continue
		}
		w.out = CommandEdited{Taken: true, Receipt: receipt, Release: release, Outcome: colabstore.Outcome{Status: "committed"}}
		if len(done.Ops) == 0 {
			w.out.Outcome.Status = "unchanged"
		}
		stored = append(stored, w)
	}
	return stored, nil
}

// releaseEdited releases the locks of all these changes at once. A caller whose
// release is not confirmed does it itself.
func (s *Server) releaseEdited(ctx context.Context, id string, stored []*waitingEdit) {
	var ids []string
	for _, w := range stored {
		ids = append(ids, w.out.Release...)
	}
	if len(ids) == 0 {
		return
	}
	operation, _, err := s.publishLockRecords(ctx, id, func(v *page.View) ([]page.Record, error) {
		return v.LockRecords(s.local.ID, ids, nil, nil, "")
	})
	if err != nil {
		return
	}
	for _, w := range stored {
		if len(w.out.Release) > 0 {
			w.out.Released = operation
		}
	}
}

// publishLockRecords publishes what choose selects on the newest page, and
// returns the page's revision after it. It needs the write lock.
func (s *Server) publishLockRecords(ctx context.Context, id string, choose func(*page.View) ([]page.Record, error)) (operation, revision string, err error) {
	for try := 0; ; try++ {
		v, err := s.owner.Read(ctx, id)
		if err != nil {
			return "", "", err
		}
		records, err := choose(v)
		if err != nil {
			return "", "", err
		}
		operation := colabmodel.NewGeneratedID()
		if len(records) == 0 {
			return operation, v.Revision, nil
		}
		p, err := s.owner.PrepareOwn(ctx, v, s.local, operation, records)
		if err != nil {
			return "", "", err
		}
		if p == nil {
			return operation, v.Revision, nil
		}
		raw, _, err := s.owner.Commit(ctx, p)
		if err != nil {
			return "", "", err
		}
		var out colabstore.Outcome
		if err = json.Unmarshal(raw, &out); err != nil {
			return "", "", err
		}
		if out.Code == "COLAB_STALE_BASE" && try < 5 { // a comment landed in between
			continue
		}
		if out.Status != "committed" {
			return "", "", colabstore.ErrConflict
		}
		s.hub.Lock()
		s.announce(ctx, p)
		s.hub.Unlock()
		return operation, out.Revision, nil
	}
}

// commandWriter names the one writer of a machine's commands in the page store.
// Pages have this name stored, so it stays as it was first made.
func commandWriter(device string) string {
	sum := sha256.Sum256([]byte("tmt-colab-share-person-v1:" + device + ":command"))
	sum[6], sum[8] = sum[6]&15|64, sum[8]&63|128
	raw := hex.EncodeToString(sum[:16])
	return raw[:8] + "-" + raw[8:12] + "-" + raw[12:16] + "-" + raw[16:20] + "-" + raw[20:]
}
