package objectchannel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"strings"

	model "github.com/tmt-ninja/tmt/go/internal/colabmodel"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
)

const (
	shortAge   = 10 * 60 * 1000
	startedAge = 25 * 60 * 60 * 1000
)

func aged(now, then, age uint64) bool { return now >= then && now-then >= age }

type Pending struct {
	Slot      string `json:"slot"`
	Page      string `json:"page"`
	Filename  string `json:"filename"`
	CreatedMS uint64 `json:"createdMs"`
	State     string `json:"state"`
}

func (s *Slots) Pending() ([]Pending, error) {
	ids, err := s.ids()
	if err != nil {
		return nil, err
	}
	out := []Pending{}
	for _, id := range ids {
		x, err := s.load(id)
		if err != nil {
			return nil, err
		}
		state := "unsealed"
		switch {
		case x.Done != nil && x.repairPending():
			state = "pendingRepair"
		case x.Done != nil:
			continue
		case x.Sealed != nil:
			state = "sealed"
		}
		out = append(out, Pending{id, x.Page, x.Filename, x.Created, state})
	}
	slices.SortStableFunc(out, func(a, b Pending) int {
		if a.CreatedMS < b.CreatedMS {
			return -1
		}
		if a.CreatedMS > b.CreatedMS {
			return 1
		}
		return 0
	})
	return out, nil
}

// Discard can release only this local writer's staging. It does not
// require the stale source revision to become current again.
func discardTarget(page Page) Target {
	return Target{Current: func(ctx context.Context, d model.AttachmentDescriptor, _ string) error {
		cut, err := page.Capture(ctx, d.Page)
		if err != nil {
			return err
		}
		w := cut.Writer.Context
		if d.Source.Kind != "document" || d.AuthorDevice != w.AuthorDevice || d.Space != w.Space || d.Page != w.Page {
			return ErrDenied
		}
		return nil
	}}
}

func discard(ctx context.Context, page Page, c *Client, u Upload) {
	if c != nil && ctx.Err() == nil {
		_, _ = c.transfer(ctx, discardTarget(page), u, wire.DiscardInput{TransferID: u.begin.TransferID})
	}
}

// Cancel reconciles a sealed slot before forgetting its transfer. A proof
// puts the object under ordinary retention even if the list write failed.
func (s *Slots) Cancel(ctx context.Context, id string, c *Client, page Page, now uint64) (string, error) {
	release, err := s.claim(ctx, id, true)
	if err != nil {
		return "", err
	}
	defer release()
	x, err := s.load(id)
	if errors.Is(err, os.ErrNotExist) {
		return "absent", nil
	}
	if err != nil {
		return "", err
	}
	if x.Replaces != "" && !x.Repaired {
		return "pendingRepair", nil
	}
	if x.Done != nil {
		return "alreadyPublished", nil
	}
	if x.Sealed == nil {
		return "cancelled", x.dispose()
	}
	cut, err := page.Capture(ctx, x.Page)
	if err != nil {
		return "", err
	}
	v := x.Sealed
	d := v.Descriptor
	if listed, ok := cut.find(d.AttachmentID); ok {
		if listed != d || !cut.proven(d) {
			return "", ErrDenied
		}
		return "alreadyPublished", x.finish(now)
	}
	if cut.proven(d) {
		return "retainedObject", x.dispose()
	}
	if c == nil {
		return "", ErrUnavailable
	}
	u, err := Freeze(d, v.Base, v.Transfer)
	if err != nil {
		return "", err
	}
	retained, err := c.Cancel(ctx, discardTarget(page), u)
	if err != nil {
		return "", err
	}
	if retained {
		return "retainedObject", x.dispose()
	}
	return "cancelled", x.dispose()
}

// Sweep removes the slots of attaches that ended long ago, or that stopped
// before their end. One that cannot be removed does not keep the others.
func (s *Slots) Sweep(ctx context.Context, c *Client, page Page, now uint64) error {
	entries, err := s.entries()
	if err != nil {
		return err
	}
	var failed error
	for _, entry := range entries {
		if ctx.Err() != nil {
			return errors.Join(failed, ctx.Err())
		}
		id := entry.Name()
		if strings.HasPrefix(id, stagePrefix) {
			// Stage holds allocate until the durable directory is published.
			if s.allocate.TryLock() {
				err := s.sweepOrphan(id, now)
				s.allocate.Unlock()
				failed = errors.Join(failed, err)
			}
			continue
		}
		if !validID(id) {
			continue
		}
		release, err := s.claim(ctx, id, false)
		if err != nil {
			continue
		}
		x, err := s.load(id)
		if errors.Is(err, ErrInvalid) || errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrDenied) {
			// There is no valid record; what is no slot folder of ours stays. A
			// record that could not be read now stays too, and is reported: it can
			// hold a repair that still has to be made.
			err = s.sweepOrphan(id, now)
		} else if err == nil && !x.repairPending() {
			switch {
			case x.Done != nil:
				if aged(now, *x.Done, shortAge) {
					err = x.dispose()
				}
			case x.Sealed == nil:
				if aged(now, x.Created, shortAge) {
					err = x.dispose()
				}
			case c != nil && aged(now, x.Created, startedAge): // Remote may hold a part of it
				v := x.Sealed
				u, e := Freeze(v.Descriptor, v.Base, v.Transfer)
				if e == nil {
					discard(ctx, page, c, u)
					err = x.dispose()
				} else {
					err = e
				}
			}
		}
		release()
		failed = errors.Join(failed, err)
	}
	return failed
}

// RekeyPage supplies the verified old-epoch read and the page parser's
// exact img[src] repair. Repair must fence both revision and source digest
// and must return success only for a verified no-op or committed Save.
type RekeyPage interface {
	Page
	ReadKey(ctx context.Context, page string, ref model.AttachmentSelector) (Asset, Check, error)
	Repair(ctx context.Context, page, revision string, source [32]byte, old, newID string, short bool) error
}

func selector(d model.AttachmentDescriptor, revision string) (model.AttachmentSelector, error) {
	hash, err := d.Hash()
	if err != nil {
		return model.AttachmentSelector{}, err
	}
	return model.AttachmentSelector{Kind: "document-current", AttachmentID: d.AttachmentID, DescriptorHash: hex.EncodeToString(hash[:]), ContentRevision: revision}, nil
}

// repair runs before any later swap and before sweeping old transfers.
// The list may already have committed when the previous serve stopped.
func (s *Slots) repair(ctx context.Context, page RekeyPage, id string, now uint64) (bool, error) {
	release, err := s.claim(ctx, id, true)
	if err != nil {
		return false, err
	}
	defer release()
	x, err := s.load(id)
	if err != nil || !x.repairPending() {
		return false, err
	}
	d := x.Sealed.Descriptor
	for range 3 {
		cut, err := page.Capture(ctx, x.Page)
		if err != nil {
			return false, err
		}
		listed, present := cut.find(d.AttachmentID)
		if !present {
			if _, old := cut.find(x.Replaces); !old {
				return true, x.dispose()
			}
			if aged(now, x.Created, startedAge) {
				x.Repaired = true
				return false, x.save()
			}
			return false, nil
		}
		if listed != d || !cut.proven(d) {
			return false, ErrDenied
		}
		ref, err := selector(d, cut.Writer.Revision)
		if err != nil {
			return false, err
		}
		key, check, err := page.ReadKey(ctx, x.Page, ref)
		if err != nil {
			return false, err
		}
		if key.Context != d.Context() || check == nil || check(ctx) != nil {
			return false, ErrDenied
		}
		if x.Done == nil {
			if err = x.finish(now); err != nil {
				return false, err
			}
		}
		short := true
		for _, other := range cut.Listed {
			if other.AttachmentID != x.Replaces && strings.HasPrefix(other.AttachmentID, x.Replaces[:8]) {
				short = false
			}
		}
		err = page.Repair(ctx, x.Page, cut.Writer.Revision, cut.Writer.SourceDigest, x.Replaces, d.AttachmentID, short)
		if errors.Is(err, ErrStale) {
			continue
		}
		if err != nil {
			return false, err
		}
		x.Repaired = true
		return true, x.save()
	}
	return false, ErrStale
}

func (s *Slots) replacement(ctx context.Context, c *Client, page RekeyPage, cut Cut, old model.AttachmentDescriptor, now uint64) (string, error) {
	ids, err := s.ids()
	if err != nil {
		return "", err
	}
	for _, id := range ids {
		x, err := s.load(id)
		if err != nil {
			return "", err
		}
		if x.Page == old.Page && x.Replaces == old.AttachmentID && x.Done == nil {
			return id, nil
		}
	}
	ref, err := selector(old, cut.Writer.Revision)
	if err != nil {
		return "", err
	}
	key, check, err := page.ReadKey(ctx, old.Page, ref)
	if err != nil {
		return "", err
	}
	plain, err := c.Read(ctx, Binding{}, old, cut.Writer.Context.Epoch, ref, key, check)
	if err != nil {
		return "", err
	}
	defer clear(plain)
	return s.Stage(old.Page, old.Filename, old.AttachmentID, plain, now)
}

// Rekey performs at most four replacements or repairs per pass. A prior
// mapping must settle before its replacement may be replaced again.
func (s *Slots) Rekey(ctx context.Context, c *Client, page RekeyPage, pageID string, now uint64) (bool, error) {
	ids, err := s.ids()
	if err != nil {
		return true, err
	}
	left := 4
	for _, id := range ids {
		x, err := s.load(id)
		if err != nil {
			return true, err
		}
		if x.Page != pageID || !x.repairPending() {
			continue
		}
		if left == 0 {
			return true, nil
		}
		settled, err := s.repair(ctx, page, id, now)
		if err != nil {
			return true, err
		}
		if settled {
			left--
		}
	}
	cut, err := page.Capture(ctx, pageID)
	if err != nil {
		return true, err
	}
	pending := slices.Clone(cut.Listed)
	slices.SortFunc(pending, func(a, b model.AttachmentDescriptor) int { return strings.Compare(a.AttachmentID, b.AttachmentID) })
	for _, old := range pending {
		if old.Epoch == cut.Writer.Context.Epoch {
			continue
		}
		if left == 0 {
			return true, nil
		}
		if err := s.swap(ctx, c, page, old, now); err != nil {
			return true, err
		}
		left--
	}
	return false, nil
}

// Only a terminal stale base can start another attempt. Reopen the page
// so a concurrent detach never resurrects the old attachment.
func (s *Slots) swap(ctx context.Context, c *Client, page RekeyPage, old model.AttachmentDescriptor, now uint64) error {
	for range 3 {
		cut, err := page.Capture(ctx, old.Page)
		if err != nil {
			return err
		}
		current, listed := cut.find(old.AttachmentID)
		if !listed {
			return nil
		}
		// Another writer may have published the original: its creator's
		// proof is checked by the read that stages the replacement.
		if current != old {
			return ErrDenied
		}
		if c == nil {
			return ErrUnavailable
		}
		id, err := s.replacement(ctx, c, page, cut, old, now)
		if err != nil {
			return err
		}
		x, err := s.load(id)
		if err != nil {
			return err
		}
		var expected *[32]byte
		if x.Sealed == nil {
			raw, err := x.read("source", model.AttachmentPlaintextBytes)
			if err != nil {
				return err
			}
			digest := sha256.Sum256(raw)
			clear(raw)
			expected = &digest
		}
		if _, err = s.Attach(ctx, id, expected, page, c); err != nil {
			if errors.Is(err, ErrStale) {
				if _, statErr := s.load(id); errors.Is(statErr, os.ErrNotExist) {
					continue
				}
			}
			return err
		}
		_, err = s.repair(ctx, page, id, now)
		return err
	}
	return ErrStale
}
