package serve

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// BrowserManagementPath takes management requests a paired owner browser
// signs with its registered device key.
const BrowserManagementPath = "/api/management"

var errExpired = errors.New("EXPIRED")

// browserManage verifies the sender, signature and validity window, then
// applies the operation through the same owner path as a local request.
func (s *Server) browserManage(ctx context.Context, w http.ResponseWriter, device colabstore.DeviceContext, body []byte) {
	out, err := func() (any, error) {
		var env struct {
			Request   string `json:"request"`
			Payload   string `json:"payload"`
			Signature string `json:"signature"`
		}
		if strict(body, &env) != nil {
			return nil, colabstore.ErrInvalid
		}
		request, okRequest := colabmodel.Binary(env.Request, 1024)
		payload, okPayload := colabmodel.Binary(env.Payload, 16<<10)
		signature, okSignature := colabmodel.Binary(env.Signature, 64)
		if !okRequest || !okPayload || !okSignature || len(signature) != 64 {
			return nil, colabstore.ErrInvalid
		}
		r, err := colabmodel.DecodeManagement(request, payload)
		if err != nil {
			return nil, colabstore.ErrInvalid
		}
		if r.Space != s.Space() || r.SenderDevice != device.ID {
			return nil, colabstore.ErrDenied
		}
		signer, err := s.owner.Store.ManagementSigner(ctx, s.owner.Key, device)
		if err != nil {
			return nil, colabstore.ErrDenied
		}
		if !colabmodel.VerifySignature(signer[:], request, signature) {
			return nil, colabstore.ErrDenied
		}
		if now := uint64(time.Now().UnixMilli()); now < r.IssuedAt || now >= r.ExpiresAt {
			return nil, errExpired
		}
		// A late retry of an earlier default must not overwrite a newer choice.
		// Bound the catalog scan and keep the slot through replay and recording.
		if r.Operation == "template.default" {
			select {
			case s.templateSlot <- struct{}{}:
				defer func() { <-s.templateSlot }()
			default:
				return nil, colabstore.ErrCapacity
			}
		} else if r.Operation == "project.manage" {
			return s.projectRequest(ctx, r, payload, sha256.Sum256(body))
		} else if r.ExpectedRevision == "" {
			// New pages and display-only requests replay through their own state.
			return s.applyManagement(ctx, r, payload)
		}
		transport := sha256.Sum256(body)
		if ack, found, err := s.managed.replay(r.OperationID, transport); found || err != nil {
			return ack, err
		}
		ack, err := s.applyManagement(ctx, r, payload)
		if err == nil {
			s.managed.record(r.OperationID, transport, ack)
		}
		return ack, err
	}()
	if err == nil {
		respond(w, 200, out)
		return
	}
	s.manageFailed(w, err)
}

func (s *Server) applyManagement(ctx context.Context, r colabmodel.ManagementRequest, payload []byte) (any, error) {
	{
		// Display-only requests name no revision and change only the owner's list.
		switch r.Operation {
		case "page.projects", "page.pin":
			if r.ExpectedRevision != "" {
				return nil, colabstore.ErrInvalid
			}
			return s.applyDisplay(ctx, r.OperationID, r.Operation, r.Page, payload)
		case "guest.read", "guest.invite", "guest.remove":
			if r.ExpectedRevision != "" {
				return nil, colabstore.ErrInvalid
			}
			return s.applyGuest(ctx, r.OperationID, r.Operation, r.Page, payload)
		case "share.read", "share.start", "share.address", "share.copy", "share.end", "share.stop":
			if r.ExpectedRevision != "" {
				return nil, colabstore.ErrInvalid
			}
			out, err := s.sharingRequest(ctx, r.Operation, r.Page, payload)
			if err != nil {
				return nil, err
			}
			delete(out, "address") // the panel compares its lists
			out["operationId"] = r.OperationID
			return out, nil
		case "template.default":
			if r.ExpectedRevision != "" || r.Page != colabmodel.SpaceScopePage {
				return nil, colabstore.ErrInvalid
			}
			return s.setTemplateDefault(ctx, r.OperationID, payload)
		case "project.manage":
			if r.ExpectedRevision != "" || r.Page != colabmodel.SpaceScopePage {
				return nil, colabstore.ErrInvalid
			}
			return s.manageProject(ctx, r.OperationID, payload)
		case "page.new":
			if r.ExpectedRevision != "" || r.Page != colabmodel.SpaceScopePage {
				return nil, colabstore.ErrInvalid
			}
			return s.newPage(ctx, r.OperationID, payload)
		case "page.share", "page.history", "page.archive", "page.unarchive", "page.delete", "retention.set", "epoch.advance", "link.add", "link.remove":
		default:
			return nil, colabstore.ErrInvalid
		}
		m, err := json.Marshal(Management{Space: r.Space, Page: r.Page, Revision: r.ExpectedRevision, ID: r.OperationID, Operation: r.Operation, Payload: base64.RawURLEncoding.EncodeToString(payload)})
		if err != nil {
			return nil, err
		}
		value, err := s.manage(ctx, m, r.SenderDevice)
		if err != nil {
			return nil, err
		}
		ack, err := managementAck(r.OperationID, value)
		if err == nil && r.Operation == "page.delete" {
			ack["storage"] = "pending"
			if storage, ok := value.(object)["storage"]; ok {
				ack["storage"] = storage
			}
		}
		return ack, err
	}
}

func (s *Server) manageFailed(w http.ResponseWriter, err error) {
	status, code := 503, "UNAVAILABLE"
	var coded codedError
	switch {
	case errors.As(err, &coded):
		status, code = coded.status, coded.code
	case errors.Is(err, pageowner.ErrShared):
		status, code = 409, sharedCode
	case errors.Is(err, pageowner.ErrTopic):
		status, code = 409, topicCode
	case errors.Is(err, colabstore.ErrUnsigned):
		status, code = 409, "STOPPED"
	case errors.Is(err, errExpired):
		status, code = 403, "EXPIRED"
	case errors.Is(err, pagestore.ErrGuestTaken):
		status, code = 409, "GUEST_TAKEN"
	case errors.Is(err, errTemplateChanged):
		status, code = 409, "TEMPLATE_CHANGED"
	case errors.Is(err, colabstore.ErrDenied), errors.Is(err, colabpage.ErrDenied):
		status, code = 403, "DENIED"
	case errors.Is(err, colabstore.ErrConflict):
		status, code = 409, "STALE_HEAD"
	case errors.Is(err, colabstore.ErrSpaceFull):
		status, code = 409, spaceFull
	case errors.Is(err, colabstore.ErrCapacity):
		status, code = 503, "CAPACITY"
	case errors.Is(err, colabstore.ErrPrefixIssued):
		status, code = 409, "PROJECT_PREFIX_ISSUED"
	case errors.Is(err, colabstore.ErrInvalid), errors.Is(err, colabmodel.ErrInvalid),
		errors.Is(err, colabstore.ErrProjectNotFound), errors.Is(err, colabstore.ErrWorkItemNotFound):
		status, code = 400, "INVALID"
	}
	respond(w, status, object{"code": code})
}

// managementAck reduces any owner outcome to the public acknowledgment: the
// operation and the membership head its last statement made.
func managementAck(operation string, value any) (object, error) {
	if ack, ok := value.(object); ok && ack["membershipHead"] != nil {
		return object{"operationId": operation, "membershipHead": ack["membershipHead"]}, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var receipt struct{ Statements []json.RawMessage }
	if json.Unmarshal(raw, &receipt) != nil || len(receipt.Statements) == 0 {
		return nil, colabstore.ErrInvalid
	}
	last := receipt.Statements[len(receipt.Statements)-1]
	return transitionAck(operation, []byte(`{"statements":[`+string(last)+`]}`))
}

func (s *Server) applyDisplay(ctx context.Context, id, operation, page string, payload []byte) (object, error) {
	if err := s.displayOnly(ctx, operation, page, payload); err != nil {
		return nil, err
	}
	head, err := s.membershipHead(ctx, page)
	if err != nil {
		return nil, err
	}
	return object{"operationId": id, "membershipHead": head}, nil
}

func (s *Server) displayOnly(ctx context.Context, operation, page string, payload []byte) error {
	if operation == "page.pin" {
		var pin struct {
			Page   string `json:"pageId"`
			Pinned *bool  `json:"pinned"`
		}
		if strict(payload, &pin) != nil || pin.Pinned == nil || pin.Page != page || !colabmodel.ValidGeneratedID(page) {
			return colabstore.ErrInvalid
		}
		return s.owner.Store.SetPinned(ctx, page, *pin.Pinned)
	}
	var change struct {
		Pages []colabstore.ProjectChange `json:"pages"`
	}
	if strict(payload, &change) != nil || len(change.Pages) == 0 || change.Pages[0].Page != page {
		return colabstore.ErrInvalid
	}
	for _, c := range change.Pages {
		if !colabmodel.ValidGeneratedID(c.Page) || c.Projects == nil {
			return colabstore.ErrInvalid
		}
	}
	return s.owner.Store.SetProjects(ctx, change.Pages)
}

// manageProject changes the space's projects, or reads or moves one project's
// order, by the rules of the command line. It names no page.
func (s *Server) manageProject(ctx context.Context, id string, payload []byte) (any, error) {
	var kind struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(payload, &kind) != nil {
		return nil, colabstore.ErrInvalid
	}
	change := ProjectSetting{Space: s.Space(), Action: kind.Action}
	var err error
	switch kind.Action {
	case "create", "delete":
		var v struct {
			Action string `json:"action"`
			Name   string `json:"name"`
		}
		err = strict(payload, &v)
		change.Name = v.Name
	case "rename":
		var v struct {
			Action string `json:"action"`
			Name   string `json:"name"`
			To     string `json:"to"`
		}
		err = strict(payload, &v)
		change.Name, change.Value = v.Name, v.To
	case "prefix", "create-with-prefix":
		var v struct {
			Action string `json:"action"`
			Name   string `json:"name"`
			Prefix string `json:"prefix"`
		}
		err = strict(payload, &v)
		change.Name, change.Value = v.Name, v.Prefix
	case "pins":
		var v struct {
			Action string   `json:"action"`
			Names  []string `json:"names"`
		}
		err = strict(payload, &v)
		change.Names = v.Names
	case "order-show", "order-move":
		return s.manageOrder(ctx, id, kind.Action == "order-move", payload)
	default:
		return nil, colabstore.ErrInvalid
	}
	if err != nil {
		return nil, colabstore.ErrInvalid
	}
	// A change of projects leaves the head as it is. Reading it first leaves
	// nothing to fail between the change and its answer.
	c, err := s.owner.Store.Catalog(ctx, s.owner.Key)
	if err != nil {
		return nil, err
	}
	if err := s.setProject(ctx, change); err != nil {
		return nil, err
	}
	return object{"operationId": id, "membershipHead": object{"revision": c.Revision, "statementHash": c.StatementHash}}, nil
}

func (s *Server) manageOrder(ctx context.Context, id string, move bool, payload []byte) (any, error) {
	var req OrderRequest
	if !move {
		var v struct {
			Action string `json:"action"`
			Name   string `json:"name"`
		}
		if strict(payload, &v) != nil {
			return nil, colabstore.ErrInvalid
		}
		req.Project = v.Name
	} else {
		var v struct {
			Action   string          `json:"action"`
			Name     string          `json:"name"`
			Revision *int64          `json:"revision"`
			Item     string          `json:"item"`
			Position json.RawMessage `json:"position"`
		}
		if strict(payload, &v) != nil || v.Revision == nil || v.Item == "" || v.Position == nil {
			return nil, colabstore.ErrInvalid
		}
		req.Project, req.Item, req.Revision = v.Name, v.Item, *v.Revision
		var before struct {
			Before string `json:"before"`
		}
		switch {
		case json.Unmarshal(v.Position, &req.Position) == nil && (req.Position == "last" || req.Position == "unrank"):
		case strict(v.Position, &before) == nil && before.Before != "":
			req.Position, req.Before = "before", before.Before
		default:
			return nil, colabstore.ErrInvalid
		}
	}
	reply, err := s.workOrder(ctx, req, true)
	if err != nil {
		return nil, err
	}
	out := object{"operationId": id, "projectOrder": reply.Current}
	if move {
		out["conflict"] = reply.Conflict
	}
	return out, nil
}

// membershipHead is the owner's current membership head, read through the
// page a display-only request names, as its acknowledgment names it.
func (s *Server) membershipHead(ctx context.Context, page string) (object, error) {
	snap, err := s.owner.Store.Snapshot(ctx, s.owner.Key, page)
	if err != nil {
		return nil, err
	}
	head := snap.Authority.Head
	return object{"revision": number(head.Revision), "statementHash": encode(head.Hash[:])}, nil
}

// newPageID is the page a page.new operation names: SHA-256 over the domain,
// the space and the operation ID, its first 16 bytes as a version 4 UUID.
func newPageID(space, operation string) string {
	sum := sha256.Sum256([]byte("tmt-colab/page-new/v1\x00" + space + "\x00" + operation))
	b := sum[:16]
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// newPage creates a browser's new page from a template, as an empty HTML
// page or as a page of blocks, and attaches it under a parent when asked.
// A resend of the same request finds the page it made.
func (s *Server) newPage(ctx context.Context, operation string, payload []byte) (any, error) {
	var req struct {
		Page     string  `json:"pageId"`
		Title    string  `json:"title"`
		Kind     string  `json:"kind,omitempty"`
		Team     string  `json:"team,omitempty"`
		Parent   string  `json:"parentPageId,omitempty"`
		Owner    object  `json:"owner,omitempty"`
		Template *string `json:"template,omitempty"`
		Project  *string `json:"project,omitempty"`
	}
	title := ""
	if strict(payload, &req) == nil {
		title = strings.TrimSpace(req.Title)
	}
	switch {
	case title == "" || len(title) > 512 || strings.ContainsFunc(title, unicode.IsControl),
		req.Page != newPageID(s.Space(), operation),
		req.Kind != "" && (req.Kind != "blocks" && req.Kind != "html" || req.Template != nil),
		req.Template != nil && (*req.Template == "" || len(*req.Template) > 64),
		req.Project != nil && !colabstore.ValidProject(*req.Project),
		req.Parent != "" && !colabmodel.ValidGeneratedID(req.Parent),
		// Team pages need the native team admission, which this owner does not offer yet.
		req.Team != "":
		return nil, colabstore.ErrInvalid
	}
	reply := func(attached bool) (any, error) {
		head, err := s.membershipHead(ctx, req.Page)
		if err != nil {
			return nil, err
		}
		out := object{"operationId": operation, "pageId": req.Page, "membershipHead": head}
		if req.Parent != "" {
			out["parentAttached"] = attached
		}
		return out, nil
	}
	if _, err := s.owner.Store.Snapshot(ctx, s.owner.Key, req.Page); err == nil {
		graph, err := s.workGraph(ctx)
		if err != nil {
			return nil, err
		}
		return reply(req.Parent != "" && slices.Contains(graph[req.Parent].children, any(req.Page)))
	}
	// A new page goes only under a team's Work page.
	if req.Parent != "" {
		s.writer.Lock()
		v, err := s.owner.Read(ctx, req.Parent)
		s.writer.Unlock()
		if err != nil {
			return nil, colabstore.ErrInvalid
		}
		meta, _ := v.Content["meta"].(object)
		if team, _ := meta["team"].(string); team == "" {
			return nil, colabstore.ErrInvalid
		}
	}
	meta := object{"title": title}
	content := object{"meta": meta, "html": ""}
	var template Create
	switch {
	case req.Template != nil:
		read := func(f func(*page.Owner) error) error { return f(s.owner) }
		row, _, err := StartTemplate(ctx, s.root, *req.Template, read)
		if err != nil {
			return nil, colabstore.ErrInvalid
		}
		if s.app == nil {
			return nil, ErrUnavailable
		}
		template.Owner = req.Owner
		if err := template.CopyTemplate(ctx, s.app.embedded, row, read); err != nil {
			return nil, err
		}
		content["html"], meta["layout"] = template.Source, template.Layout["kind"]
		if reason := template.Layout["reason"]; reason != nil {
			meta["layoutReason"] = reason
		}
	case req.Kind == "html":
		escaped := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(title)
		content["html"], meta["layout"] = "<h1>"+escaped+"</h1>\n", "column"
	default:
		meta["pageType"] = "blocks"
		content["blocks"] = object{}
	}
	if req.Owner != nil {
		meta["owner"] = req.Owner
	}
	project := ""
	if req.Project != nil {
		project = *req.Project
	}
	create := func() error {
		// One page is made at a time, so none takes the room a batch was
		// admitted for.
		s.writer.Lock()
		defer s.writer.Unlock()
		if req.Template != nil {
			if err := s.admitTemplate(ctx, template, meta); err != nil {
				return err
			}
		}
		return s.owner.CreateIn(ctx, req.Page, s.local, content, project)
	}
	if err := create(); err != nil {
		return nil, err
	}
	if req.Parent == "" {
		return reply(false)
	}
	// Creation is durable. Answer its ID even if the independent parent edit fails.
	graph, err := s.workGraph(ctx)
	attached := err == nil && graph.attachRefusal(req.Parent, req.Page, false) == nil && nativePage{s}.commit(ctx, req.Parent, func(v *page.View) (*page.Publication, error) {
		edit := colabdecoder.ContentEdit{Structured: object{"kind": "work", "action": "subpage.attach", "body": object{"pageId": req.Page}}}
		attribute(edit.Structured, s.local.ID)
		return s.owner.PrepareContent(ctx, v, s.local, colabmodel.NewGeneratedID(), edit)
	}) == nil
	return reply(attached)
}

// projectRequest answers a repeated request as the first time, also when that
// was a refusal: by then the project's name can be in use again.
func (s *Server) projectRequest(ctx context.Context, r colabmodel.ManagementRequest, payload []byte, transport [32]byte) (any, error) {
	defer s.edits.lock(colabmodel.SpaceScopePage)()
	now := uint64(time.Now().UnixMilli())
	if now >= r.ExpiresAt { // it waited for the lock
		return nil, errExpired
	}
	maps.DeleteFunc(s.projects, func(_ string, old projectReply) bool { return now >= old.until })
	if old, ok := s.projects[r.OperationID]; ok {
		if old.transport != transport {
			return nil, colabstore.ErrConflict
		}
		return old.ack, old.err
	}
	var read struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(payload, &read) == nil && read.Action == "order-show" {
		return s.applyManagement(ctx, r, payload)
	}
	if len(s.projects) >= managedReplyLimit {
		return nil, codedError{503, "PROJECTS_BUSY", colabstore.ErrCapacity}
	}
	ack, err := s.applyManagement(ctx, r, payload)
	settled := err == nil
	for _, refusal := range []error{colabstore.ErrInvalid, colabstore.ErrProjectNotFound, colabstore.ErrWorkItemNotFound, colabstore.ErrPrefixIssued, colabstore.ErrConflict, colabstore.ErrCapacity} {
		settled = settled || errors.Is(err, refusal)
	}
	if settled {
		if s.projects == nil {
			s.projects = projectReplies{}
		}
		s.projects[r.OperationID] = projectReply{transport, r.ExpiresAt, ack, err}
	}
	return ack, err
}

// projectReplies keeps the answer of every change of projects until its signed
// request expires. The edit lock of the space's scope guards it.
type projectReplies map[string]projectReply

type projectReply struct {
	transport [32]byte
	until     uint64
	ack       any
	err       error
}

// managedReplies holds the acknowledgments of recent committed management
// requests, so a browser whose reply was lost can retry the same bytes.
// Another request under a recorded operation ID is a conflict.
type managedReplies struct {
	sync.Mutex
	order   []string
	replies map[string]managedReply
}

type managedReply struct {
	transport [32]byte
	ack       any
}

const managedReplyLimit = 256

func (m *managedReplies) replay(operation string, transport [32]byte) (any, bool, error) {
	m.Lock()
	defer m.Unlock()
	reply, ok := m.replies[operation]
	switch {
	case !ok:
		return nil, false, nil
	case reply.transport != transport:
		return nil, true, colabstore.ErrConflict
	}
	return reply.ack, true, nil
}

func (m *managedReplies) record(operation string, transport [32]byte, ack any) {
	m.Lock()
	defer m.Unlock()
	if m.replies == nil {
		m.replies = map[string]managedReply{}
	}
	if _, ok := m.replies[operation]; !ok {
		m.order = append(m.order, operation)
	}
	m.replies[operation] = managedReply{transport, ack}
	if len(m.order) > managedReplyLimit {
		delete(m.replies, m.order[0])
		m.order = m.order[1:]
	}
}
