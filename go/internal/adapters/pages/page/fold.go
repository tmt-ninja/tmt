// Package page owns authenticated Colab page reads and mutations. The caller
// holds the serve lock and serializes access to one decoder owner.
package page

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	json "encoding/json/v2"
	"errors"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pagedecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
	"maps"
	"slices"
	"strconv"
	"time"
)

type Object = map[string]any

func object(v any) Object                     { m, _ := v.(Object); return m }
func number(n uint64) string                  { return strconv.FormatUint(n, 10) }
func binary(raw []byte) string                { return base64.RawURLEncoding.EncodeToString(raw) }
func stopped(ctx context.Context) func() bool { return func() bool { return ctx.Err() != nil } }

var ErrInvalid = pagemodel.ErrInvalid

type Owner struct {
	Store   *spacestore.Store
	Key     *spacestore.Keyring
	Decoder *pagedecoder.Owner
	Pages   *Pages // nil while the page store is off
	// Away are the pages whose text is on a share service. Only a whole
	// text that comes from elsewhere is written to them.
	Away *pageowner.Away
	// Rekeyed hears of a page that got a new key because access to it ended.
	Rekeyed func(page string)
	// Room has the page's streams combined elsewhere, for an owner that only
	// reads the space. Without it, this owner combines them.
	Room func(ctx context.Context, page string) error
	// Folded hears of each checkpoint that made room for a write.
	Folded func(spacestore.Envelope)
	// Deleted hears of a page that was deleted.
	Deleted func(ctx context.Context, page string)
}
type Writer struct {
	ID   string
	Seed [32]byte
}
type View struct {
	Content  Object
	Own      map[string]Object
	Revision string
	snapshot *spacestore.PageSnapshot
	batch    pagedecoder.Batch
	streams  map[string]map[spacestore.Namespace][][]byte
	content  map[string]bool // whose streams and signatures the content has
}
type baselineBody struct {
	Source string `json:"source"`
	Update string `json:"update"`
}

// baseline opens the state this epoch began with, or returns nil for a page in
// its first epoch. Its projection still has to match: see matches.
func baseline(p *spacestore.PageSnapshot) (*openedBaseline, error) {
	a := p.Authority
	if a.Policy.Baseline == nil {
		if len(p.Baseline) > 0 || a.Policy.Epoch != 1 {
			return nil, ErrInvalid
		}
		return nil, nil
	}
	desc, err := pagemodel.DecodeBaseline(p.Descriptor)
	if err != nil || desc.Title == nil {
		return nil, ErrInvalid
	}
	expected := *a.Policy.Baseline
	if *expected.Title != *desc.Title {
		return nil, ErrInvalid
	}
	expected.Title = desc.Title
	if expected != desc {
		return nil, ErrInvalid
	}
	envelope, err := pagemodel.ParseObjectBytes(p.Baseline)
	if err != nil {
		return nil, err
	}
	hash, err := envelope.Hash()
	if err != nil || binary(hash[:]) != desc.ObjectEnvelopeHash {
		return nil, ErrInvalid
	}
	member := a.Head.OwnerMember
	c := pagemodel.ObjectContext{Space: a.Space, Page: a.Page, Epoch: number(a.Policy.Epoch), Kind: "html", Namespace: "content", AuthorDevice: member.ID, MembershipRevision: desc.MembershipRevision, StreamSeq: "0"}
	raw, err := envelope.OpenObject(c, p.Secret, member.SigningKey)
	if err != nil {
		return nil, err
	}
	var body baselineBody
	if json.Unmarshal(raw, &body, json.RejectUnknownMembers(true)) != nil {
		return nil, ErrInvalid
	}
	update, ok := pagemodel.Binary(body.Update, pagedecoder.MaxStateBytes)
	source := []byte(body.Source)
	digest := sha256.Sum256(source)
	commitment := pagedecoder.Commitment(source, update)
	if !ok || len(source) > 2<<20 || binary(digest[:]) != desc.SourceDigest || binary(commitment[:]) != desc.BaselineCommitment {
		return nil, ErrInvalid
	}
	return &openedBaseline{update, body.Source, *desc.Title}, nil
}

type openedBaseline struct {
	update        []byte
	source, title string
}

func (b *openedBaseline) matches(view Object) bool {
	return view["html"] == b.source && object(view["meta"])["title"] == b.title
}

// openEntry opens one verified object and names the device that signed it: the
// stream's own, or the owner's device that folded it.
func openEntry(p *spacestore.PageSnapshot, e spacestore.Envelope, checkpoint bool) (raw []byte, signer string, err error) {
	obj, err := pagemodel.ParseObjectBytes(e.Bytes)
	if err != nil {
		return nil, "", err
	}
	h, err := obj.Header()
	if err != nil {
		return nil, "", err
	}
	hash, err := obj.Hash()
	if err != nil || hash != e.Hash {
		return nil, "", ErrInvalid
	}
	a := p.Authority
	expected := pagemodel.ObjectContext{Space: a.Space, Page: a.Page, Epoch: number(a.Policy.Epoch), Kind: "update", Namespace: string(e.Namespace), AuthorDevice: e.Stream.ID, MembershipRevision: h.Context.MembershipRevision, StreamSeq: number(e.Sequence), PrevHash: e.Previous}
	if checkpoint {
		expected.Kind = "checkpoint"
	}
	rev, _ := pagemodel.Decimal(expected.MembershipRevision, false)
	cert, err := a.Writer(p.Devices[e.Stream.ID], e.Stream.ID, expected.Namespace, rev, nil)
	if err != nil {
		return nil, "", err
	}
	if !a.AdmitsPrefix(cert, h, e.Hash, rev) {
		return nil, "", ErrInvalid
	}
	if h.CoveredDevice == nil {
		raw, err = obj.OpenObject(expected, p.Secret, cert.SigningKey)
		return raw, e.Stream.ID, err
	}
	if !checkpoint || *h.CoveredDevice != e.Stream.ID {
		return nil, "", ErrInvalid
	}
	expected.Kind = "fold"
	expected.AuthorDevice = h.Context.AuthorDevice
	folder, err := a.Writer(p.Devices[expected.AuthorDevice], expected.AuthorDevice, expected.Namespace, rev, nil)
	if err != nil || folder.IssuerKind != "member" || cert.IssuerKind != "member" || folder.IssuerID != a.Head.OwnerMember.ID || cert.IssuerID != folder.IssuerID || !a.AdmitFold(expected.AuthorDevice, hash) {
		return nil, "", ErrInvalid
	}
	anchor, err := pagemodel.ParseObjectBytes(p.Streams[e.Stream.ID].Anchors[e.Sequence].Bytes)
	if err != nil || pagemodel.CheckFoldAnchor(h, anchor, cert.SigningKey) != nil {
		return nil, "", ErrInvalid
	}
	raw, err = obj.OpenFold(expected, e.Stream.ID, p.Secret, folder.SigningKey)
	return raw, expected.AuthorDevice, err
}

// Read folds the page as the store holds it now. The decoder remembers what it
// decoded last, so a page read again, or read after this owner's own edit,
// needs no decoder child.
func (o *Owner) Read(ctx context.Context, page string) (*View, error) {
	if o.Pages != nil {
		if err := o.WriteBack(ctx, page); err != nil {
			return nil, err
		}
	}
	v, err := o.readStored(ctx, page)
	if err != nil || o.Pages == nil {
		return v, err
	}
	content, err := v.ContentRevision()
	if err != nil {
		return v, nil // a frozen page stays with space.db
	}
	v.Content = o.Pages.Follow(ctx, page, pageowner.Content{Page: v.Content, Revision: content, Newest: func() (bool, error) {
		now, err := o.Store.Snapshot(ctx, o.Key, page)
		return err == nil && now.Revision == v.Revision, err
	}}, time.Now())
	return v, nil
}

// OpenToReaders reports a page that people without an account here can open.
func (v *View) OpenToReaders() bool {
	p := v.snapshot.Authority.Policy
	return p.Public || p.Link
}

// ReadBehind is Read for when the newest text cannot be written back, as on a
// full disk. The text can be behind the page's owner; the rest is not.
func (o *Owner) ReadBehind(ctx context.Context, page string) (*View, error) {
	return o.readStored(ctx, page)
}

func (o *Owner) readStored(ctx context.Context, page string) (*View, error) {
	p, err := o.Store.Snapshot(ctx, o.Key, page)
	if err != nil {
		return nil, err
	}
	return o.Fold(ctx, p)
}

// Fold decodes a snapshot the caller already took. It never follows or writes
// back a page.
func (o *Owner) Fold(ctx context.Context, p *spacestore.PageSnapshot) (*View, error) {
	return o.fold(ctx, p, pageCopy{ctx, o, p})
}

// Check reads the signed history independently of the optional decoded copy.
// It never follows or writes back a page, including during a dry run.
func (o *Owner) Check(ctx context.Context, id string) (*View, string, error) {
	p, err := o.Store.Snapshot(ctx, o.Key, id)
	if err != nil {
		return nil, "snapshot", err
	}
	v, err := o.foldSnapshot(ctx, p)
	if err != nil {
		return nil, "signed-history", err
	}
	if _, err = o.QuestionStates(ctx, v, false); err != nil {
		return v, "answer-form", err
	}
	return v, "", nil
}

// foldSnapshot decodes a snapshot inside the store transaction that read it.
// It uses no stored copy: the store has one connection, and that holds it.
func (o *Owner) foldSnapshot(ctx context.Context, p *spacestore.PageSnapshot) (*View, error) {
	return o.fold(ctx, p, nil)
}

func (o *Owner) fold(ctx context.Context, p *spacestore.PageSnapshot, stored pagedecoder.PageCopy) (*View, error) {
	if p.Authority.Policy.Deleted {
		return nil, ErrInvalid
	}
	base, err := baseline(p)
	if err != nil {
		return nil, err
	}
	v := &View{snapshot: p, Revision: p.Revision, Own: map[string]Object{}, batch: pagedecoder.Batch{Namespace: "content"}, streams: map[string]map[spacestore.Namespace][][]byte{}, content: map[string]bool{}}
	threads := 0
	var writers []string
	var batches []pagedecoder.Batch
	if base != nil {
		v.batch.Baseline = base.update
		batches = append(batches, v.batch)
	}
	for _, id := range slices.Sorted(maps.Keys(p.Streams)) {
		stream := p.Streams[id]
		parts := map[spacestore.Namespace][][]byte{}
		v.streams[id] = parts
		for ns, cp := range stream.Checkpoints {
			raw, signer, err := openEntry(p, cp, true)
			if err != nil {
				return nil, err
			}
			v.wrote(ns, id, signer, raw)
			parts[ns] = append(parts[ns], raw)
		}
		for _, e := range stream.Updates {
			raw, signer, err := openEntry(p, e, false)
			if err != nil {
				return nil, err
			}
			v.wrote(e.Namespace, id, signer, raw)
			parts[e.Namespace] = append(parts[e.Namespace], raw)
		}
		v.batch.Updates = append(v.batch.Updates, parts[spacestore.Content]...)
		if updates := parts[spacestore.Own]; len(updates) > 0 {
			writers = append(writers, id)
			batches = append(batches, pagedecoder.Batch{Namespace: "own", Updates: updates})
		}
	}
	batches = append(batches, v.batch)
	decoded, err := o.Decoder.DecodePage(batches, stored, stopped(ctx))
	if err != nil {
		return nil, err
	}
	v.Content = object(decoded[len(decoded)-1].Projection)
	if base != nil {
		if !base.matches(object(decoded[0].Projection)) {
			return nil, ErrInvalid
		}
		decoded = decoded[1:]
	}
	for i, id := range writers {
		own := object(decoded[i].Projection)
		if !scoped(own, p.Authority, id) {
			return nil, ErrInvalid
		}
		threads += len(object(own["threads"]))
		if threads > 1000 {
			return nil, spacestore.ErrCapacity
		}
		v.Own[id] = own
	}
	return v, nil
}

// wrote notes whose content a page holds. An empty one changes nothing: a
// namespace with no change holds an empty checkpoint.
func (v *View) wrote(ns spacestore.Namespace, stream, signer string, raw []byte) {
	if ns == spacestore.Content && !bytes.Equal(raw, []byte{0, 0}) {
		v.content[stream], v.content[signer] = true, true
	}
}

// onlyFrom reports whether this writer wrote and signed all of the content.
// What an epoch began with is the owner's own encoding of a checked page.
func (v *View) onlyFrom(w Writer) bool {
	for id := range v.content {
		if id != w.ID {
			return false
		}
	}
	return true
}

// pageCopy keeps a page's decoded inputs in the store, for a snapshot already
// read and verified under the current authority. The copy can always be made
// again, so a store that cannot answer or take one is no failure: a read-only
// command, for one, stores none.
type pageCopy struct {
	ctx context.Context
	o   *Owner
	p   *spacestore.PageSnapshot
}

func (c pageCopy) Load(name string) []byte {
	view, err := c.o.Store.PageView(c.ctx, c.p, name)
	if err != nil {
		return nil
	}
	return view
}

func (c pageCopy) Store(name string, view []byte) {
	_ = c.o.Store.RecordPageView(c.ctx, c.o.Key, c.p, name, view)
}

func scoped(own Object, a *pagemodel.Authority, id string) bool {
	for _, root := range own {
		for _, value := range object(root) {
			r := object(value)
			// These records carry no scope fields: the schema binds them by
			// key and writer instead.
			switch r["kind"] {
			case "ask", "ask-state", "ask-reply", "edit-request", "edit-result":
				continue
			}
			if r["spaceId"] != a.Space || r["pageId"] != a.Page || r["epoch"] != number(a.Policy.Epoch) || r["senderDevice"] != id {
				return false
			}
		}
	}
	return true
}

// TodoIDs follows the native numbering order, including tombstones so
// restoring a to-do never assigns its label to another item.
func (v *View) TodoIDs() []string {
	blocks := object(v.Content["blocks"])
	var ids []string
	for id, raw := range blocks {
		if object(raw)["type"] == "todo" {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, func(a, b string) int {
		x, y := object(blocks[a]), object(blocks[b])
		return cmp.Or(cmp.Compare(str(x["parent"]), str(y["parent"])), cmp.Compare(str(x["pos"]), str(y["pos"])), cmp.Compare(a, b))
	})
	return ids
}

// ErrArchived refuses a write to an archived page.
var ErrArchived = errors.New("COLAB_PAGE_ARCHIVED")

// Archived reports whether the page is archived: it can be read, not written.
func (v *View) Archived() bool { return v.snapshot.Authority.Policy.Archived }

// ReadHead returns the page epoch and membership head of this exact fold.
func (v *View) ReadHead() (string, pagemodel.PublicationHead) {
	a := v.snapshot.Authority
	return number(a.Policy.Epoch), a.PublicationHead()
}

// ManagementDetail uses the public encoding of the membership hash.
func (v *View) ManagementDetail() Object {
	a := v.snapshot.Authority
	head := a.PublicationHead()
	head.StatementHash = binary(a.Head.Hash[:])
	return Object{"spaceId": a.Space, "membershipHead": head, "members": a.PagePrincipals("member"), "links": a.PagePrincipals("link"), "discussions": "not-available"}
}
