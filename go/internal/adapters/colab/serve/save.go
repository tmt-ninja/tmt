package serve

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"unicode/utf8"
)

func digest(raw []byte) string { sum := sha256.Sum256(raw); return encode(sum[:]) }

func (p *peer) saveResult(f frame, out *colabstore.Outcome) object {
	op := f.Operation
	result := object{"operationId": op, "state": "absent"}
	if out != nil {
		result["state"] = out.Status
		if out.Revision != "" {
			result["revision"] = out.Revision
		}
		if p.commitPosition && (f.Type == "blocks" || f.Type == "savestatus") && out.Status == "committed" && out.Position != nil {
			result["appliedThrough"] = object{"streamId": out.Key.StreamID, "seq": out.Position.Seq}
		}
		if out.Code != "" {
			result["code"] = out.Code
		}
	}
	return result
}

type pendingSave struct {
	scope
	entries []object // nil except for createBatch, append-only under gate
}

func (save pendingSave) result(op string) object {
	result := object{"operationId": op, "state": "pending"}
	if save.entries != nil {
		result["state"] = "running"
		result["entries"] = save.entries
		result["nextIndex"] = len(save.entries)
	}
	return result
}

func (p *peer) saveStatus(ctx context.Context, f frame) error {
	s := p.server
	if !colabmodel.ValidGeneratedID(f.Operation) {
		return colabstore.ErrInvalid
	}
	s.gate.Lock()
	sc, pending := s.pending[f.Operation]
	s.gate.Unlock()
	if pending && sc.scope == f.scope {
		return p.send(f.scope, "saveresult", sc.result(f.Operation))
	}
	out, err := s.owner.Store.Recorded(ctx, f.Space, f.Page, f.Epoch, s.local.ID, f.Operation)
	if err != nil {
		return err
	}
	result := p.saveResult(f, out)
	child := childID(f.Space, f.Operation)
	catalog, err := s.Catalog(ctx)
	if err != nil {
		return err
	}
	for _, row := range catalog.Pages {
		if row.ID == child {
			result["childPage"] = child
			break
		}
	}
	return p.send(f.scope, "saveresult", result)
}

func (p *peer) save(ctx context.Context, f frame, raw []byte) error {
	if !utf8.Valid(raw) || len(raw) > 2<<20 || digest(raw) != f.SourceHash {
		return colabstore.ErrInvalid
	}
	return p.publish(ctx, f, colabdecoder.ContentEdit{Source: string(raw)})
}

// Browser saves and structured mutations use the same owner writer, durable
// operation lookup, drain admission and final device check.
func (p *peer) publish(ctx context.Context, f frame, edit colabdecoder.ContentEdit) error {
	if !colabmodel.ValidGeneratedID(f.Operation) {
		return colabstore.ErrInvalid
	}
	s := p.server
	reply := func(result object) error { return p.send(f.scope, f.Type+"result", result) }
	s.gate.Lock()
	if s.draining {
		s.gate.Unlock()
		return colabstore.ErrDenied
	}
	if sc, pending := s.pending[f.Operation]; pending {
		s.gate.Unlock()
		if sc.scope != f.scope {
			return colabstore.ErrConflict
		}
		return reply(sc.result(f.Operation))
	}
	pending := pendingSave{scope: f.scope}
	if f.Type == "work" && f.Action == "subpage.createBatch" {
		pending.entries = []object{}
	}
	s.pending[f.Operation] = pending
	s.admitted.Add(1)
	s.gate.Unlock()
	defer func() {
		s.gate.Lock()
		delete(s.pending, f.Operation)
		s.gate.Unlock()
		s.admitted.Done()
	}()
	s.writer.Lock()
	defer s.writer.Unlock()
	if f.Type == "work" && (f.Action == "subpage.createBatch" || f.Action == "subpage.create") {
		return p.createSubpages(ctx, f, edit.Structured["body"].(object), reply)
	}
	return p.publishLocked(ctx, f, edit, reply)
}

func (p *peer) publishLocked(ctx context.Context, f frame, edit colabdecoder.ContentEdit, reply func(object) error) error {
	s := p.server
	reject := func(code string) error {
		return reply(object{"operationId": f.Operation, "state": "rejected", "code": code})
	}
	epoch, _ := colabmodel.Decimal(f.Epoch, false)
	if err := s.owner.Store.AdmitDevice(ctx, s.owner.Key, p.device, f.Page, epoch); err != nil {
		return err
	}
	old, err := s.owner.Store.Recorded(ctx, f.Space, f.Page, f.Epoch, s.local.ID, f.Operation)
	if err != nil {
		return err
	}
	if old != nil {
		return reply(p.saveResult(f, old))
	}
	view, err := s.owner.Read(ctx, f.Page)
	if err != nil {
		return err
	}
	if f.Type == "work" && f.Action == "subpage.attach" {
		child, _ := edit.Structured["body"].(object)["pageId"].(string)
		graph, err := s.workGraph(ctx)
		if err != nil {
			return err
		}
		if !graph.canAttach(f.Page, child, false) {
			return reject("COLAB_INVALID")
		}
	}
	if f.Type == "save" {
		source, ok := view.Content["html"].(string)
		if !ok || digest([]byte(source)) != f.BaseHash {
			return reject("COLAB_STALE_BASE")
		}
	} else {
		if f.Type == "metadata" && f.Expected != view.Revision {
			return reject("COLAB_STALE_BASE")
		}
		if err := s.resolveSelection(ctx, f.Action, edit.Structured["body"].(object)); err != nil {
			return reject(err.Error())
		}
		attribute(edit.Structured, s.local.ID)
	}
	if f.Type == "blocks" {
		edit.Receipt = &colabschema.BlockReceipt{}
	}
	var removed TemplateRow
	if f.Action == "template.clear" {
		mark, err := view.Template()
		if err != nil {
			return reject("COLAB_TEMPLATE_UNKNOWN")
		}
		removed = TemplateRow{ID: f.Page, Name: mark.Name}
	}
	pub, err := s.owner.PrepareContent(ctx, view, s.local, f.Operation, edit)
	if err != nil {
		if errors.Is(err, page.ErrTeamTaken) {
			return reject("COLAB_TEAM_TAKEN")
		}
		if errors.Is(err, colabdecoder.ErrInvalidInput) || errors.Is(err, page.ErrInvalid) || errors.Is(err, colabschema.ErrInvalid) {
			return reject("COLAB_INVALID")
		}
		return reject("COLAB_UNAVAILABLE")
	}
	if pub == nil {
		result := object{"operationId": f.Operation, "state": "unchanged", "revision": view.Revision}
		if edit.Receipt != nil {
			result["receipt"] = edit.Receipt
		}
		return reply(result)
	}
	committed := false
	if removed.ID != "" {
		// Apply the settings change after releasing the broadcast lock. A
		// failure leaves a gone default and cannot undo a durable commit.
		defer func() {
			if committed {
				_, _ = SetDefaultTemplate(ctx, s.root, removed, true)
			}
		}()
	}
	s.hub.Lock()
	defer s.hub.Unlock()
	if err = s.owner.Store.AdmitDevice(ctx, s.owner.Key, p.device, f.Page, epoch); err != nil {
		return err
	}
	data, accepted, err := s.owner.Commit(ctx, pub)
	if err != nil {
		return err
	}
	var out colabstore.Outcome
	if json.Unmarshal(data, &out) != nil {
		return colabstore.ErrInvalid
	}
	result := p.saveResult(f, &out)
	if edit.Receipt != nil && out.Status == "committed" {
		result["receipt"] = edit.Receipt
	}
	err = reply(result)
	if accepted == colabstore.New && out.Status == "committed" {
		committed = true
		s.announce(ctx, pub.Manifest())
	}
	return err
}

// Announce only the committed interval, including the writer certificate
// needed by tabs that have never seen this root's CLI device.
func (s *Server) announce(ctx context.Context, m colabmodel.Manifest) {
	sc := scope{m.SpaceID, m.PageID, m.Epoch}
	snap, err := s.owner.Store.Snapshot(ctx, s.owner.Key, m.PageID)
	if err != nil || snap.Devices[m.StreamID] == nil || snap.Streams[m.StreamID] == nil {
		s.disconnect(sc.Page)
		return
	}
	raw, err := snap.Devices[m.StreamID].JSON()
	if err != nil {
		s.disconnect(sc.Page)
		return
	}
	chains := []object{{"deviceId": m.StreamID, "chain": encode(raw)}}
	entries := m.Entries
	for _, e := range snap.Streams[m.StreamID].Updates {
		if len(entries) > 0 && entries[0].Seq == number(e.Sequence) && entries[0].EnvelopeHash == encode(e.Hash[:]) {
			s.broadcast(ctx, sc, e, chains)
			entries = entries[1:]
		}
	}
	if len(entries) != 0 {
		s.disconnect(sc.Page)
	}
}
func (s *Server) disconnect(page string) {
	for p := range s.peers {
		if p.scope.Page == page {
			p.conn.CloseNow()
		}
	}
}
