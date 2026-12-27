package page

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"maps"
	"slices"
	"time"
)

// ErrBaseline reports a page whose content could not be written for a new
// epoch. The page keeps its epoch, content and access.
var ErrBaseline = errors.New("the page's content could not be prepared for a new epoch; nothing was changed")

// Transition changes a page's policy. A deletion can take edits of other pages
// with it, which are committed in the same step or not at all.
func (o *Owner) Transition(ctx context.Context, v *View, operation, action string, body Object, by *colabstore.DeleteActor, with ...*Publication) ([]byte, error) {
	if len(with) > 0 && action != "page.delete" {
		return nil, ErrInvalid
	}
	a := v.snapshot.Authority
	if action == "page.share" {
		if len(body) != 1 {
			return nil, ErrInvalid
		}
		now := uint64(time.Now().UnixMilli())
		return o.Store.ChangeShare(ctx, o.Key, v.snapshot, operation, str(body["mode"]), o.rotation(ctx, now, true))
	}
	switch action {
	case "page.archive", "page.unarchive", "page.delete", "page.history", "retention.set":
	default:
		return nil, ErrInvalid
	}
	payload := maps.Clone(body)
	if payload == nil {
		payload = Object{}
	}
	payload["pageId"] = a.Page
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	statement, err := o.Key.SignStatement(&a.Head, action, raw)
	if err != nil {
		return nil, err
	}
	out, err := o.Store.Transition(ctx, o.Key, v.snapshot, statement, nil, operation, by, jointly(with)...)
	if err == nil && action == "page.delete" && o.Pages != nil {
		o.Pages.Delete(ctx, a.Page)
	}
	if err == nil && action == "page.delete" && o.Deleted != nil {
		o.Deleted(ctx, a.Page)
	}
	return out, err
}

func (o *Owner) AdvanceEpoch(ctx context.Context, v *View, operation string, now uint64) ([]byte, error) {
	return o.rotate(ctx, v, now, true, func(statement *colabmodel.StatementEnvelope, change *colabstore.EpochChange) ([]byte, error) {
		return o.Store.Transition(ctx, o.Key, v.snapshot, statement, change, operation, nil)
	})
}

// RevokeRemote ends a device's access; see colabstore.
func (o *Owner) RevokeRemote(ctx context.Context, id string, grant uint64) (bool, error) {
	return o.Store.RevokeRemote(ctx, id, grant)
}

// ErrKeyStuck reports a page that cannot get the new key it needs, and so takes
// no edits. Reading it goes on, and the next edit tries again.
var ErrKeyStuck = errors.New("COLAB_PAGE_READ_ONLY")

// FreshKey gives a page the new key it needs before anything is written to it,
// and reports whether it did. Every writer calls it before it reads the page.
func (o *Owner) FreshKey(ctx context.Context, page string) (bool, error) {
	changed, err := o.Store.ChangeDueKey(ctx, o.Key, page, o.rotation(ctx, uint64(time.Now().UnixMilli()), false))
	if err != nil {
		return false, fmt.Errorf("%w: page %s could not be updated and takes no edits for now: %w", ErrKeyStuck, page, err)
	}
	if changed && o.Rekeyed != nil {
		o.Rekeyed(page)
	}
	return changed, nil
}

// ReadToWrite is Read for a caller that is about to write the page.
func (o *Owner) ReadToWrite(ctx context.Context, page string) (*View, error) {
	if _, err := o.FreshKey(ctx, page); err != nil {
		return nil, err
	}
	return o.Read(ctx, page)
}

// rotation changes one page's key inside the store's transaction.
func (o *Owner) rotation(ctx context.Context, now uint64, crowded bool) func(*colabstore.PageSnapshot, colabstore.CommitRotation) error {
	return func(p *colabstore.PageSnapshot, commit colabstore.CommitRotation) error {
		v, err := o.foldSnapshot(ctx, p)
		if err != nil {
			return err
		}
		_, err = o.rotate(ctx, v, now, crowded, commit)
		return err
	}
}

// ChangeLink adds, removes or resets a link principal.
func (o *Owner) ChangeLink(ctx context.Context, operation string, expected uint64, remove string, add *colabstore.LinkSpec) ([]byte, error) {
	return o.Store.ChangeLink(ctx, o.Key, operation, expected, remove, add)
}

// rotate prepares a page's next epoch. crowded also drops the oldest deleted
// blocks of a crowded page before their time is up, for a change that the owner
// asked for; one that follows from ending access shortens nobody's time.
func (o *Owner) rotate(ctx context.Context, v *View, now uint64, crowded bool, commit colabstore.CommitRotation) ([]byte, error) {
	p := v.snapshot
	a := p.Authority
	if !a.Policy.Writable() || p.Frozen || now > colabmodel.MaxTimestamp {
		return nil, ErrInvalid
	}
	content := maps.Clone(v.Content)
	if blocks := object(content["blocks"]); blocks != nil {
		content["blocks"] = colabschema.PurgeBlocks(blocks, now, crowded)
	}
	update, err := o.Decoder.Baseline(content, stopped(ctx))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	source := v.Content["html"].(string)
	title, ok := object(v.Content["meta"])["title"].(string)
	if !ok {
		return nil, ErrInvalid
	}
	raw, err := json.Marshal(baselineBody{source, binary(update)})
	if err != nil {
		return nil, err
	}
	c := colabmodel.ObjectContext{Space: a.Space, Page: a.Page, Epoch: number(a.Policy.Epoch + 1), Kind: "html", Namespace: "content", AuthorDevice: a.Head.OwnerMember.ID, MembershipRevision: number(a.Head.Revision + 1), StreamSeq: "0"}
	var change colabstore.EpochChange
	rand.Read(change.Secret[:])
	defer clear(change.Secret[:])
	change.Baseline, err = o.Key.SealBaseline(c, change.Secret, raw)
	if err != nil {
		return nil, err
	}
	hash, err := change.Baseline.Hash()
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(source))
	commitment := colabdecoder.Commitment([]byte(source), update)
	descriptor := colabmodel.BaselineDescriptor{PageID: a.Page, Epoch: c.Epoch, SourceDigest: binary(digest[:]), BaselineCommitment: binary(commitment[:]), Title: &title, ObjectEnvelopeHash: binary(hash[:]), MembershipRevision: c.MembershipRevision}
	devices := maps.Clone(p.Devices)
	for id := range p.Revoked {
		delete(devices, id)
	}
	targets, err := a.EpochTargets(devices, now)
	if err != nil {
		return nil, err
	}
	wraps := []json.RawMessage{}
	for _, k := range slices.SortedFunc(maps.Keys(targets), func(l, r [2]string) int { return cmp.Or(cmp.Compare(l[0], r[0]), cmp.Compare(l[1], r[1])) }) {
		envelope, err := o.Key.SealWrap(colabmodel.WrapHeader{Space: a.Space, Page: a.Page, Epoch: c.Epoch, RecipientKind: k[0], RecipientID: k[1], RecipientKey: targets[k], SignerKey: o.Key.OwnerPublic(), MembershipRevision: c.MembershipRevision}, change.Secret)
		if err != nil {
			return nil, err
		}
		wire, err := envelope.JSON()
		if err != nil {
			return nil, err
		}
		wraps = append(wraps, wire)
	}
	cuts := []colabmodel.StatementCut{}
	for _, cut := range p.Cuts {
		wire, err := cut.Encode()
		if err != nil {
			return nil, err
		}
		cuts = append(cuts, colabmodel.StatementCut{PageID: a.Page, Epoch: number(a.Policy.Epoch), Namespace: cut.Namespace, Cut: binary(wire)})
	}
	payload, err := json.Marshal(Object{"pageId": a.Page, "epoch": c.Epoch, "baseline": descriptor, "cuts": cuts, "wraps": wraps})
	if err != nil {
		return nil, err
	}
	statement, err := o.Key.SignStatement(&a.Head, "epoch.advance", payload)
	if err != nil {
		return nil, err
	}
	return commit(statement, &change)
}
