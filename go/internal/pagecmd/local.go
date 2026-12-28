package pagecmd

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagecheck"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pagedecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
)

func newID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
func (c *command) local(ctx context.Context, args []string) error {
	args = withoutJSON(args)
	if len(args) > 0 && args[0] == "work" {
		return c.order(ctx, args[1:])
	}

	if len(args) > 1 && (args[0] == "ls" || args[0] == "list") && slices.Contains(args[1:], "--deleted") {
		var after uint64
		if len(args) == 4 && args[2] == "--after" {
			var ok bool
			if after, ok = pagemodel.Decimal(args[3], true); !ok {
				return errInputInvalid
			}
			args = args[:2]
		}
		if !c.json || len(args) != 2 {
			return errInputInvalid
		}
		return serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
			out, err := o.Store.DeletedPages(ctx, o.Key, after)
			if err != nil {
				return err
			}
			return c.print(out)
		})
	}
	if len(args) > 0 && args[0] == "resource" {
		return c.resource(ctx, args[1:])
	}
	if len(args) > 0 && args[0] == "project" {
		return c.project(ctx, args[1:])
	}
	if len(args) == 4 && args[0] == "threads" && (args[1] == "resolve" || args[1] == "reopen") {
		return c.threadStatus(ctx, args[1], args[2], args[3])
	}
	if len(args) >= 3 && (args[0] == "subpage" && args[1] != "ls" && args[1] != "list" || args[0] == "summary") {
		return c.work(ctx, args[0], args[1], args[2], args[3:])
	}
	if len(args) >= 3 && args[0] == "dashboard" && dashboardActions[args[1]] != "" {
		return c.dashboardAction(ctx, args[1], args[2], args[3:])
	}
	if len(args) >= 2 && args[0] == "export" {
		return c.export(ctx, args[1], args[2:])
	}
	if len(args) > 0 && args[0] == "attachment" {
		return c.attachment(ctx, args[1:])
	}
	if len(args) >= 3 && args[0] == "question" {
		return c.question(ctx, args[1], args[2], args[3:])
	}
	if len(args) > 0 && (args[0] == "pin" || args[0] == "unpin") {
		if len(args) != 2 {
			return errInputInvalid
		}
		return c.pin(ctx, args[1], args[0] == "pin")
	}
	// Deleting is permanent, so it needs --yes.
	if len(args) > 0 && args[0] == "delete" {
		if !slices.Contains(args, "--yes") {
			if done, err := c.confirmDelete(ctx, args[1:]); done || err != nil {
				return err
			}
			args = append(args, "--yes")
		}
		return c.pagePolicy(ctx, args[0], args[1:])
	}
	if len(args) > 0 && (args[0] == "archive" || args[0] == "unarchive" || args[0] == "retention") {
		return c.pagePolicy(ctx, args[0], args[1:])
	}
	if len(args) > 0 && args[0] == "share" {
		return c.share(ctx, args[1:])
	}
	if len(args) > 0 && args[0] == "design" {
		return c.design(ctx, args[1:])
	}
	if len(args) > 0 && args[0] == "template" {
		return c.template(ctx, args[1:])
	}
	if len(args) > 0 && args[0] == "open" {
		return c.open(ctx, args[1:])
	}
	if len(args) == 1 && args[0] == "spaces" {
		spaces := []object{}
		key, err := spacestore.ReadKeyring(c.root)
		if err == nil {
			defer key.Close()
			running, err := serving(c.root)
			if err != nil {
				return err
			}
			spaces = append(spaces, object{"spaceId": key.SpaceID(), "backend": "local", "running": running})
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return c.print(object{"spaces": spaces})
	}
	if len(args) > 0 && args[0] == "create" {
		return c.create(ctx, args[1:], "blocks")
	}
	if len(args) == 4 && args[0] == "dashboard" && args[1] == "create" && args[2] == "--title" {
		return c.create(ctx, args[2:], "shell")
	}
	if len(args) == 0 {
		return errUsage
	}
	if args[0] == "block" {
		return c.block(ctx, args[1:])
	}
	if args[0] == "board" {
		return c.board(ctx, args[1:])
	}
	if args[0] == "topic" {
		return c.topic(ctx, args[1:])
	}
	if args[0] == "storage" {
		return c.storage(ctx, args[1:])
	}
	if len(args) >= 2 {
		switch args[0] {
		case "lock", "unlock":
			return c.pageLock(ctx, args[0], args[1], args[2:])
		case "layout", "write":
			return c.pageEdit(ctx, args[0], args[1], args[2:])
		case "compact":
			if len(args) != 2 {
				return spacestore.ErrInvalid
			}
			id, err := c.expandPageID(ctx, args[1])
			if err != nil {
				return err
			}
			result, err := serve.Compact(ctx, c.root, c.exe, id)
			if err != nil {
				return err
			}
			return c.print(result)
		case "convert", "title", "icon", "set", "state", "creator":
			return c.metadata(ctx, args[0], args[1], args[2:])
		case "reclaim":
			return c.reclaim(ctx, args[1], args[2:])
		}
	}
	if len(args) >= 2 && args[0] == "patch" {
		return c.patch(ctx, args[1], args[2:])
	}
	if len(args) >= 2 && args[0] == "check" {
		return c.pageCheck(ctx, args[1:])
	}
	if args[0] == "ls" || args[0] == "list" {
		return c.listPages(ctx, args[1:])
	}
	var thread string
	if len(args) > 2 && args[0] == "threads" {
		switch {
		case len(args) == 4 && args[2] == "--thread":
			thread = args[3]
		case len(args) == 3 && strings.HasPrefix(args[2], "--thread="):
			thread = strings.TrimPrefix(args[2], "--thread=")
		}
		if thread == "" {
			return fmt.Errorf("%w: threads takes PAGE [--thread ID], or resolve or reopen PAGE THREAD; replies are written in the browser.", errInputInvalid)
		}
		if !pagemodel.ValidGeneratedID(thread) {
			return errInputInvalid
		}
		args = args[:2]
	}
	// --legacy reads the frozen HTML a converted page of blocks retains.
	var selection readSelection
	if len(args) > 2 && args[0] == "read" {
		var err error
		selection, err = parseReadSelection(args[2:])
		if err != nil {
			return err
		}
		args = args[:2]
	}
	dashboard := len(args) == 3 && args[0] == "dashboard" && args[1] == "read"
	subpages := len(args) == 3 && args[0] == "subpage" && (args[1] == "ls" || args[1] == "list")
	if subpages || dashboard {
		args = args[1:]
	}
	if len(args) != 2 || !subpages && args[0] != "read" && args[0] != "show" && args[0] != "threads" {
		return errUsage
	}
	return serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		// These also read sub-pages, so they take the catalog with the page.
		if len(args) == 2 && (subpages || args[0] == "show") {
			return c.inspectPage(ctx, o, args[1], subpages)
		}
		catalog, err := o.Store.Catalog(ctx, o.Key)
		if err != nil {
			return err
		}
		id, err := resolvePage(ctx, o, args[1])
		if err != nil {
			return err
		}
		v, err := o.Read(ctx, id)
		if err != nil {
			return err
		}
		if dashboard {
			meta, _ := v.Content["meta"].(object)
			if meta["pageType"] != "shell" {
				return spacestore.ErrInvalid
			}
			epoch, head := v.ReadHead()
			return c.print(object{"spaceId": catalog.Space, "pageId": id, "pageType": "shell", "title": meta["title"], "shell": meta["shell"], "epoch": epoch, "membershipHead": head, "revision": v.Revision})
		}
		source, _ := v.Content["html"].(string)
		if meta, _ := v.Content["meta"].(object); selection.legacy && (meta["pageType"] != "blocks" || meta["convertedAt"] == nil) {
			return spacestore.ErrInvalid
		}
		if args[0] == "threads" {
			conversations := v.Conversations()
			if thread != "" && !selectThread(&conversations, thread) {
				return errors.New("COLAB_STATE_MISSING")
			}
			if c.json {
				return c.print(conversations)
			}
			_, err = io.WriteString(c.out, conversations.Markdown())
			return err
		}
		if meta, _ := v.Content["meta"].(object); selection.active() && !selection.legacy && meta["pageType"] != nil {
			return sourceOnly(meta, "page read --grep, --lines or --out")
		}
		if selection.out != "" {
			return c.writeSource(v, id, source, selection)
		}
		if !c.json && selection.active() {
			return c.selectedSource(source, nil, selection)
		}
		if !c.json && args[0] == "read" {
			if meta, _ := v.Content["meta"].(object); !selection.legacy && meta["pageType"] == "blocks" {
				return fmt.Errorf("%w: This is a page of blocks, so it has no HTML source to print. Read it with `tmt page read %s --json`, or list its blocks with `tmt page block ls %[2]s --json`.", errInputInvalid, id)
			} else if meta["pageType"] == "shell" {
				return fmt.Errorf("%w: This is a dashboard, so it has no HTML source to print. Read it with `tmt page dashboard read %s --json`.", errInputInvalid, id)
			}
			_, err = io.WriteString(c.out, source)
			return err
		}
		local, seed, err := o.Store.LocalWriter(ctx, o.Key)
		clear(seed[:])
		if err != nil {
			return err
		}
		usage, err := v.Usage(local)
		if err != nil {
			return err
		}
		meta, _ := v.Content["meta"].(object)
		epoch, head := v.ReadHead()
		out := object{"spaceId": catalog.Space, "pageId": id, "revision": v.Revision, "source": source, "meta": meta, "blocks": v.Content["blocks"], "usage": usage, "state": manualState(meta), "epoch": epoch, "membershipHead": head}
		if locks := c.visibleLocks(ctx, v, local); len(locks) > 0 {
			out["editLocks"] = locks
		}
		out["questionStates"], err = o.QuestionStates(ctx, v, false)
		if err != nil {
			return err
		}
		for _, key := range []string{"title", "publisherAgent", "originalAuthor", "questions", "template", "fromTemplate"} {
			if value, ok := meta[key]; ok {
				out[key] = value
			}
		}
		if owner := pageschema.PageOwner(meta); owner != nil {
			out["owner"] = owner
		}
		if selection.active() {
			return c.selectedSource(source, out, selection)
		}
		return c.print(out)
	})
}

// Full IDs can go straight to operations which check page existence.
func (c *command) expandPageID(ctx context.Context, selector string) (string, error) {
	if pagemodel.ValidGeneratedID(selector) {
		return selector, nil
	}
	return c.pageID(ctx, selector)
}

// Resolve once, including tombstones in prefix matching. The publishing
// owner rechecks the current snapshot using only the full ID.
func (c *command) pageID(ctx context.Context, selector string) (string, error) {
	var id string
	err := serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		var err error
		id, err = resolvePage(ctx, o, selector)
		return err
	})
	return id, err
}

// The retired write command accepts its original options for diagnostics.
// Its file operand must never be opened, including when it names stdin.
func (c *command) pageEdit(ctx context.Context, verb, selector string, args []string) error {
	var kind string
	flags := map[string]string{}
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if verb == "layout" && kind == "" && !strings.HasPrefix(arg, "--") {
			if arg == "" {
				return errInputInvalid
			}
			kind = arg
			continue
		}
		key, value, joined := strings.Cut(arg, "=")
		if _, dup := flags[key]; dup {
			return errInputInvalid
		}
		switch {
		case verb == "write" && key == "--strict" && !joined:
			flags[key] = "true"
			continue
		case key == "--expected-revision", verb == "write" && key == "--file", verb == "layout" && key == "--reason":
		default:
			return errInputInvalid
		}
		if !joined {
			if len(args) == 0 || strings.HasPrefix(args[0], "--") {
				return errInputInvalid
			}
			value, args = args[0], args[1:]
		}
		flags[key] = value
	}
	revision, guarded := flags["--expected-revision"]
	if guarded && (!strings.HasPrefix(revision, "v1:") || !pagemodel.ValidObjectID(strings.TrimPrefix(revision, "v1:"))) {
		return errInputInvalid
	}
	if verb == "write" {
		if flags["--file"] == "" {
			return errInputInvalid
		}
		if _, err := c.pageID(ctx, selector); err != nil {
			return err
		}
		return fmt.Errorf("%w: Existing pages must use `tmt page patch`. Read `tmt page skill editing` for anchored edits; create a new page with `tmt page create --title TITLE --html --reason TEXT --file FILE`. Nothing was written.", errInputInvalid)
	}
	reason, given := flags["--reason"]
	reason = strings.TrimSpace(reason)
	switch kind {
	case "canvas":
		if reason == "" {
			return fmt.Errorf("%w: A canvas page draws its own frame, so say why: --reason \"<one line>\".", errInputInvalid)
		}
		if !pageschema.ValidMetaValue("layoutReason", reason) {
			return fmt.Errorf("%w: The reason is one line of text, at most 1024 bytes, without control characters.", errInputInvalid)
		}
	case "column", "full":
		if given {
			return fmt.Errorf("%w: --reason belongs to a canvas page; column and full pages need none.", errInputInvalid)
		}
	default:
		return errInputInvalid
	}
	id, err := c.expandPageID(ctx, selector)
	if err != nil {
		return err
	}
	return c.setLayout(ctx, id, kind, reason, revision)
}

func (c *command) setLayout(ctx context.Context, id, kind, reason, revision string) error {
	layout := object{"kind": kind}
	operation := newID()
	receipt := object{"layout": kind}
	if reason != "" {
		layout["reason"], receipt["layoutReason"] = reason, reason
	}
	publisher := serve.PublisherLabel(c.core, c.stop.Load)
	out, err := serve.Publish(ctx, c.root, c.exe, id, func(o *page.Owner, v *page.View, w page.Writer) (*page.Publication, error) {
		if revision != "" && revision != v.Revision {
			return nil, serve.ErrStaleBase
		}
		meta, _ := v.Content["meta"].(object)
		switch meta["pageType"] {
		case "blocks":
			return nil, errors.New("COLAB_STRUCTURED_PAGE")
		case "shell":
			return nil, fmt.Errorf("%w: This is a dashboard. Read it with `tmt page dashboard read PAGE --json`.", errInputInvalid)
		}
		source, ok := v.Content["html"].(string)
		if !ok {
			return nil, spacestore.ErrInvalid
		}
		if meta["layout"] == kind && meta["layoutReason"] == layout["reason"] {
			return nil, nil
		}
		return o.PrepareContent(ctx, v, w, operation, pagedecoder.ContentEdit{Source: source, PublisherAgent: publisher, Layout: layout})
	})
	if errors.Is(err, serve.ErrStaleBase) {
		return errors.New("COLAB_STALE_BASE")
	}
	if err != nil {
		return err
	}
	if c.json {
		return c.structuredReceipt(id, operation, out, nil, receipt)
	}
	title := "PAGE LAYOUT SET"
	if out.Status == "unchanged" {
		title = "PAGE UNCHANGED"
	}
	if kind == "column" {
		kind = "column (max 1280 px)"
	}
	detail := ""
	if reason != "" {
		detail = "\n  reason    " + reason
	}
	_, err = fmt.Fprintf(c.out, "%s\n  page      %s\n  layout    %s%s\n  revision  %s\n", title, id, kind, detail, out.Revision)
	return err
}

func (c *command) create(ctx context.Context, args []string, pageType string) error {
	fields := map[string]string{}
	invalid := errUsage
	for len(args) > 0 {
		name := args[0]
		args = args[1:]
		if _, duplicate := fields[name]; duplicate {
			return invalid
		}
		switch name {
		case "--html", "--structured", "--no-open", "--open", "--strict":
			fields[name] = "true"
		case "--title", "--layout", "--reason", "--file", "--project", "--template", "--creator":
			if len(args) == 0 {
				return invalid
			}
			fields[name] = args[0]
			args = args[1:]
		default:
			return invalid
		}
	}
	req := serve.Create{Page: newID(), Title: strings.TrimSpace(fields["--title"]), PageType: pageType, Project: fields["--project"]}
	var checks pagecheck.Report
	if _, named := fields["--project"]; named && !spacestore.ValidProject(req.Project) {
		return says(errInputInvalid, "The page was not created: a project name has 1 to 32 characters, with single spaces inside.")
	}
	if req.Title == "" {
		return says(errInputInvalid, "The page was not created: it needs a title. Add --title TITLE.")
	}
	if len(req.Title) > 256<<10 || !utf8.ValidString(req.Title) {
		return invalid
	}
	reason, kind, file := strings.TrimSpace(fields["--reason"]), fields["--layout"], fields["--file"]
	var door serve.Door
	_, named := fields["--template"]
	for _, key := range []string{"--file", "--layout", "--template", "--creator"} {
		if val, ok := fields[key]; ok && val == "" {
			return invalid
		}
	}
	if fields["--html"] != "" {
		if !pageschema.ValidMetaValue("layoutReason", reason) {
			return fmt.Errorf("%w: For a block page, omit --html and add content with tmt page block batch. To create HTML, give --reason with one line of text (at most 1024 bytes).", errInputInvalid)
		}
		if fields["--structured"] != "" || (named && (file != "" || kind != "")) {
			return invalid
		}
		req.PageType = ""
		door = serve.CreationDoor(c.core, c.stop.Load)
		req.ObserveCaller(c.core, door, c.stop.Load)
		if selector, ok := fields["--creator"]; ok {
			agent, _, err := c.selectAgent(selector)
			if err != nil {
				return err
			}
			req.Owner = agent
		}
		if named || (kind == "" && file == "") {
			if err := c.startTemplate(ctx, &req, fields["--template"]); err != nil {
				return err
			}
		} else {
			if kind == "" {
				kind = "column"
			}
			if !pageschema.ValidMetaValue("layout", kind) {
				return invalid
			}
			req.Layout = object{"kind": kind}
			if kind == "canvas" {
				req.Layout["reason"] = reason
			}
			if file != "" {
				raw, err := readSource(c.stdin, file)
				if err != nil {
					return err
				}
				req.Source = raw
			}
		}
		raw := req.Source
		// A new page has no attachments yet: every reference is unresolved.
		report, err := pagecheck.Check(raw)
		if err != nil {
			return fmt.Errorf("%w: Page source is over the page size cap.", spacestore.ErrCapacity)
		}
		if req.Template == "" && len(report.QuestionSources) > 0 {
			return errors.New("COLAB_QUESTION_UNREGISTERED")
		}
		report.ResolveReferences(make([]int, len(report.References)))
		if fields["--strict"] != "" && len(report.Findings) > 0 {
			return checkRefused(report, reportJSON(report, len(raw)), "The page")
		}
		checks = report
	} else {
		for _, name := range []string{"--template", "--file", "--layout", "--creator", "--reason", "--strict"} {
			if _, given := fields[name]; given {
				return says(errInputInvalid, "The page was not created: %s goes with an HTML page. For one, add --html --reason TEXT. For a page of blocks, leave %s out and add content with tmt page block batch.", name, name)
			}
		}
	}
	if fields["--open"] != "" && fields["--no-open"] != "" {
		return invalid
	}
	if fields["--html"] == "" {
		door = serve.CreationDoor(c.core, c.stop.Load)
		req.ObserveCaller(c.core, door, c.stop.Load)
	}
	out, err := c.commitCreation(ctx, req, door)
	if err != nil {
		return err
	}
	// --open asks the running door to open the committed page; the private
	// launch link goes only to the browser, never to the output.
	if fields["--open"] != "" && out["link"] != nil {
		out["opened"] = serve.Launch(c.core, c.stop.Load, out["path"].(string)) == nil
	}
	if req.Template != "" {
		out["template"] = req.Template
		if !named {
			out["templateDefault"] = true
		}
	}
	if req.Layout != nil {
		out["layout"] = req.Layout["kind"]
		if r := req.Layout["reason"]; r != nil {
			out["layoutReason"] = r
		}
	}
	out["warnings"] = findingsJSON(checks.Findings)
	out["hints"] = reportJSON(checks, 0)["hints"]
	return c.print(out)
}

// commitCreation creates one page through the owner and reports its link.
func (c *command) commitCreation(ctx context.Context, req serve.Create, door serve.Door) (object, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	m := serve.Management{ID: newID(), Page: req.Page, Operation: "page.create", Payload: base64.RawURLEncoding.EncodeToString(payload)}
	space, reply, err := serve.ManageWithAssets(ctx, c.root, c.exe, m, c.app)
	if err != nil {
		return nil, err
	}
	var ack struct {
		OperationID    string
		MembershipHead struct {
			Revision      string `json:"revision"`
			StatementHash string `json:"statementHash"`
		}
	}
	if json.Unmarshal(reply, &ack) != nil || ack.OperationID != m.ID {
		return nil, errors.New("invalid creation acknowledgment")
	}
	hash, ok := pagemodel.Binary(ack.MembershipHead.StatementHash, 32)
	if _, valid := pagemodel.Decimal(ack.MembershipHead.Revision, false); !valid || !ok || len(hash) != 32 {
		return nil, errors.New("invalid creation head")
	}

	id, number := req.Page, ""
	// The page is durable. A catalog read failure leaves its full ID usable.
	_ = serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		catalog, e := o.Store.Catalog(ctx, o.Key)
		if e == nil {
			id, number = catalog.ShortID(req.Page), catalog.Number(req.Page)
		}
		return e
	})
	path := pageAddress(pageHome(ctx, door.Origin), id, number)
	out := object{"spaceId": space, "pageId": req.Page, "title": req.Title, "path": path, "operationId": m.ID, "membershipHead": ack.MembershipHead, "opened": false, "link": nil, "shortLink": nil, "paired": nil, "next": []string{}}
	if number != "" {
		out["workNumber"] = number
	}
	if door.Origin != "" {
		out["link"] = door.Origin + path
		out["shortLink"] = out["link"]
		if door.Devices != nil {
			out["paired"] = *door.Devices > 0
		}
		if door.Devices == nil || *door.Devices == 0 {
			out["next"] = []string{"tmt remote pair"}
		}
	}
	if req.Layout != nil {
		kind, _ := req.Layout["kind"].(string)
		out["layout"] = kind
		if reason, ok := req.Layout["reason"]; ok {
			out["layoutReason"] = reason
		}
	}
	return out, nil
}

// listedPage adds CLI-only archive information and title warnings.
type listedPage struct {
	spacestore.CatalogPage
	Warnings []string `json:"warnings"`
	Active   *int64   `json:"lastActivityAtMs"`
	Days     *uint64  `json:"archiveAfterDays"`
	Due      *int64   `json:"archiveAtMs"`
	State    string   `json:"state,omitempty"`
}

const dayMS = 86400000

func listRow(p spacestore.CatalogPage, space *uint64) listedPage {
	r := listedPage{CatalogPage: p, Active: p.Activity, Days: space, Warnings: []string{}}
	if p.RetentionSet {
		r.Days = p.Retention
	}
	if p.Archived || r.Active == nil || *r.Active < 0 || *r.Active > pagemodel.MaxTimestamp || r.Days == nil {
		return r
	}
	if *r.Days <= uint64(pagemodel.MaxTimestamp-*r.Active)/dayMS {
		at := *r.Active + int64(*r.Days)*dayMS
		r.Due = &at
	}
	return r
}

func (r listedPage) expiring(cutoff int64) bool { return r.Due != nil && *r.Due <= cutoff }

func (c *command) listPages(ctx context.Context, args []string) error {
	var archived, work, expiring bool
	var project, state string
	for len(args) > 0 {
		key, value, joined := strings.Cut(args[0], "=")
		args = args[1:]
		if !joined && (key == "--project" || key == "--state") && len(args) > 0 {
			value, args = args[0], args[1:]
		}
		switch {
		case key == "--archived" && !joined && !archived:
			archived = true
		case key == "--work" && !joined && !work && c.json:
			work = true
		case key == "--expiring" && !joined && !expiring:
			expiring = true
		case key == "--project" && project == "" && spacestore.ValidProject(value):
			project = value
		case key == "--state" && state == "" && pageschema.ValidMetaValue("pageState", value):
			state = value
		default:
			return errInputInvalid
		}
	}
	var settings object
	if json.Unmarshal(readSettings(c.root), &settings) != nil {
		settings = nil
	}
	days := expiryDays(settings)
	cutoff := time.Now().UnixMilli() + 7*dayMS
	var served map[[2]string]serve.WorkFields
	var late bool
	if work {
		served, late = serve.ServedWork(ctx, c.root)
	}
	err := serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		type pending struct {
			page spacestore.CatalogPage
			row  listedPage
			// read holds the page when its row needs it decoded.
			read *pageRead
			// ordered pages are read for the orders of work alone: the filter leaves them out.
			ordered bool
		}
		var projects []spacestore.ListedProject
		var ranked map[string][]string
		var kept map[string]spacestore.KeptStatus
		var times spacestore.WorkTimes
		var catalog *spacestore.Catalog
		var listed []pending
		err := o.Store.Consistent(ctx, o.Key, func(r *spacestore.Reading) error {
			var err error
			if catalog, err = r.Catalog(ctx); err != nil {
				return err
			}
			if project != "" && !slices.Contains(catalog.Projects, project) {
				return errors.New("COLAB_PROJECT_NOT_FOUND")
			}
			catalog.WithoutTopics("")
			if work {
				if projects, err = r.Projects(ctx); err != nil {
					return err
				}
				ranked = serve.OrderedKeys(projects)
				if kept, err = r.WorkStatuses(ctx, catalog.Pages); err != nil {
					return err
				}
				if times, err = r.WorkTimes(ctx); err != nil {
					return err
				}
			}
			for _, p := range catalog.Pages {
				next := pending{page: p, row: listRow(p, days)}
				if p.Archived && !archived || project != "" && !slices.Contains(p.Projects, project) || expiring && !next.row.expiring(cutoff) {
					if !p.Archived && len(ranked[p.ID]) > 0 {
						read := readPage(ctx, r, p.ID)
						listed = append(listed, pending{page: p, read: &read, ordered: true})
					}
					continue
				}
				// A warm ordinary list needs no page fold. State, Work and
				// uncached titles share one revision-checked read.
				if !p.Archived && (state != "" || work || p.Title == "") {
					read := readPage(ctx, r, p.ID)
					next.read = &read
				}
				listed = append(listed, next)
			}
			return ctx.Err()
		})
		if err != nil {
			return err
		}
		out := struct {
			*spacestore.Catalog
			Pages       []listedPage `json:"pages"`
			Unavailable *[]string    `json:"stateUnavailable,omitempty"`
			ServeLate   bool         `json:"serveLate,omitempty"`
			serve.ProjectOrders
		}{Catalog: catalog, Pages: []listedPage{}, ServeLate: late}
		facts := map[string]serve.OrderFacts{}
		unavailable := []string{}
		if state != "" {
			out.Unavailable = &unavailable
		}
		for _, next := range listed {
			p, row := next.page, next.row
			if p.Archived {
				if state != "" {
					unavailable = append(unavailable, p.ID)
					continue
				}
				row.Warnings = append(row.Warnings, "title-unavailable")
				out.Pages = append(out.Pages, row)
				continue
			}
			if next.read != nil {
				v, err := foldPage(ctx, o, *next.read)
				if next.ordered && err != nil && ctx.Err() == nil {
					continue // its items are hidden
				}
				if err != nil {
					if ctx.Err() != nil || state == "" {
						return err
					}
					unavailable = append(unavailable, p.ID)
					continue
				}
				// Only a frozen page, which has no listed revision, differs.
				if v.Revision != p.Revision {
					if next.ordered {
						continue
					}
					return spacestore.ErrConflict
				}
				if len(ranked[p.ID]) > 0 {
					if err := o.Store.LoadWorkStatus(ctx, &p); err != nil {
						return err
					}
					if facts[p.ID], err = serve.FactsOfOrder(ctx, o, v, p); err != nil {
						return err
					}
				}
				if next.ordered {
					continue
				}
				meta, _ := v.Content["meta"].(object)
				if state != "" {
					if manualState(meta) != state {
						continue
					}
					row.State = state
				}
				if work {
					row.Summary = serve.ListSummary(v)
					if meta["pageType"] != "shell" {
						fields, known := served[[2]string{p.ID, p.Revision}]
						if !known {
							fields = serve.OfflineWork(v, p, kept[p.ID], times)
						}
						row.Summary = serve.AddWork(row.Summary, fields)
					}
				}
				if row.Title == "" {
					title, _ := meta["title"].(string)
					row.Title = spacestore.DisplayTitle(title)
				}
			}
			if err := o.Store.LoadWorkStatus(ctx, &row.CatalogPage); err != nil {
				return err
			}
			out.Pages = append(out.Pages, row)
		}
		if work {
			orders := serve.VisibleOrders(catalog, projects, facts)
			out.ProjectOrders = serve.OmitOrders(orders)
			raw, err := json.Marshal(out)
			if err != nil {
				return err
			}
			if err := out.Fit(orders, len(raw)); err != nil {
				return err
			}
		}
		return c.print(out)
	})
	if c.newSpace(err) {
		out := struct {
			spacestore.Catalog
			serve.ProjectOrders
		}{Catalog: spacestore.Catalog{Revision: "0", Pages: []spacestore.CatalogPage{}, Projects: []string{}, Pins: spacestore.ProjectPins{Names: []string{}}}}
		if work {
			out.ProjectOrders = serve.OmitOrders(nil)
		}
		return c.print(out)
	}
	return err
}

// confirmDelete asks a person at a terminal, and refuses an agent or a script,
// about a delete without --yes. It looks the page up first, so a wrong name is
// told before anybody confirms it. done reports that the person said no.
func (c *command) confirmDelete(ctx context.Context, args []string) (done bool, err error) {
	var selector string
	for i := 0; i < len(args) && selector == ""; i++ {
		switch {
		case args[i] == "--operation-id" || args[i] == "--expected-revision":
			i++
		case !strings.HasPrefix(args[i], "-"):
			selector = args[i]
		}
	}
	if selector == "" {
		return false, errInputInvalid
	}
	id, err := c.pageID(ctx, selector)
	if err != nil {
		return false, err
	}
	topics, err := c.topicsArchivedOn(ctx, id)
	if err != nil {
		return false, err
	}
	stay := topicsStay(topics)
	if c.ask != nil {
		yes, err := c.ask(fmt.Sprintf("Delete page %s for good, with its comments and attachments?%s [y/N] ", c.pageName(ctx, id), stay))
		if err != nil || yes {
			return false, err
		}
		_, err = fmt.Fprintln(c.out, "The page was not deleted.")
		return true, err
	}
	return false, says(errConfirm, "The page was not deleted. A delete also removes its comments and attachments, and cannot be undone.%s To do it, run tmt page delete %s --yes.", stay, selector)
}

// pageName is a page's title in quotes, or its ID while it cannot be read.
func (c *command) pageName(ctx context.Context, id string) string {
	name := id
	_ = serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		v, err := o.Read(ctx, id)
		if err != nil {
			return err
		}
		meta, _ := v.Content["meta"].(object)
		if title, _ := meta["title"].(string); title != "" {
			name = strconv.Quote(title)
		}
		return nil
	})
	return name
}

var errConfirm = errors.New("COLAB_CONFIRMATION_REQUIRED")

func (c *command) pin(ctx context.Context, selector string, pin bool) error {
	var space, id string
	var changed bool
	err := serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		catalog, err := o.Store.Catalog(ctx, o.Key)
		if err != nil {
			return err
		}
		space = catalog.Space
		id, err = resolvePage(ctx, o, selector)
		if err != nil {
			return err
		}
		count := 0
		for _, row := range catalog.Pages {
			if row.Pinned {
				count++
			}
			if row.ID == id {
				if pin && row.Archived {
					return page.ErrArchived
				}
				changed = row.Pinned != pin
			}
		}
		if changed && pin && count >= spacestore.MaxPagePins {
			return spacestore.ErrCapacity
		}
		return nil
	})
	if err != nil {
		return err
	}
	status, held := "unchanged", "no"
	if pin {
		held = "yes"
	}
	if changed {
		payload, err := json.Marshal(object{"pageId": id, "pinned": pin})
		if err != nil {
			return err
		}
		m := serve.Management{Space: space, Page: id, ID: newID(), Operation: "page.pin", Payload: base64.RawURLEncoding.EncodeToString(payload)}
		_, raw, err := serve.Manage(ctx, c.root, c.exe, m)
		if err != nil {
			return err
		}
		var ack struct{ OperationID string }
		if json.Unmarshal(raw, &ack) != nil || ack.OperationID != m.ID {
			return errors.New("COLAB_OUTCOME_UNKNOWN")
		}
		status = "unpinned"
		if pin {
			status = "pinned"
		}
	}
	if c.json {
		return c.print(object{"spaceId": space, "pageId": id, "pinned": pin, "changed": changed})
	}
	_, err = fmt.Fprintf(c.out, "PIN\n  page    %s\n  pinned  %s\n  status  %s\n", id, held, status)
	return err
}
