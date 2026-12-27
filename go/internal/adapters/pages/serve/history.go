package serve

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

const reclaimPath = local + "page-reclaim"

// HistoryRecovery reports one discarded content history.
type HistoryRecovery struct {
	Page   string `json:"page"`
	At     uint64 `json:"historyReclaimedAtMs"`
	Before int    `json:"beforeGzipBytes"`
	After  int    `json:"afterGzipBytes"`
	Freed  int    `json:"freedGzipBytes"`
}

// Reclaim discards one page's content history in the owner: the current
// page is rebuilt into a fresh checkpoint and the edits behind it are
// dropped. It reports when, and what that freed.
func Reclaim(ctx context.Context, root, exe, id string) (HistoryRecovery, error) {
	s, err := openOwner(ctx, root, exe, false)
	if errors.Is(err, colabstore.ErrAlreadyServing) {
		raw, err := json.Marshal(object{"version": 1, "page": id})
		if err != nil {
			return HistoryRecovery{}, err
		}
		code, data, err := Post(ctx, root, reclaimPath, raw)
		if err != nil {
			return HistoryRecovery{}, err
		}
		var reply HistoryRecovery
		switch {
		case code == 403:
			return reply, colabstore.ErrDenied
		case code == 409 && noHistory(data):
			return reply, page.ErrNoHistory
		case code != 200 || strict(data, &reply) != nil || reply.Page != id || reply.At == 0:
			return reply, ErrUnavailable
		}
		return reply, nil
	}
	if err != nil {
		return HistoryRecovery{}, err
	}
	defer s.release()
	return s.reclaim(ctx, id)
}

func noHistory(data []byte) bool {
	var refusal struct {
		Code string `json:"code"`
	}
	return json.Unmarshal(data, &refusal) == nil && refusal.Code == page.ErrNoHistory.Error()
}

func (s *Server) reclaim(ctx context.Context, id string) (HistoryRecovery, error) {
	out := HistoryRecovery{Page: id, At: uint64(time.Now().UnixMilli())}
	if !colabmodel.ValidGeneratedID(id) {
		return out, colabstore.ErrInvalid
	}
	s.writer.Lock()
	defer s.writer.Unlock()
	v, err := s.owner.ReadToWrite(ctx, id)
	if err != nil {
		return out, err
	}
	if out.Before, err = v.StoredGzipBytes(); err != nil {
		return out, err
	}
	if err := s.owner.DiscardHistory(ctx, v, s.local, out.At); err != nil {
		return out, err
	}
	// Open connections hold the discarded history: they catch up again.
	s.disconnect(id)
	// Measured after the commit: a failed read cannot undo the recovery.
	if v, err = s.owner.Read(ctx, id); err == nil {
		out.After, err = v.StoredGzipBytes()
	}
	out.Freed = max(out.Before-out.After, 0)
	return out, err
}

// A detached read has one bounded queue per object peer. Its ciphertext
// never changes the live subscription, cursors or credit window.
type attachmentHistory struct {
	id, revision string
	until        time.Time
	frames       []json.RawMessage
}

func (p *peer) historyRequest(ctx context.Context, sc scope, raw []byte) (object, error) {
	var req struct {
		Method string `json:"method"`
		ID     string `json:"historyId"`
		Epoch  string `json:"epoch"`
	}
	if p.reader != "" || !p.device.Owner || p.objects.bound != sc {
		return nil, objectchannel.ErrDenied
	}
	if strict(raw, &req) != nil || !colabmodel.ValidGeneratedID(req.ID) {
		return nil, objectchannel.ErrInvalid
	}
	m := &p.objects
	if m.history != nil && !time.Now().Before(m.history.until) {
		m.history = nil
	}
	s := p.server
	live, ok := colabmodel.Decimal(sc.Epoch, false)
	if !ok || (req.Method != "history" && req.Epoch != "") {
		return nil, objectchannel.ErrInvalid
	}
	switch req.Method {
	case "historycancel":
		if m.history != nil && req.ID == m.history.id {
			m.history = nil
		}
		return object{"result": "history-end"}, nil
	case "history":
		epoch, valid := colabmodel.Decimal(req.Epoch, false)
		if !valid || epoch >= live {
			return nil, objectchannel.ErrInvalid
		}
		if m.history != nil {
			return nil, objectchannel.ErrFull
		}
		h := &attachmentHistory{id: req.ID, until: time.Now().Add(time.Minute)}
		old, rev, err := s.owner.Store.OwnerHistory(ctx, s.owner.Key, p.device, sc.Page, live, epoch)
		if err != nil {
			return nil, objectchannel.ErrDenied
		}
		h.revision = rev
		left := 12 << 20
		collect := func(sc scope, kind string, fields object) error {
			data, err := encodeFrame(sc, kind, fields)
			if err != nil || len(data) > frameLimit-512 || len(data) > left || len(h.frames) >= 1024 {
				return objectchannel.ErrFull
			}
			left -= len(data)
			h.frames = append(h.frames, data)
			return nil
		}
		prior := sc
		prior.Epoch = req.Epoch
		if err = s.sendCatchup(ctx, prior, &colabstore.Bootstrap{Snapshot: old}, nil, old.Authority.Head.Revision, true, collect); err != nil {
			return nil, err
		}
		m.history = h
	case "historynext":
	default:
		return nil, objectchannel.ErrInvalid
	}
	h := m.history
	if h == nil || req.ID != h.id || len(h.frames) == 0 {
		return nil, objectchannel.ErrInvalid
	}
	if err := s.owner.Store.CheckHistoryRead(ctx, s.owner.Key, p.device, sc.Page, live, h.revision); err != nil || !time.Now().Before(h.until) {
		m.history = nil
		if errors.Is(err, colabstore.ErrDenied) {
			return nil, objectchannel.ErrDenied
		}
		return nil, objectchannel.ErrStale
	}
	frame := h.frames[0]
	h.frames[0] = nil
	h.frames = h.frames[1:]
	if len(h.frames) == 0 {
		m.history = nil
	}
	return object{"result": "history", "frame": frame, "more": len(h.frames) > 0}, nil
}
