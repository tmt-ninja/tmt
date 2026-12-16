package objectchannel

import (
	"bytes"
	"context"
	"time"

	model "github.com/tmt-ninja/tmt/go/internal/colabmodel"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
)

// Policy must come from a verified membership log at the current stored
// head. A missing page or unverified tombstone never admits deletion.
type Policy struct {
	Space                                     string
	Deleted, Writable, HistoryCurrent, Public bool
	Epoch                                     uint64
	Fence                                     [32]byte
}
type PolicySource func(context.Context, string) (Policy, error)

func (p Policy) eligible() bool { return !p.Deleted && p.Writable && p.HistoryCurrent && !p.Public }

func (c *Client) management(ctx context.Context, call wire.Call, check Check) (wire.Success, error) {
	input, ok := call.(wire.AdmitInput)
	if !ok || !c.bus.Supports(call.Method()) {
		return nil, ErrUnavailable
	}
	return c.do(ctx, request{call: call, input: input, check: check})
}

func (c *Client) RemoveNamespace(ctx context.Context, page string, source PolicySource) error {
	p, err := source(ctx, page)
	if err != nil {
		return err
	}
	if !p.Deleted {
		return ErrDenied
	}
	ns, err := model.AttachmentNamespace(p.Space, page)
	if err != nil {
		return err
	}
	_, err = c.management(ctx, wire.NamespaceInput{Namespace: ns}, func(ctx context.Context) error {
		current, err := source(ctx, page)
		if err != nil || !current.Deleted || current.Space != p.Space {
			return ErrDenied
		}
		return nil
	})
	return err
}

func (c *Client) Usage(ctx context.Context, page string, source PolicySource) (wire.Usage, error) {
	p, err := source(ctx, page)
	if err != nil {
		return wire.Usage{}, err
	}
	key, err := model.AttachmentNamespace(p.Space, page)
	if err != nil {
		return wire.Usage{}, err
	}
	ns := wire.Bytes32(key)
	value, err := c.management(ctx, wire.UsageScope{Namespace: &ns}, func(ctx context.Context) error {
		current, err := source(ctx, page)
		if err != nil || current.Space != p.Space {
			return ErrDenied
		}
		return nil
	})
	if err != nil {
		return wire.Usage{}, err
	}
	return value.(wire.UsageResult).Usage, nil
}

func (c *Client) list(ctx context.Context, ns wire.Bytes32, current Check) ([]wire.Listed, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var entries []wire.Listed
	call := wire.ListInput{Namespace: ns, Limit: wire.ListEntries}
	for range 4 {
		v, err := c.management(ctx, call, current)
		if err != nil {
			return nil, err
		}
		page := v.(wire.Listing)
		for _, x := range page.Entries {
			if len(entries) > 0 && bytes.Compare(entries[len(entries)-1].OpaqueKey[:], x.OpaqueKey[:]) >= 0 {
				return nil, ErrInvalid
			}
			entries = append(entries, x)
		}
		if page.Next == nil {
			return entries, nil
		}
		if len(page.Entries) == 0 || *page.Next != entries[len(entries)-1].OpaqueKey {
			return nil, ErrInvalid
		}
		call.After = page.Next
	}
	// An incomplete listing cannot decide what vanished.
	return nil, ErrUnavailable
}

const graceMS = 30 * 24 * 60 * 60 * 1000

type Clocks map[wire.Bytes32]uint64
type References map[wire.Bytes32]bool

// Retention is the page store's side of one pass. References includes
// every readable epoch's own messages and the current document/block cut.
// Exclusive holds the serve's publication exclusion for one removal.
type Retention interface {
	Policy(context.Context, string) (Policy, error)
	References(context.Context, string, Policy) (References, error)
	Clocks(context.Context, string) (Clocks, error)
	Update(ctx context.Context, page string, forget []wire.Bytes32, start []wire.Listed, now uint64) error
	Clear(context.Context, string) error
	Exclusive(context.Context, func() error) error
}

func plan(listed []wire.Listed, refs References, clocks Clocks, now uint64) (forget []wire.Bytes32, start, due []wire.Listed) {
	seen := make(References, len(listed))
	for _, x := range listed {
		k := x.OpaqueKey
		seen[k] = true
		if refs[k] {
			continue
		}
		if since, ok := clocks[k]; !ok {
			start = append(start, x)
		} else if now >= since && now-since >= graceMS {
			due = append(due, x)
		}
	}
	for id := range clocks {
		if refs[id] || !seen[id] {
			forget = append(forget, id)
		}
	}
	return
}

func (s *Slots) Cleanup(ctx context.Context, c *Client, store Retention, page string, now uint64) (more bool, err error) {
	if c == nil || !c.active() {
		return true, ErrUnavailable
	}
	if !c.bus.Supports(wire.MethodList) {
		return false, nil
	}
	p, err := store.Policy(ctx, page)
	if err != nil {
		return true, err
	}
	if !p.eligible() {
		return false, store.Clear(ctx, page)
	}
	if p.Epoch == 0 || p.Epoch > 64 {
		return true, ErrUnavailable
	}
	ns, err := model.AttachmentNamespace(p.Space, page)
	if err != nil {
		return true, err
	}
	current := func(ctx context.Context) error {
		live, err := store.Policy(ctx, page)
		if err != nil || live != p {
			return ErrDenied
		}
		return nil
	}
	listed, err := c.list(ctx, ns, current)
	if err != nil {
		return true, err
	}
	refs, err := store.References(ctx, page, p)
	if err != nil || refs == nil {
		return true, ErrUnavailable
	}
	ids, err := s.ids()
	if err != nil {
		return true, err
	}
	for _, id := range ids {
		x, err := s.load(id)
		if err != nil {
			return true, err
		}
		if x.Page == page && x.Sealed != nil && x.Done == nil {
			key, err := wire.ParseSha256Hex(x.Sealed.Descriptor.ObjectID)
			if err != nil {
				return true, err
			}
			refs[wire.Bytes32(key)] = true
		}
	}
	clocks, err := store.Clocks(ctx, page)
	if err != nil {
		return true, err
	}
	forget, start, due := plan(listed, refs, clocks, now)
	if err = current(ctx); err != nil {
		return true, err
	}
	if err = store.Update(ctx, page, forget, start, now); err != nil {
		return true, err
	}
	for _, x := range due[:min(16, len(due))] {
		err = store.Exclusive(ctx, func() error {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			call := wire.RemoveInput{Namespace: ns, OpaqueKey: x.OpaqueKey, PayloadSHA256: x.PayloadSHA256, PayloadBytes: x.PayloadBytes}
			_, err := c.management(ctx, call, current)
			return err
		})
		if err != nil {
			return true, err
		}
		if err = store.Update(ctx, page, []wire.Bytes32{x.OpaqueKey}, nil, now); err != nil {
			return true, err
		}
	}
	return len(due) > 16, nil
}

// ListsObjects reports whether recorded unused-object clocks are meaningful.
func (c *Client) ListsObjects() bool { return c.bus.Supports(wire.MethodList) }

func RemovalTime(since int64) *int64 {
	if since < 0 || since > model.MaxTimestamp-graceMS {
		return nil
	}
	due := since + graceMS
	return &due
}
