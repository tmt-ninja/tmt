package serve

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// canonicalJSON is the browser's canonical(): keys sorted, compact, with
// no HTML escaping, as JSON.stringify writes it.
func canonicalJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// metadataOperation is the owner operation that settles one editor metadata
// request, domain-separated as Rust's edit_request::metadata::operation.
func metadataOperation(pageID, epoch, writer, request string) string {
	raw, _ := canonicalJSON([]string{"tmt-colab-editor-metadata-v1", pageID, epoch, writer, request})
	sum := sha256.Sum256(raw)
	sum[6] = sum[6]&15 | 64
	sum[8] = sum[8]&63 | 128
	h := hex.EncodeToString(sum[:16])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func outcomeKey(writer, operation string) string { return writer + ":" + operation + ":edit-result" }

type metadataRequest struct {
	writer, operation string
	record            object
}

// ownerDevices are the writers whose own records speak for the owner.
func ownerDevices(snap *colabstore.PageSnapshot) map[string]bool {
	out := map[string]bool{}
	for id, chain := range snap.Devices {
		if cert, err := chain.Certificate(); err == nil && cert.IssuerKind == "member" && cert.IssuerID == snap.Authority.Head.OwnerMember.ID {
			out[id] = true
		}
	}
	return out
}

// resultPublished reports whether an owner device already holds the result.
func resultPublished(v *page.View, owners map[string]bool, key string) bool {
	for writer := range owners {
		messages, _ := v.Own[writer]["messages"].(object)
		if _, ok := messages[key]; ok {
			return true
		}
	}
	return false
}

func rejected(op, code, message string) object {
	return object{"operationId": op, "state": "rejected", "code": code, "message": message}
}

const staleBase = "Page changed since the editing base; read it again before writing."

// settleMetadata decides one version 2 request (a creator or question
// action) as Rust's settle_metadata does: the owner applies it only while
// the link may edit and the page still shows the target the editor saw,
// records the terminal result, then publishes it as an edit-result. It
// reports false when the request stays undecided.
func (s *Server) settleMetadata(ctx context.Context, sc scope, snap *colabstore.PageSnapshot, v *page.View, epoch uint64, r metadataRequest) bool {
	op := metadataOperation(sc.Page, sc.Epoch, r.writer, r.operation)
	stored, err := s.owner.Store.EditResult(ctx, sc.Page, epoch, r.writer, r.operation)
	if err != nil {
		return false
	}
	if stored == nil {
		terminal := s.decideMetadata(ctx, sc, snap, v, op, r)
		if terminal == nil {
			return false
		}
		canonical, err := canonicalJSON(r.record)
		if err != nil {
			return false
		}
		digest := sha256.Sum256(canonical)
		result := object{"operationId": r.operation, "state": terminal["state"]}
		if terminal["state"] == "rejected" {
			result["code"], result["message"] = terminal["code"], terminal["message"]
		} else {
			result["revision"] = terminal["revision"]
		}
		record := object{"version": 1, "kind": "edit-result", "writer": r.writer, "operationId": r.operation, "requestSha256": encode(digest[:]), "result": result}
		state := "applied"
		switch {
		case terminal["code"] == "COLAB_STALE_BASE":
			state = "conflict"
		case terminal["state"] == "rejected":
			state = "refused"
		}
		if stored, err = json.Marshal(record); err != nil || s.owner.Store.DecideMetadata(ctx, sc.Page, epoch, r.writer, r.operation, state, stored) != nil {
			return false
		}
		if stored, err = s.owner.Store.EditResult(ctx, sc.Page, epoch, r.writer, r.operation); err != nil || stored == nil {
			return false
		}
	}
	var record object
	if json.Unmarshal(stored, &record) != nil {
		return false
	}
	return s.publishEditResult(ctx, sc, record) == nil
}

// decideMetadata applies the request, or returns its refusal; nil leaves
// it undecided (no verdict could be had now).
func (s *Server) decideMetadata(ctx context.Context, sc scope, snap *colabstore.PageSnapshot, v *page.View, op string, r metadataRequest) object {
	// A committed operation wins over a later stale target or grant loss.
	if out, err := s.owner.Store.Recorded(ctx, sc.Space, sc.Page, sc.Epoch, s.local.ID, op); err != nil {
		return nil
	} else if out != nil && out.Status == "committed" {
		return object{"operationId": op, "state": "committed", "revision": out.Revision}
	}
	now := readerNow()
	if _, err := snap.Authority.Writer(snap.Devices[r.writer], r.writer, "content", snap.Authority.Head.Revision, &now); err != nil {
		return rejected(op, "COLAB_DENIED", "The local writer is revoked or its certificate does not match the owner.")
	}
	action, _ := r.record["action"].(string)
	body, _ := r.record["body"].(object)
	meta, _ := v.Content["meta"].(object)
	var current any
	if action == "creator.set" {
		current = object{"creator": meta["creator"], "creationRecipient": meta["creationRecipient"]}
	} else {
		registry, _ := meta["questions"].([]any)
		for _, row := range registry {
			if entry, _ := row.(object); entry != nil && entry["id"] == body["id"] {
				current = entry
			}
		}
	}
	seen, err1 := canonicalJSON(r.record["target"])
	now2, err2 := canonicalJSON(current)
	if err1 != nil || err2 != nil {
		return nil
	}
	if !bytes.Equal(seen, now2) {
		return rejected(op, "COLAB_STALE_BASE", staleBase)
	}
	next := object{}
	for k, value := range body {
		next[k] = value
	}
	if action == "creator.set" {
		selector, _ := body["selector"].(string)
		agent, err := LookupIdentity(s.core, selector, func() bool { return ctx.Err() != nil })
		if err != nil {
			return identityRefusal(op, err)
		}
		next = object{"agent": agent}
	} else if err := s.resolveSelection(ctx, action, next); err != nil {
		return identityRefusal(op, err)
	}
	kind := "questions"
	if action == "creator.set" {
		kind = "creator"
	}
	edit := colabdecoder.ContentEdit{Structured: object{"kind": kind, "action": action, "body": next}}
	attribute(edit.Structured, r.writer)
	pub, err := s.owner.PrepareContent(ctx, v, s.local, op, edit)
	if err != nil {
		if errors.Is(err, colabstore.ErrCapacity) {
			return rejected(op, "COLAB_CAPACITY", "The write is larger than the page can take.")
		}
		return rejected(op, "COLAB_INVALID", "Invalid page source or input.")
	}
	if pub == nil {
		return object{"operationId": op, "state": "unchanged", "revision": v.Revision}
	}
	s.hub.Lock()
	defer s.hub.Unlock()
	data, accepted, err := s.owner.Commit(ctx, pub)
	if err != nil {
		return nil
	}
	var out colabstore.Outcome
	if json.Unmarshal(data, &out) != nil || out.Status != "committed" {
		return nil
	}
	if accepted == colabstore.New {
		s.announce(ctx, pub.Manifest())
	}
	return object{"operationId": op, "state": "committed", "revision": out.Revision}
}

func identityRefusal(op string, err error) object {
	if errors.Is(err, ErrIdentityUnknown) {
		return rejected(op, "COLAB_IDENTITY_UNKNOWN", "That identity was not found. Check the name or ID and try again.")
	}
	return rejected(op, "COLAB_IDENTITY_UNVERIFIED", "The identity could not be verified. Try again when the owner's identity directory is available.")
}

// publishEditResult signs the result into the serve's own stream; only the
// owner signs it, and a lost publication republishes the same record.
func (s *Server) publishEditResult(ctx context.Context, sc scope, record object) error {
	writer, _ := record["writer"].(string)
	operation, _ := record["operationId"].(string)
	if !colabmodel.ValidGeneratedID(writer) || !colabmodel.ValidGeneratedID(operation) {
		return colabstore.ErrInvalid
	}
	v, err := s.owner.Read(ctx, sc.Page)
	if err != nil {
		return err
	}
	pub, err := s.owner.PrepareOwn(ctx, v, s.local, newOperation(), []page.Record{{Root: "messages", Key: outcomeKey(writer, operation), Value: record}})
	if err != nil || pub == nil {
		return err
	}
	s.hub.Lock()
	defer s.hub.Unlock()
	_, accepted, err := s.owner.Commit(ctx, pub)
	if err == nil && accepted == colabstore.New {
		s.announce(ctx, pub.Manifest())
	}
	return err
}
