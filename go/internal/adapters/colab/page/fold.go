// Package page owns authenticated Colab page reads and mutations. The caller
// holds the serve lock and serializes access to one decoder owner.
package page

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	json "encoding/json/v2"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"maps"
	"slices"
	"strconv"
)

type Object = map[string]any

func object(v any) Object                     { m, _ := v.(Object); return m }
func number(n uint64) string                  { return strconv.FormatUint(n, 10) }
func binary(raw []byte) string                { return base64.RawURLEncoding.EncodeToString(raw) }
func stopped(ctx context.Context) func() bool { return func() bool { return ctx.Err() != nil } }

var ErrInvalid = colabmodel.ErrInvalid

type Owner struct {
	Store   *colabstore.Store
	Key     *colabstore.Keyring
	Decoder *colabdecoder.Owner
	views   views
}
type Writer struct {
	ID   string
	Seed [32]byte
}
type View struct {
	Content  Object
	Own      map[string]Object
	Revision string
	snapshot *colabstore.PageSnapshot
	batch    colabdecoder.Batch
	streams  map[string]map[colabstore.Namespace][][]byte
}
type baselineBody struct {
	Source string `json:"source"`
	Update string `json:"update"`
}

func (o *Owner) baseline(ctx context.Context, p *colabstore.PageSnapshot) ([]byte, error) {
	a := p.Authority
	if a.Policy.Baseline == nil {
		if len(p.Baseline) > 0 || a.Policy.Epoch != 1 {
			return nil, ErrInvalid
		}
		return nil, nil
	}
	desc, err := colabmodel.DecodeBaseline(p.Descriptor)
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
	envelope, err := colabmodel.ParseObjectBytes(p.Baseline)
	if err != nil {
		return nil, err
	}
	hash, err := envelope.Hash()
	if err != nil || binary(hash[:]) != desc.ObjectEnvelopeHash {
		return nil, ErrInvalid
	}
	member := a.Head.OwnerMember
	c := colabmodel.ObjectContext{Space: a.Space, Page: a.Page, Epoch: number(a.Policy.Epoch), Kind: "html", Namespace: "content", AuthorDevice: member.ID, MembershipRevision: desc.MembershipRevision, StreamSeq: "0"}
	raw, err := envelope.OpenObject(c, p.Secret, member.SigningKey)
	if err != nil {
		return nil, err
	}
	var body baselineBody
	if json.Unmarshal(raw, &body, json.RejectUnknownMembers(true)) != nil {
		return nil, ErrInvalid
	}
	update, ok := colabmodel.Binary(body.Update, colabdecoder.MaxStateBytes)
	source := []byte(body.Source)
	digest := sha256.Sum256(source)
	commitment := colabdecoder.Commitment(source, update)
	if !ok || len(source) > 2<<20 || binary(digest[:]) != desc.SourceDigest || binary(commitment[:]) != desc.BaselineCommitment {
		return nil, ErrInvalid
	}
	decoded, err := o.Decoder.Decode(colabdecoder.Batch{Namespace: "content", Baseline: update}, stopped(ctx))
	if err != nil {
		return nil, err
	}
	view := object(decoded.Projection)
	if view["html"] != body.Source || object(view["meta"])["title"] != *desc.Title {
		return nil, ErrInvalid
	}
	return update, nil
}

func openEntry(p *colabstore.PageSnapshot, e colabstore.Envelope, checkpoint bool) ([]byte, error) {
	obj, err := colabmodel.ParseObjectBytes(e.Bytes)
	if err != nil {
		return nil, err
	}
	h, err := obj.Header()
	if err != nil {
		return nil, err
	}
	hash, err := obj.Hash()
	if err != nil || hash != e.Hash {
		return nil, ErrInvalid
	}
	a := p.Authority
	expected := colabmodel.ObjectContext{Space: a.Space, Page: a.Page, Epoch: number(a.Policy.Epoch), Kind: "update", Namespace: string(e.Namespace), AuthorDevice: e.Stream.ID, MembershipRevision: h.Context.MembershipRevision, StreamSeq: number(e.Sequence), PrevHash: e.Previous}
	if checkpoint {
		expected.Kind = "checkpoint"
	}
	rev, _ := colabmodel.Decimal(expected.MembershipRevision, false)
	cert, err := a.Writer(p.Devices[e.Stream.ID], e.Stream.ID, expected.Namespace, rev, nil)
	if err != nil {
		return nil, err
	}
	if !a.AdmitsPrefix(cert, h, e.Hash, rev) {
		return nil, ErrInvalid
	}
	if h.CoveredDevice == nil {
		return obj.OpenObject(expected, p.Secret, cert.SigningKey)
	}
	if !checkpoint || *h.CoveredDevice != e.Stream.ID {
		return nil, ErrInvalid
	}
	expected.Kind = "fold"
	expected.AuthorDevice = h.Context.AuthorDevice
	signer, err := a.Writer(p.Devices[expected.AuthorDevice], expected.AuthorDevice, expected.Namespace, rev, nil)
	if err != nil || signer.IssuerKind != "member" || cert.IssuerKind != "member" || signer.IssuerID != a.Head.OwnerMember.ID || cert.IssuerID != signer.IssuerID || !a.AdmitFold(expected.AuthorDevice, hash) {
		return nil, ErrInvalid
	}
	anchor, err := colabmodel.ParseObjectBytes(p.Streams[e.Stream.ID].Anchors[e.Sequence].Bytes)
	if err != nil || colabmodel.CheckFoldAnchor(h, anchor, cert.SigningKey) != nil {
		return nil, ErrInvalid
	}
	return obj.OpenFold(expected, e.Stream.ID, p.Secret, signer.SigningKey)
}

// Read returns the page's current view. It folds the page only when the store
// no longer holds exactly what the last fold decoded.
func (o *Owner) Read(ctx context.Context, page string) (*View, error) {
	p, err := o.Store.Snapshot(ctx, o.Key, page)
	if err != nil {
		return nil, err
	}
	if p.Authority.Policy.Deleted {
		o.views.drop(page)
		return nil, ErrInvalid
	}
	if v := o.views.at(p); v != nil {
		return v, nil
	}
	v, err := o.foldSnapshot(ctx, p)
	if err != nil {
		return nil, err
	}
	o.views.retain(v)
	return v, nil
}
func (o *Owner) foldSnapshot(ctx context.Context, p *colabstore.PageSnapshot) (*View, error) {
	if p.Authority.Policy.Deleted {
		return nil, ErrInvalid
	}
	baseline, err := o.baseline(ctx, p)
	if err != nil {
		return nil, err
	}
	v := &View{snapshot: p, Revision: p.Revision, Own: map[string]Object{}, batch: colabdecoder.Batch{Namespace: "content", Baseline: baseline}, streams: map[string]map[colabstore.Namespace][][]byte{}}
	threads := 0
	for _, id := range slices.Sorted(maps.Keys(p.Streams)) {
		stream := p.Streams[id]
		parts := map[colabstore.Namespace][][]byte{}
		v.streams[id] = parts
		for ns, cp := range stream.Checkpoints {
			raw, err := openEntry(p, cp, true)
			if err != nil {
				return nil, err
			}
			parts[ns] = append(parts[ns], raw)
		}
		for _, e := range stream.Updates {
			raw, err := openEntry(p, e, false)
			if err != nil {
				return nil, err
			}
			parts[e.Namespace] = append(parts[e.Namespace], raw)
		}
		v.batch.Updates = append(v.batch.Updates, parts[colabstore.Content]...)
		if updates := parts[colabstore.Own]; len(updates) > 0 {
			reply, err := o.Decoder.Decode(colabdecoder.Batch{Namespace: "own", Updates: updates}, stopped(ctx))
			if err != nil {
				return nil, err
			}
			own := object(reply.Projection)
			if !scoped(own, p.Authority, id) {
				return nil, ErrInvalid
			}
			threads += len(object(own["threads"]))
			if threads > 1000 {
				return nil, colabstore.ErrCapacity
			}
			v.Own[id] = own
		}
	}
	reply, err := o.Decoder.Decode(v.batch, stopped(ctx))
	if err != nil {
		return nil, err
	}
	v.Content = object(reply.Projection)
	return v, nil
}
func scoped(own Object, a *colabmodel.Authority, id string) bool {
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

// ReadHead returns the page epoch and membership head of this exact fold.
func (v *View) ReadHead() (string, colabmodel.PublicationHead) {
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
