package colabcmd

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func (c *command) share(ctx context.Context, args []string) error {
	yes := slices.Index(args, "--yes")
	if yes >= 0 {
		args = slices.Delete(args, yes, yes+1)
	}
	if len(args) > 0 && args[0] == "link" {
		return c.shareLink(ctx, args[1:], yes >= 0)
	}
	if len(args) != 3 {
		return colabstore.ErrInvalid
	}
	kind, selector, mode := args[0], args[1], args[2]
	var op string
	var levels []string
	switch kind {
	case "mode":
		op, levels = "page.share", []string{"private", "link", "public"}
	case "history":
		op, levels = "page.history", []string{"current", "shared"}
	default:
		return colabstore.ErrInvalid
	}
	level := slices.Index(levels, mode)
	if level < 0 {
		return colabstore.ErrInvalid
	}
	var m serve.Management
	err := serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		catalog, err := o.Store.Catalog(ctx, o.Key)
		if err != nil {
			return err
		}
		id, err := resolvePage(catalog, selector)
		if err != nil {
			return err
		}
		for _, p := range catalog.Pages {
			if p.ID != id {
				continue
			}
			current := p.Sharing
			if kind == "history" {
				current = p.History
			}
			if level > slices.Index(levels, current) && yes < 0 {
				return errors.New("COLAB_CONFIRMATION_REQUIRED")
			}
			payload, err := json.Marshal(object{"pageId": id, "mode": mode})
			if err != nil {
				return err
			}
			m = serve.Management{Space: catalog.Space, Page: id, Revision: catalog.Revision, ID: newID(), Operation: op, Payload: base64.RawURLEncoding.EncodeToString(payload)}
			return nil
		}
		return errors.New("COLAB_PAGE_NOT_FOUND")
	})
	if err != nil {
		return err
	}
	return c.submitTransition(ctx, m, kind+" "+mode)
}

func (c *command) submitTransition(ctx context.Context, m serve.Management, description string) error {
	_, raw, err := serve.Manage(ctx, c.root, c.exe, m)
	if err != nil {
		return err
	}
	var ack struct {
		OperationID    string
		MembershipHead colabmodel.PublicationHead
		Storage        string
	}
	if json.Unmarshal(raw, &ack) != nil || ack.OperationID != m.ID {
		return errors.New("COLAB_OUTCOME_UNKNOWN")
	}
	hash, ok := colabmodel.Binary(ack.MembershipHead.StatementHash, 32)
	before, valid := colabmodel.Decimal(m.Revision, false)
	after, next := colabmodel.Decimal(ack.MembershipHead.Revision, false)
	// One statement, or more when a narrowing revokes links and advances epochs.
	if !ok || len(hash) != 32 || !valid || !next || after != before+1 && (m.Operation != "page.share" || after <= before) {
		return errors.New("COLAB_OUTCOME_UNKNOWN")
	}
	if !c.json {
		if _, err = fmt.Fprintln(c.out, m.Page, description); err != nil || ack.Storage == "" {
			return err
		}
		_, err = fmt.Fprintln(c.out, storageMessages[ack.Storage])
		return err
	}
	out := object{"pageId": m.Page, "operationId": m.ID, "expectedRevision": m.Revision, "membershipHead": ack.MembershipHead}
	if ack.Storage != "" {
		out["storage"] = ack.Storage
	}
	return c.print(out)
}

func (c *command) archive(ctx context.Context, verb string, args []string) error {
	var selector, operation, revision string
	yes := false
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		switch {
		case arg == "--yes" && !yes:
			yes = true
		case arg == "--operation-id" && operation == "" && len(args) > 0:
			operation, args = args[0], args[1:]
			if !colabmodel.ValidGeneratedID(operation) {
				return colabstore.ErrInvalid
			}
		case arg == "--expected-revision" && revision == "" && len(args) > 0:
			revision, args = args[0], args[1:]
			if _, ok := colabmodel.Decimal(revision, false); !ok {
				return colabstore.ErrInvalid
			}
		case selector == "" && arg != "" && !strings.HasPrefix(arg, "-"):
			selector = arg
		default:
			return colabstore.ErrInvalid
		}
	}
	if selector == "" {
		return colabstore.ErrInvalid
	}
	var m serve.Management
	var unchanged object
	err := serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		catalog, err := o.Store.Catalog(ctx, o.Key)
		if err != nil {
			return err
		}
		id, err := resolvePage(catalog, selector)
		// A delete retried under its operation names the page it deleted.
		if err != nil && err.Error() == "COLAB_PAGE_DELETED" && verb == "delete" && operation != "" {
			id, err = deletedPage(catalog, selector), nil
		}
		if err != nil {
			return err
		}
		if revision == "" {
			revision = catalog.Revision
		}
		if verb == "unarchive" && operation == "" && revision == catalog.Revision {
			snap, err := o.Store.Snapshot(ctx, o.Key, id)
			if err != nil {
				return err
			}
			a := snap.Authority
			if a.PublicationHead().Revision != revision {
				return colabstore.ErrConflict
			}
			if !a.Policy.Archived {
				unchanged = object{"pageId": id, "changed": false, "membershipHead": colabmodel.PublicationHead{Revision: revision, StatementHash: base64.RawURLEncoding.EncodeToString(a.Head.Hash[:])}}
				return nil
			}
		}
		if operation == "" {
			operation = newID()
		}
		payload, err := json.Marshal(object{"pageId": id})
		if err != nil {
			return err
		}
		m = serve.Management{Space: catalog.Space, Page: id, Revision: revision, ID: operation, Operation: "page." + verb, Payload: base64.RawURLEncoding.EncodeToString(payload)}
		return nil
	})
	if err != nil {
		return err
	}
	if unchanged != nil {
		if !c.json {
			_, err = fmt.Fprintln(c.out, unchanged["pageId"], "unchanged")
			return err
		}
		return c.print(unchanged)
	}
	if verb == "delete" {
		if label := serve.PublisherLabel(c.core, c.stop.Load); label != nil {
			m.Actor = *label
		}
	}
	return c.submitTransition(ctx, m, verb)
}

// shareLink adds, removes or resets one reader link. Only an add or reset
// prints the new seed, inside the reader link's fragment.
func (c *command) shareLink(ctx context.Context, args []string, yes bool) error {
	if len(args) < 2 {
		return colabstore.ErrInvalid
	}
	verb, selector, args := args[0], args[1], args[2:]
	if verb == "ls" || verb == "list" {
		if len(args) != 0 || yes {
			return colabstore.ErrInvalid
		}
		return serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
			catalog, err := o.Store.Catalog(ctx, o.Key)
			if err != nil {
				return err
			}
			id, err := resolvePage(catalog, selector)
			if err != nil {
				return err
			}
			v, err := o.Read(ctx, id)
			if err != nil {
				return err
			}
			detail := v.ManagementDetail()
			return c.print(object{"pageId": id, "membershipHead": detail["membershipHead"], "links": detail["links"]})
		})
	}
	var link, role, linkID string
	if verb == "remove" || verb == "reset" {
		if len(args) == 0 || !colabmodel.ValidGeneratedID(args[0]) {
			return colabstore.ErrInvalid
		}
		link, args = args[0], args[1:]
	} else if verb != "add" {
		return colabstore.ErrInvalid
	}
	for len(args) > 0 {
		if len(args) < 2 || verb != "add" {
			return colabstore.ErrInvalid
		}
		switch {
		case args[0] == "--role" && role == "" && slices.Contains([]string{"viewer", "commenter", "editor"}, args[1]):
			role = args[1]
		case args[0] == "--link-id" && linkID == "" && colabmodel.ValidGeneratedID(args[1]):
			linkID = args[1]
		default:
			return colabstore.ErrInvalid
		}
		args = args[2:]
	}
	var m serve.Management
	var created object
	err := serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		catalog, err := o.Store.Catalog(ctx, o.Key)
		if err != nil {
			return err
		}
		id, err := resolvePage(catalog, selector)
		if err != nil {
			return err
		}
		snap, err := o.Store.Snapshot(ctx, o.Key, id)
		if err != nil {
			return err
		}
		pages := []string{id}
		if link != "" {
			old, ok := snap.Authority.Principal("link", link)
			if !ok || old.Revoked {
				return fmt.Errorf("%w: link %s is not a live link of page %s", colabstore.ErrInvalid, link, id)
			}
			pages, role = old.Pages, old.Role
		}
		if role == "" {
			role = "viewer"
		}
		if verb != "remove" {
			if linkID == "" {
				linkID = newID()
			}
			var seed [32]byte
			rand.Read(seed[:])
			created = object{"linkId": linkID, "role": role, "pages": pages, "seed": base64.RawURLEncoding.EncodeToString(seed[:])}
			clear(seed[:])
			if !yes {
				return errors.New("COLAB_CONFIRMATION_REQUIRED")
			}
		}
		var payload object
		switch verb {
		case "add":
			payload, m.Operation = created, "link.add"
		default:
			payload, m.Operation = object{"linkId": link, "pages": pages, "replacement": created}, "link.remove"
			if created == nil {
				payload["replacement"] = nil
			}
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		m.Space, m.Page, m.Revision, m.ID, m.Payload = catalog.Space, id, catalog.Revision, newID(), base64.RawURLEncoding.EncodeToString(raw)
		return nil
	})
	if err != nil {
		return err
	}
	_, raw, err := serve.Manage(ctx, c.root, c.exe, m)
	if err != nil {
		return err
	}
	var ack struct {
		OperationID    string
		MembershipHead colabmodel.PublicationHead
	}
	if json.Unmarshal(raw, &ack) != nil || ack.OperationID != m.ID {
		return errors.New("COLAB_OUTCOME_UNKNOWN")
	}
	out := object{"pageId": m.Page, "operationId": m.ID, "expectedRevision": m.Revision, "membershipHead": ack.MembershipHead}
	if link != "" {
		out["linkId"] = link
	}
	if created != nil {
		out["linkId"] = created["linkId"]
		owner, err := c.ownerKey(ctx)
		if err != nil {
			return err
		}
		out["readerPath"] = fmt.Sprintf("/read/%s#v=1&space=%s&page=%s&link=%s&rev=%s&st=%s&seed=%s&root=%s&role=%s",
			created["linkId"], m.Space, m.Page, created["linkId"], ack.MembershipHead.Revision, ack.MembershipHead.StatementHash, created["seed"], owner, created["role"])
		// The door is looked up after the commit, so a slow answer never
		// delays the effect; without a running door only the path is printed.
		if door := serve.CreationDoor(c.core, c.stop.Load); door.Origin != "" {
			out["readerUrl"] = door.Origin + out["readerPath"].(string)
		}
	}
	if !c.json {
		_, err = fmt.Fprintln(c.out, m.Page, "link", verb, out["linkId"])
		return err
	}
	return c.print(out)
}

func (c *command) ownerKey(ctx context.Context) (string, error) {
	var owner string
	err := serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		key := o.Key.OwnerPublic()
		owner = base64.RawURLEncoding.EncodeToString(key[:])
		return nil
	})
	return owner, err
}

// storageMessages says what a delete did with the page's file data.
var storageMessages = map[string]string{
	"freed":       "✓ File data freed. A small fixed record remains.",
	"pending":     "… File data will be freed when Remote reconnects.",
	"unsupported": "! File data not freed.",
	"unknown":     "! File data not confirmed freed. Colab checks again when Remote reconnects.",
}
