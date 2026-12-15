package serve

import (
	"context"
	"encoding/json"
	"errors"
	"time"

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

func (s *Server) reclaim(ctx context.Context, id string) (HistoryRecovery, error) {
	out := HistoryRecovery{Page: id, At: uint64(time.Now().UnixMilli())}
	if !colabmodel.ValidGeneratedID(id) {
		return out, colabstore.ErrInvalid
	}
	s.writer.Lock()
	defer s.writer.Unlock()
	v, err := s.owner.Read(ctx, id)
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
