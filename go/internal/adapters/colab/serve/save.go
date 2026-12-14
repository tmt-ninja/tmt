package serve

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"unicode/utf8"
)

func digest(raw []byte) string { sum := sha256.Sum256(raw); return encode(sum[:]) }

func saveResult(op string, out *colabstore.Outcome) object {
	result := object{"operationId": op, "state": "absent"}
	if out != nil {
		result["state"] = out.Status
		if out.Revision != "" {
			result["revision"] = out.Revision
		}
		if out.Code != "" {
			result["code"] = out.Code
		}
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
	if pending && sc == f.scope {
		return p.send(f.scope, "saveresult", object{"operationId": f.Operation, "state": "pending"})
	}
	out, err := s.owner.Store.Recorded(ctx, f.Space, f.Page, f.Epoch, s.local.ID, f.Operation)
	if err != nil {
		return err
	}
	return p.send(f.scope, "saveresult", saveResult(f.Operation, out))
}

func (p *peer) save(ctx context.Context, f frame, raw []byte) error {
	s := p.server
	if !colabmodel.ValidGeneratedID(f.Operation) || !utf8.Valid(raw) || len(raw) > 2<<20 || digest(raw) != f.SourceHash {
		return colabstore.ErrInvalid
	}
	s.gate.Lock()
	if s.draining {
		s.gate.Unlock()
		return colabstore.ErrDenied
	}
	if _, pending := s.pending[f.Operation]; pending {
		s.gate.Unlock()
		return p.saveStatus(ctx, f)
	}
	s.pending[f.Operation] = f.scope
	s.admitted.Add(1)
	s.gate.Unlock()
	defer func() {
		s.gate.Lock()
		delete(s.pending, f.Operation)
		s.gate.Unlock()
		s.admitted.Done()
	}()
	if s.beforeSave != nil {
		s.beforeSave()
	}
	s.writer.Lock()
	defer s.writer.Unlock()
	old, err := s.owner.Store.Recorded(ctx, f.Space, f.Page, f.Epoch, s.local.ID, f.Operation)
	if err != nil {
		return err
	}
	if old != nil {
		return p.send(f.scope, "saveresult", saveResult(f.Operation, old))
	}
	view, err := s.owner.Read(ctx, f.Page)
	if err != nil {
		return err
	}
	source, ok := view.Content["html"].(string)
	if !ok || digest([]byte(source)) != f.BaseHash {
		return p.send(f.scope, "saveresult", object{"operationId": f.Operation, "state": "rejected", "code": "COLAB_STALE_BASE"})
	}
	pub, err := s.owner.PrepareContent(ctx, view, s.local, f.Operation, colabdecoder.ContentEdit{Source: string(raw)})
	if err != nil {
		return err
	}
	if pub == nil {
		return p.send(f.scope, "saveresult", object{"operationId": f.Operation, "state": "unchanged", "revision": view.Revision})
	}
	s.hub.Lock()
	defer s.hub.Unlock()
	epoch, _ := colabmodel.Decimal(f.Epoch, false)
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
	err = p.send(f.scope, "saveresult", saveResult(f.Operation, &out))
	if accepted == colabstore.New && out.Status == "committed" {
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
