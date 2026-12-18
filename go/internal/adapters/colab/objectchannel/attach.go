package objectchannel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	model "github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// Page is the publication boundary owned by the page fold. Capture must
// authenticate the live writable page and current writer. Both writes compare
// the supplied base atomically, refuse another with ErrStale, and return nil
// only on a committed outcome.
type Page interface {
	Capture(context.Context, string) (Cut, error)
	PublishProof(ctx context.Context, base string, proof model.AttachmentPublication) error
	PublishList(ctx context.Context, page, base string, source [32]byte, change model.DocumentAttachmentChange) error
}

// Cut contains only verified own-stream proofs. A descriptor by itself is
// never proof of publication.
type Cut struct {
	Writer Writer
	Listed []model.AttachmentDescriptor
	Proofs []Proof
}
type Proof struct {
	Sequence    uint64
	Publication model.AttachmentPublication
}

func (c Cut) proven(d model.AttachmentDescriptor) bool {
	for _, p := range c.Proofs {
		if p.Sequence > 0 && p.Publication.Matches(d) == nil {
			return true
		}
	}
	return false
}

func (c Cut) find(id string) (model.AttachmentDescriptor, bool) {
	for _, d := range c.Listed {
		if d.AttachmentID == id {
			return d, true
		}
	}
	return model.AttachmentDescriptor{}, false
}

func (c Cut) current(d model.AttachmentDescriptor, base string) error {
	if c.Writer.Base != base || hex.EncodeToString(c.Writer.SourceDigest[:]) != d.Source.SourceDigest {
		return ErrStale
	}
	if c.Writer.Context != d.Context() {
		return ErrDenied
	}
	return nil
}

func proof(u Upload, revision string) (model.AttachmentPublication, error) {
	d := u.descriptor
	h, err := d.Hash()
	if err != nil {
		return model.AttachmentPublication{}, err
	}
	p := model.AttachmentPublication{Version: 1, Kind: "attachment-publication", SpaceID: d.Space, PageID: d.Page, Epoch: d.Epoch, SenderDevice: d.AuthorDevice, MembershipRevision: d.MembershipRevision, AttachmentID: d.AttachmentID, DescriptorHash: hex.EncodeToString(h[:]), Source: d.Source, BaseRevision: revision}
	return p, p.Matches(d)
}

type Attached struct {
	Descriptor model.AttachmentDescriptor
	Revision   string
}

func (x *slot) freeze(w Writer, expected [32]byte) error {
	source, err := x.read("source", model.AttachmentPlaintextBytes)
	if err != nil {
		return err
	}
	defer clear(source)
	if sha256.Sum256(source) != expected || w.Context.Page != x.Page {
		return ErrInvalid
	}
	u, ciphertext, err := w.seal(x.Filename, source)
	if err != nil {
		return err
	}
	if err = x.write("object", ciphertext); err != nil {
		return err
	}
	x.Sealed = &frozen{u.begin.TransferID.String(), u.base, u.descriptor}
	if err = x.save(); err != nil {
		return err
	}
	return x.remove("source")
}

func (s *Slots) Attach(ctx context.Context, id string, expected *[32]byte, page Page, c *Client) (Attached, error) {
	release, err := s.claim(ctx, id, true)
	if err != nil {
		return Attached{}, err
	}
	defer release()
	x, err := s.load(id)
	if err != nil {
		return Attached{}, err
	}
	if x.Sealed == nil && expected == nil {
		return Attached{}, ErrInvalid
	}
	cut, err := page.Capture(ctx, x.Page)
	if err != nil {
		if x.Sealed == nil {
			return Attached{}, errors.Join(err, x.dispose())
		}
		return Attached{}, err
	}
	if x.Done != nil {
		return Attached{x.Sealed.Descriptor, cut.Writer.Revision}, nil
	}
	if x.Sealed == nil {
		if err = x.freeze(cut.Writer, *expected); err != nil {
			return Attached{}, errors.Join(err, x.dispose())
		}
	}
	u, err := Freeze(x.Sealed.Descriptor, x.Sealed.Base, x.Sealed.Transfer)
	if err != nil {
		return Attached{}, err
	}
	err = x.publish(ctx, page, c, u)
	if errors.Is(err, ErrStale) || errors.Is(err, ErrGone) {
		discard(ctx, page, c, u)
		return Attached{}, errors.Join(err, x.dispose())
	}
	if err != nil {
		return Attached{}, err
	}
	final, err := page.Capture(ctx, x.Page)
	if err != nil {
		return Attached{}, err
	}
	if got, ok := final.find(u.descriptor.AttachmentID); !ok || got != u.descriptor || !final.proven(got) {
		return Attached{}, ErrUnavailable
	}
	if err = x.finish(uint64(time.Now().UnixMilli())); err != nil {
		return Attached{}, err
	}
	return Attached{u.descriptor, final.Writer.Revision}, nil
}

func (x *slot) publish(ctx context.Context, page Page, c *Client, u Upload) error {
	cut, err := page.Capture(ctx, x.Page)
	if err != nil {
		return err
	}
	d := u.descriptor
	if existing, ok := cut.find(d.AttachmentID); ok {
		if existing != d || !cut.proven(d) {
			return ErrInvalid
		}
		return nil
	}
	if _, ok := cut.find(x.Replaces); x.Replaces != "" && !ok {
		return ErrGone
	}
	if !cut.proven(d) {
		if err = cut.current(d, u.base); err != nil {
			return err
		}
		if c == nil {
			return ErrUnavailable
		}
		raw, err := x.read("object", model.AttachmentPayloadBytes)
		if err != nil {
			return err
		}
		target := Target{Current: func(ctx context.Context, d model.AttachmentDescriptor, base string) error {
			now, err := page.Capture(ctx, d.Page)
			if err != nil {
				return err
			}
			return now.current(d, base)
		}}
		// Whichever step the page moves in, the channel can only say that its
		// request was refused or lost. The page itself says why.
		failed := func(err error) error {
			if errors.Is(target.check(u)(ctx), ErrStale) {
				return ErrStale
			}
			return err
		}
		if err = c.Resume(ctx, target, u, raw); err != nil {
			return failed(err)
		}
		key := Asset{cut.Writer.Context, cut.Writer.Secret, model.SigningPublicKey(cut.Writer.SigningSeed)}
		plain, err := c.open(ctx, target.Binding, d, u.retained(), key, target.check(u))
		if err != nil {
			return failed(err)
		}
		clear(plain)
		p, err := proof(u, cut.Writer.Revision)
		if err != nil {
			return err
		}
		if err = page.PublishProof(ctx, u.base, p); err != nil {
			return err
		}
		cut, err = page.Capture(ctx, x.Page)
		if err != nil {
			return err
		}
		if !cut.proven(d) {
			return ErrUnavailable
		}
	}
	// The proof advances the own stream, which is no change to the content.
	// Never list a descriptor over content other than it was sealed for.
	if err = cut.current(d, u.base); err != nil {
		return err
	}
	change := model.DocumentAttachmentChange{Set: []model.AttachmentDescriptor{d}}
	if x.Replaces != "" {
		change.Remove = []string{x.Replaces}
	}
	if err = change.Validate(cut.Writer.SourceDigest); err != nil {
		return err
	}
	if _, err = change.Apply(cut.Listed); err != nil {
		return err
	}
	return page.PublishList(ctx, x.Page, u.base, cut.Writer.SourceDigest, change)
}
