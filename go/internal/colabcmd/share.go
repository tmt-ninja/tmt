package colabcmd

import (
	"context"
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
	}
	if json.Unmarshal(raw, &ack) != nil || ack.OperationID != m.ID {
		return errors.New("COLAB_OUTCOME_UNKNOWN")
	}
	hash, ok := colabmodel.Binary(ack.MembershipHead.StatementHash, 32)
	before, valid := colabmodel.Decimal(m.Revision, false)
	after, next := colabmodel.Decimal(ack.MembershipHead.Revision, false)
	if !ok || len(hash) != 32 || !valid || !next || after != before+1 {
		return errors.New("COLAB_OUTCOME_UNKNOWN")
	}
	if !c.json {
		_, err = fmt.Fprintln(c.out, m.Page, description)
		return err
	}
	return c.print(object{"pageId": m.Page, "operationId": m.ID, "expectedRevision": m.Revision, "membershipHead": ack.MembershipHead})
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
	return c.submitTransition(ctx, m, verb)
}
