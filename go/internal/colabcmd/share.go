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
	var words []string
	flags := map[string]string{}
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if !strings.HasPrefix(arg, "--") {
			words = append(words, arg)
			continue
		}
		key, value, joined := strings.Cut(arg, "=")
		switch key {
		case "--operation-id", "--expected-revision", "--sign-key", "--enc-key", "--role", "--link-id", "--seed-file":
		default:
			return errInputInvalid
		}
		if !joined && len(args) > 0 {
			value, args = args[0], args[1:]
		}
		if value == "" || flags[key] != "" || (key == "--seed-file" && !joined && strings.HasPrefix(value, "--")) {
			return errInputInvalid
		}
		flags[key] = value
	}
	operation, revision := flags["--operation-id"], flags["--expected-revision"]
	if operation != "" && !colabmodel.ValidGeneratedID(operation) {
		return errInputInvalid
	}
	if _, ok := colabmodel.Decimal(revision, false); revision != "" && !ok {
		return errInputInvalid
	}
	args = words
	if len(args) > 0 && args[0] == "member" {
		if flags["--role"] != "" || flags["--seed-file"] != "" || flags["--link-id"] != "" {
			return errInputInvalid
		}
		return c.shareMember(ctx, args, flags, yes >= 0)
	}
	if flags["--sign-key"] != "" || flags["--enc-key"] != "" {
		return errInputInvalid
	}
	if len(args) > 0 && args[0] == "link" {
		return c.shareLink(ctx, args[1:], flags, yes >= 0)
	}
	if flags["--link-id"] != "" || flags["--role"] != "" || flags["--seed-file"] != "" {
		return errInputInvalid
	}
	if operation == "" {
		operation = newID()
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
			if revision == "" {
				revision = catalog.Revision
			}
			m = serve.Management{Space: catalog.Space, Page: id, Revision: revision, ID: operation, Operation: op, Payload: base64.RawURLEncoding.EncodeToString(payload)}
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
	// Member changes and audience reductions can also advance page epochs.
	rotates := m.Operation == "page.share" || m.Operation == "member.add" || m.Operation == "member.remove"
	if !ok || len(hash) != 32 || !valid || !next || after <= before || !rotates && after != before+1 {
		return errors.New("COLAB_OUTCOME_UNKNOWN")
	}
	if !c.json {
		if m.Operation == "retention.set" {
			return c.retentionReceipt(m, ack.MembershipHead)
		}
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

func (c *command) pagePolicy(ctx context.Context, verb string, args []string) error {
	var selector, operation, revision, days string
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
				return errInputInvalid
			}
		case arg == "--expected-revision" && revision == "" && len(args) > 0:
			revision, args = args[0], args[1:]
			if _, ok := colabmodel.Decimal(revision, false); !ok {
				return errInputInvalid
			}
		case selector == "" && arg != "" && !strings.HasPrefix(arg, "-"):
			selector = arg
		case verb == "retention" && days == "" && selector != "" && arg != "":
			days = arg
		default:
			return errInputInvalid
		}
	}
	if selector == "" {
		return errInputInvalid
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
		action := "page." + verb
		fields := object{"pageId": id}
		if verb == "retention" {
			if days == "" {
				return c.readRetention(catalog, id)
			}
			action = "retention.set"
			fields["days"] = nil
			if days != "forever" {
				n, ok := colabmodel.Decimal(days, false)
				if !ok || n > colabmodel.MaxTimestamp {
					return errInputInvalid
				}
				fields["days"] = n
			}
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
		payload, err := json.Marshal(fields)
		if err != nil {
			return err
		}
		m = serve.Management{Space: catalog.Space, Page: id, Revision: revision, ID: operation, Operation: action, Payload: base64.RawURLEncoding.EncodeToString(payload)}
		return nil
	})
	if err != nil {
		return err
	}
	if verb == "retention" && days == "" {
		return nil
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
func (c *command) shareLink(ctx context.Context, args []string, flags map[string]string, yes bool) error {
	if len(args) < 2 {
		return colabstore.ErrInvalid
	}
	verb, selector, args := args[0], args[1], args[2:]
	if verb == "ls" || verb == "list" {
		if len(args) != 0 || yes || len(flags) != 0 {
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
	var link string
	role, linkID := flags["--role"], flags["--link-id"]
	switch verb {
	case "add":
		if len(args) != 0 || role != "" && !slices.Contains([]string{"viewer", "commenter", "editor"}, role) {
			return errInputInvalid
		}
	case "remove", "reset":
		if len(args) != 1 || !colabmodel.ValidGeneratedID(args[0]) || role != "" || verb == "remove" && (linkID != "" || flags["--seed-file"] != "") {
			return errInputInvalid
		}
		link = args[0]
	default:
		return errInputInvalid
	}
	if linkID != "" && !colabmodel.ValidGeneratedID(linkID) {
		return errInputInvalid
	}
	op, revision := flags["--operation-id"], flags["--expected-revision"]
	expected, _ := colabmodel.Decimal(revision, false)
	frozen := revision != "" && op != ""
	if op == "" {
		op = newID()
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
			// A revoked grant has no live role. Only an older frozen retry
			// may use its last assigned role to reconstruct the receipt digest.
			grants := snap.Authority.PagePrincipals("link")
			index := slices.IndexFunc(grants, func(g colabmodel.PagePrincipal) bool { return g.ID == link })
			if index < 0 || grants[index].Revoked && (!frozen || expected >= snap.Authority.Head.Revision) {
				return fmt.Errorf("%w: link %s is not a live link of page %s", colabstore.ErrInvalid, link, id)
			}
			pages, role = grants[index].Pages, grants[index].Role
		}
		if role == "" {
			role = "viewer"
		}
		if verb != "remove" {
			if linkID == "" {
				linkID = newID()
			}
			seed, e := c.linkSeed(flags["--seed-file"])
			if e != nil {
				return e
			}
			created = object{"linkId": linkID, "role": role, "pages": pages, "seed": seed}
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
		if revision == "" {
			revision = catalog.Revision
		}
		m.Space, m.Page, m.Revision, m.ID, m.Payload = catalog.Space, id, revision, op, base64.RawURLEncoding.EncodeToString(raw)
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
		if created != nil && err == nil {
			reader := out["readerPath"]
			if url, ok := out["readerUrl"]; ok {
				reader = url
			}
			_, err = fmt.Fprintln(c.out, "reader link", reader)
		}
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

// shareMember uses the complete signed assignment for an existing member.
// The page operand selects the grant, never a subset of the affected pages.
func (c *command) shareMember(ctx context.Context, words []string, flags map[string]string, yes bool) error {
	if len(words) < 4 || words[0] != "member" {
		return errInputInvalid
	}
	action, selector, member := words[1], words[2], words[3]
	op, revision := flags["--operation-id"], flags["--expected-revision"]
	if !colabmodel.ValidGeneratedID(member) {
		return errInputInvalid
	}
	if op == "" {
		op = newID()
	}
	var role string
	switch action {
	case "role", "add":
		if len(words) != 5 || colabstore.MemberRoleRank(words[4]) == 0 {
			return errInputInvalid
		}
		role = words[4]
	case "remove":
		if len(words) != 4 {
			return errInputInvalid
		}
	default:
		return errInputInvalid
	}
	if action != "add" && (flags["--enc-key"] != "" || flags["--sign-key"] != "") {
		return errInputInvalid
	}
	var m serve.Management
	err := serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		cat, err := o.Store.Catalog(ctx, o.Key)
		if err != nil {
			return err
		}
		id, err := resolvePage(cat, selector)
		if err != nil {
			return err
		}
		if revision == "" {
			revision = cat.Revision
		}
		payload := object{"memberId": member}
		if role != "" {
			payload["role"] = role
		}
		confirm := action == "add"
		if action == "add" {
			payload["signKey"], payload["encKey"], payload["pages"] = flags["--sign-key"], flags["--enc-key"], []string{id}
		} else {
			snap, err := o.Store.Snapshot(ctx, o.Key, id)
			if err != nil {
				return err
			}
			if snap.Authority.PublicationHead().Revision != cat.Revision {
				return colabstore.ErrConflict
			}
			grant, ok := snap.Authority.Principal("member", member)
			if !ok || !slices.Contains(grant.Pages, id) {
				return errors.New("COLAB_PAGE_NOT_FOUND")
			}
			payload["pages"] = grant.Pages
			confirm = colabstore.MemberRoleRank(role) > colabstore.MemberRoleRank(grant.Role)
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		if action == "add" {
			enc, ok := colabmodel.Binary(flags["--enc-key"], 32)
			if _, err := colabmodel.DecodeStatementPayload("member.add", raw); err != nil || !ok || len(enc) != 32 || [32]byte(enc) == [32]byte{} {
				return errInputInvalid
			}
		}
		if confirm && !yes {
			return errors.New("COLAB_CONFIRMATION_REQUIRED")
		}
		m = serve.Management{Space: cat.Space, Page: id, Operation: "member." + action, ID: op, Revision: revision, Payload: base64.RawURLEncoding.EncodeToString(raw)}
		return nil
	})
	if err != nil {
		return err
	}
	return c.submitTransition(ctx, m, strings.TrimSpace("member "+action+" "+member+" "+role))
}

// linkSeed accepts only a canonical 32-byte value.
func (c *command) linkSeed(path string) (string, error) {
	if path == "" {
		var seed [32]byte
		defer clear(seed[:])
		rand.Read(seed[:])
		return base64.RawURLEncoding.EncodeToString(seed[:]), nil
	}
	raw, err := serve.ReadLinkSeed(c.stdin, path)
	if err != nil {
		return "", fmt.Errorf("%w: %v", errInputInvalid, err)
	}
	defer clear(raw)
	value := strings.TrimRight(string(raw), "\r\n")
	decoded, ok := colabmodel.Binary(value, 32)
	defer clear(decoded)
	if !ok || len(decoded) != 32 {
		return "", fmt.Errorf("%w: Seed must be canonical base64url seed32.", errInputInvalid)
	}
	return value, nil
}
