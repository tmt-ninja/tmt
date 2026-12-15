package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// The serve re-seals a page's document attachments after its epoch advanced,
// as Rust's rekeyer does: management changes and serve start wake it, and an
// unfinished pass retries with a doubling wait. Work is derived from the
// signed page itself, so a restart resumes whatever was left.
const (
	rekeyRetry    = 10 * time.Second
	rekeyRetryCap = time.Hour
	rekeyBudget   = 2 * time.Minute
)

// nudgeRekey asks the worker to look again; cheap after any management change.
func (s *Server) nudgeRekey() {
	select {
	case s.rekeyDue <- struct{}{}:
	default:
	}
}

func (s *Server) rekeyLoop(ctx context.Context) func() {
	done := make(chan struct{})
	// The same timer-started worker as watchRelease.
	time.AfterFunc(0, func() {
		defer close(done)
		wait := rekeyRetry
		var retry <-chan time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.closed:
				return
			case <-s.rekeyDue:
				wait = rekeyRetry
			case <-retry:
			}
			retry = nil
			if s.rekeyPass(ctx) {
				retry = time.After(wait)
				wait = min(wait*2, rekeyRetryCap)
			}
		}
	})
	return func() { <-done }
}

// rekeyPass reports whether any page still waits.
func (s *Server) rekeyPass(ctx context.Context) bool {
	client, _ := s.objects.Current()
	slots, err := s.slots()
	if client == nil || err != nil {
		return true
	}
	catalog, err := s.Catalog(ctx)
	if err != nil {
		return true
	}
	waiting := false
	for _, row := range catalog.Pages {
		// A page still at its first epoch has no earlier-epoch file to re-seal.
		if row.Epoch == "1" || ctx.Err() != nil {
			continue
		}
		if !s.admit() {
			return true
		}
		more, err := s.rekeyPage(ctx, slots, client, row.ID)
		s.admitted.Done()
		waiting = waiting || more || err != nil
	}
	return waiting
}

func (s *Server) rekeyPage(ctx context.Context, slots *objectchannel.Slots, client *objectchannel.Client, id string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, rekeyBudget)
	defer cancel()
	v, err := s.owner.Read(ctx, id)
	if err != nil {
		return false, nil
	}
	// Rewriting image references needs the page checker's HTML reading,
	// which Go has not ported: a page that names any attachment keeps its
	// earlier-epoch files until it does.
	content, err := json.Marshal(v.Content)
	if err != nil || bytes.Contains(content, []byte("colab-attachment:")) {
		return false, err
	}
	if _, err = v.NativeAttachment(s.local.ID); err != nil {
		return false, nil
	}
	return slots.Rekey(ctx, client, nativePage{s}, id, uint64(time.Now().UnixMilli()))
}

// ReadKey opens one current document attachment for the re-seal's read.
func (n nativePage) ReadKey(ctx context.Context, page string, ref colabmodel.AttachmentSelector) (objectchannel.Asset, objectchannel.Check, error) {
	resolve := func(ctx context.Context) (colabmodel.AttachmentDescriptor, [32]byte, [32]byte, error) {
		v, err := n.s.owner.Read(ctx, page)
		if err != nil {
			return colabmodel.AttachmentDescriptor{}, [32]byte{}, [32]byte{}, err
		}
		d, err := v.ResolveAttachment(ref)
		if err == nil {
			secret, public, err := v.AttachmentKey(d)
			return d, secret, public, err
		}
		// The asset waiting for its re-seal was sealed before the advance.
		if d, err = v.ResolveEarlierAttachment(ref); err != nil {
			return d, [32]byte{}, [32]byte{}, err
		}
		secret, public, err := n.s.owner.EarlierAttachmentKey(ctx, v, d)
		return d, secret, public, err
	}
	d, secret, public, err := resolve(ctx)
	if err != nil {
		return objectchannel.Asset{}, nil, err
	}
	check := func(ctx context.Context) error {
		current, s, _, err := resolve(ctx)
		clear(s[:])
		if err == nil && current != d {
			err = objectchannel.ErrStale
		}
		return err
	}
	return objectchannel.Asset{Context: d.Context(), Secret: secret, Public: public}, check, nil
}

// Repair settles a swap's page references. Only pages that name no
// attachment are re-sealed, so nothing needs rewriting: the page must still
// be the one the swap saw.
func (n nativePage) Repair(ctx context.Context, page, revision string, _ [32]byte, _, _ string, _ bool) error {
	v, err := n.s.owner.Read(ctx, page)
	if err != nil {
		return err
	}
	if v.Revision != revision {
		return objectchannel.ErrStale
	}
	content, err := json.Marshal(v.Content)
	if err != nil {
		return err
	}
	if bytes.Contains(content, []byte("colab-attachment:")) {
		return objectchannel.ErrUnavailable
	}
	return nil
}
