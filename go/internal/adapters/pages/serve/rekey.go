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
	// rekeyChannelPoll re-checks for an object channel. A pass that met
	// none read no page, so it does not count as a failure to back off
	// from: Rust's rekeyer wakes on a new channel generation instead.
	rekeyChannelPoll = 2 * time.Second
)

type rekeyOutcome int

const (
	rekeySettled rekeyOutcome = iota
	rekeyWaiting
	rekeyNoChannel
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
			switch s.rekeyPass(ctx) {
			case rekeyNoChannel:
				retry = time.After(rekeyChannelPoll)
			case rekeyWaiting:
				retry = time.After(wait)
				wait = min(wait*2, rekeyRetryCap)
			}
		}
	})
	return func() { <-done }
}

// rekeyPass reports whether any page still waits, and whether that is
// only for an object channel.
func (s *Server) rekeyPass(ctx context.Context) rekeyOutcome {
	client, _ := s.objects.Current()
	if client == nil {
		return rekeyNoChannel
	}
	slots, err := s.slots()
	if err != nil {
		return rekeyWaiting
	}
	catalog, err := s.Catalog(ctx)
	if err != nil {
		return rekeyWaiting
	}
	waiting := false
	for _, row := range catalog.Pages {
		// A page still at its first epoch has no earlier-epoch file to re-seal.
		if row.Epoch == "1" || ctx.Err() != nil {
			continue
		}
		if !s.admit() {
			return rekeyWaiting
		}
		more, err := s.rekeyPage(ctx, slots, client, row.ID)
		s.admitted.Done()
		waiting = waiting || more || err != nil
	}
	if waiting {
		return rekeyWaiting
	}
	return rekeySettled
}

func (s *Server) rekeyPage(ctx context.Context, slots *objectchannel.Slots, client *objectchannel.Client, id string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, rekeyBudget)
	defer cancel()
	// Its files are sealed again after the page's own key change.
	if due, err := s.owner.Store.KeyDue(ctx, id); err != nil || due {
		return false, err
	}
	v, err := s.attachmentView(ctx, id)
	if err != nil {
		return false, nil
	}
	// An HTML page's image references are rewritten by the repair; a page
	// of blocks that names an attachment keeps its earlier-epoch files.
	meta, _ := v.Content["meta"].(object)
	if _, html := v.Content["html"].(string); !html || meta["pageType"] == "blocks" {
		content, err := json.Marshal(v.Content)
		if err != nil || bytes.Contains(content, []byte(attachmentScheme)) {
			return false, err
		}
	}
	if _, err = v.NativeAttachment(s.local.ID); err != nil {
		return false, nil
	}
	return slots.Rekey(ctx, client, nativePage{s}, id, uint64(time.Now().UnixMilli()))
}

// ReadKey opens one current document attachment for the re-seal's read.
func (n nativePage) ReadKey(ctx context.Context, page string, ref colabmodel.AttachmentSelector) (objectchannel.Asset, objectchannel.Check, error) {
	resolve := func(ctx context.Context) (colabmodel.AttachmentDescriptor, [32]byte, [32]byte, error) {
		v, err := n.s.attachmentView(ctx, page)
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

// Repair settles a swap's page references: an HTML page's image sources
// move to the replacement; the page must still be the one the swap saw.
func (n nativePage) Repair(ctx context.Context, page, revision string, source [32]byte, old, newID string, short bool) error {
	return n.s.repairPage(ctx, page, revision, source, old, newID, short)
}
