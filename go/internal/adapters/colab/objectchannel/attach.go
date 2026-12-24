package objectchannel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"time"

	model "github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// Page is the publication boundary owned by the page fold. Capture must
// authenticate the live writable page and current writer. Both writes compare
// the supplied base atomically, refuse another with ErrStale, and return nil
// only on a committed outcome.
type Page interface {
	Capture(context.Context, string) (Cut, error)
	PublishProof(ctx context.Context, base string, proofs ...model.AttachmentPublication) error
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

// PageBytes is what the store of Remote keeps for one page. It counts the
// sealed form of each file in blocks, and a record.
const PageBytes = 64 << 20

// Room reports whether a page that lists these files takes more, of these sizes,
// within a limit of bytes as that store counts them.
func Room(listed []model.AttachmentDescriptor, limit uint64, more ...uint64) (bool, error) {
	const block, record, sealing = 4 << 10, 8 << 10, 1 << 10
	for _, d := range listed {
		size, err := strconv.ParseUint(d.PlaintextBytes, 10, 64)
		if err != nil {
			return false, err
		}
		more = append(more, size)
	}
	used := uint64(0)
	for _, size := range more {
		used += (size+sealing+block-1)/block*block + record
	}
	return len(more) <= model.DocumentAttachments && used <= limit, nil
}

// File is a file for List, with the ID that it gets.
type File struct {
	ID, Name string
	Data     []byte
}

// ErrUsed reports a file ID that has a publication record on the page but no place
// in its list. The record is final, so the file needs another ID.
var ErrUsed = errors.New("the file ID was used on this page before")

// Used reports whether a file ID cannot be listed any more.
func (c Cut) Used(id string) bool {
	_, listed := c.find(id)
	return !listed && slices.ContainsFunc(c.Proofs, func(p Proof) bool { return p.Publication.AttachmentID == id })
}

// List adds files to a page: their publication records in one write, then their
// places in the list in another. store keeps the sealed bytes and comes first, so
// a page never lists a file that is not there. Cut off between the two, it leaves
// the IDs used.
func List(ctx context.Context, page Page, id string, files []File, store func(u Upload, sealed []byte) error) error {
	cut, err := page.Capture(ctx, id)
	if err != nil {
		return err
	}
	var change model.DocumentAttachmentChange
	var proofs []model.AttachmentPublication
	for _, f := range files {
		if cut.Used(f.ID) {
			return ErrUsed
		}
		d, sealed, err := cut.Writer.Seal(f.ID, f.Name, f.Data)
		if err != nil {
			return err
		}
		change.Set = append(change.Set, d)
		// Refuse what the list cannot take before it is stored.
		if err = change.Validate(cut.Writer.SourceDigest); err != nil {
			return err
		}
		if _, err = change.Apply(cut.Listed); err != nil {
			return err
		}
		u, err := Freeze(d, cut.Writer.Base, freshID())
		if err != nil {
			return err
		}
		p, err := proof(u, cut.Writer.Revision)
		if err != nil {
			return err
		}
		if err = store(u, sealed); err != nil {
			return err
		}
		proofs = append(proofs, p)
	}
	if err = page.PublishProof(ctx, cut.Writer.Base, proofs...); err != nil {
		return err
	}
	return page.PublishList(ctx, id, cut.Writer.Base, cut.Writer.SourceDigest, change)
}
