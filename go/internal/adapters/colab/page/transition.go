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
	"maps"
	"slices"
	"time"
)

// ErrBaseline reports a page whose content could not be written for a new
// epoch. The page keeps its epoch, content and access.
var ErrBaseline = errors.New("the page's content could not be prepared for a new epoch; nothing was changed")

func (o *Owner) Transition(ctx context.Context, v *View, operation, action string, body Object, by *colabstore.DeleteActor) ([]byte, error) {
	a := v.snapshot.Authority
	if action == "page.share" {
		if len(body) != 1 {
			return nil, ErrInvalid
		}
		now := uint64(time.Now().UnixMilli())
		return o.Store.ChangeShare(ctx, o.Key, v.snapshot, operation, str(body["mode"]), func(p *colabstore.PageSnapshot, commit colabstore.CommitRotation) error {
			v, err := o.foldSnapshot(ctx, p)
			if err != nil {
				return err
			}
			_, err = o.rotate(ctx, v, now, commit)
			return err
		})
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
	return o.Store.Transition(ctx, o.Key, v.snapshot, statement, nil, operation, by)
}

func (o *Owner) AdvanceEpoch(ctx context.Context, v *View, operation string, now uint64) ([]byte, error) {
	return o.rotate(ctx, v, now, func(statement *colabmodel.StatementEnvelope, change *colabstore.EpochChange) ([]byte, error) {
		return o.Store.Transition(ctx, o.Key, v.snapshot, statement, change, operation, nil)
	})
}

func (o *Owner) RevokeRemote(ctx context.Context, id string, grant, now uint64) (bool, error) {
	return o.Store.RevokeRemote(ctx, o.Key, id, grant, func(p *colabstore.PageSnapshot, commit colabstore.CommitRotation) error {
		v, err := o.foldSnapshot(ctx, p)
		if err != nil {
			return err
		}
		_, err = o.rotate(ctx, v, now, commit)
		return err
	})
}

// ChangeLink adds, removes or resets a link principal. A removal advances
// every page the link could read under the same owner transaction.
func (o *Owner) ChangeLink(ctx context.Context, operation string, expected uint64, remove string, add *colabstore.LinkSpec, now uint64) ([]byte, error) {
	return o.Store.ChangeLink(ctx, o.Key, operation, expected, remove, add, func(p *colabstore.PageSnapshot, commit colabstore.CommitRotation) error {
		v, err := o.foldSnapshot(ctx, p)
		if err != nil {
			return err
		}
		_, err = o.rotate(ctx, v, now, commit)
		return err
	})
}

// ChangeMember adds, removes or re-roles one member, advancing the epochs
// the change needs.
func (o *Owner) ChangeMember(ctx context.Context, operation string, expected uint64, c colabstore.MemberChange, now uint64) ([]byte, error) {
	return o.Store.ChangeMember(ctx, o.Key, operation, expected, c, func(p *colabstore.PageSnapshot, commit colabstore.CommitRotation) error {
		v, err := o.foldSnapshot(ctx, p)
		if err != nil {
			return err
		}
		_, err = o.rotate(ctx, v, now, commit)
		return err
	})
}

func (o *Owner) rotate(ctx context.Context, v *View, now uint64, commit colabstore.CommitRotation) ([]byte, error) {
	p := v.snapshot
	a := p.Authority
	if !a.Policy.Writable() || p.Frozen || now > colabmodel.MaxTimestamp {
		return nil, ErrInvalid
	}
	content := maps.Clone(v.Content)
	if blocks := object(content["blocks"]); blocks != nil {
		content["blocks"] = purge(blocks, now)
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

func purge(blocks Object, now uint64) Object {
	kept := maps.Clone(blocks)
	children := map[string][]string{}
	var deleted []string
	for id, value := range blocks {
		b := object(value)
		parent := str(b["parent"])
		children[parent] = append(children[parent], id)
		if b["deleted"] != nil {
			deleted = append(deleted, id)
		}
	}
	timestamp := func(id string) int64 {
		n, _ := object(blocks[id])["deleted"].(json.Number)
		at, _ := n.Int64()
		return at
	}
	slices.SortFunc(deleted, func(a, b string) int { return cmp.Or(cmp.Compare(timestamp(a), timestamp(b)), cmp.Compare(a, b)) })
	for _, id := range deleted {
		if len(kept) <= 2048*3/4 && now <= uint64(timestamp(id))+7*24*60*60*1000 {
			break
		}
		todo := []string{id}
		for len(todo) > 0 {
			k := todo[0]
			todo = todo[1:]
			if kept[k] != nil {
				delete(kept, k)
				todo = append(todo, children[k]...)
			}
		}
	}
	return kept
}
