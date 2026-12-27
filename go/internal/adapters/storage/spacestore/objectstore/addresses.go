package objectstore

import (
	"context"
	"encoding/hex"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/sharepage"
)

// AddressLimit counts open and ended addresses so retries cannot revive an old ID.
const AddressLimit = 64

var _ sharepage.Store = (*Store)(nil)

func (s *Store) Publish(ctx context.Context, p *pagerecord.Page, at uint64, parts map[string][]byte, hashes [][32]byte, list []pagerecord.Address, receipt string) error {
	if len(list) == 0 {
		return pagerecord.ErrDenied
	}
	return s.owner(ctx, nil, func(t *tx) error {
		if now := t.standing(); now.State != pagerecord.Staged || now.Receipt != receipt {
			return pagerecord.ErrPageTaken
		}
		if err := s.create(t, p, at, parts, nil); err != nil {
			return err
		}
		return s.add(t, hashes, list)
	})
}

func (s *Store) MakeAddresses(ctx context.Context, hashes [][32]byte, list []pagerecord.Address) error {
	return s.owner(ctx, nil, func(t *tx) error {
		if !t.exists() || len(t.query("SELECT 1 FROM page WHERE id=?", s.id)) != 1 {
			return pagerecord.ErrNoPage
		}
		if t.frozen() {
			return pagerecord.ErrFrozen
		}
		return s.add(t, hashes, list)
	})
}

func (s *Store) add(t *tx, hashes [][32]byte, list []pagerecord.Address) error {
	if len(hashes) != len(list) {
		return pagerecord.ErrDenied
	}
	for i, a := range list {
		if a.Page != s.id || a.ID == "" || a.Kind != pagerecord.BrowserAddress && a.Kind != pagerecord.MCPAddress && a.Kind != pagerecord.PersonAddress {
			return pagerecord.ErrDenied
		}
		hash := hex.EncodeToString(hashes[i][:])
		t.query("INSERT OR IGNORE INTO addresses VALUES(?,?,?,?,?,?,0)", a.ID, hash, a.Kind, a.Edit, a.Name, a.Made)
		if len(t.query("SELECT 1 FROM addresses WHERE id=? AND hash=? AND kind=? AND edit=? AND name=?", a.ID, hash, a.Kind, a.Edit, a.Name)) != 1 {
			return pagerecord.ErrAddressTaken
		}
	}
	if len(t.query("SELECT 1 FROM addresses LIMIT 1 OFFSET ?", AddressLimit)) != 0 {
		return ErrCapacity
	}
	return nil
}

func (s *Store) EndAddresses(ctx context.Context, id, page string, now uint64) (ended []string, err error) {
	err = s.owner(ctx, nil, func(t *tx) error {
		if id == "" && page == "" || page != "" && page != s.id || !t.exists() {
			return nil
		}
		if now == 0 {
			return pagerecord.ErrDenied
		}
		for _, r := range t.query("UPDATE addresses SET ended=? WHERE ended=0 AND (?2='' OR id=?2) RETURNING id", now, id) {
			ended = append(ended, r[0])
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ended, nil
}

func (s *Store) Addresses(ctx context.Context) ([]pagerecord.Address, error) {
	return s.addresses(ctx, "1")
}

func (s *Store) FindAddress(ctx context.Context, page string, hash [32]byte, kind string) (pagerecord.Address, error) {
	if page != s.id {
		return pagerecord.Address{}, pagerecord.ErrDenied
	}
	return s.one(ctx, "hash=? AND kind=?", hex.EncodeToString(hash[:]), kind)
}

func (s *Store) OpenAddress(ctx context.Context, id string) (pagerecord.Address, error) {
	return s.one(ctx, "id=?", id)
}

func (s *Store) one(ctx context.Context, where string, args ...any) (pagerecord.Address, error) {
	list, err := s.addresses(ctx, "ended=0 AND "+where, args...)
	if err != nil {
		return pagerecord.Address{}, err
	}
	if len(list) != 1 {
		return pagerecord.Address{}, pagerecord.ErrDenied
	}
	return list[0], nil
}

func (s *Store) addresses(ctx context.Context, where string, args ...any) (list []pagerecord.Address, err error) {
	err = s.run(ctx, nil, func(t *tx) error {
		if !t.exists() {
			return nil
		}
		for _, r := range t.query("SELECT id,kind,edit,name,made,ended FROM addresses WHERE "+where+" ORDER BY made,id", args...) {
			list = append(list, pagerecord.Address{ID: r[0], Page: s.id, Kind: r[1], Edit: r[2] == "1", Name: r[3], Made: t.number(r[4]), Ended: t.number(r[5])})
		}
		return nil
	})
	return
}
