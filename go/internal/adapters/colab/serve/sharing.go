//go:build colabshare

package serve

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// Sharing a page of this Colab: its text and files go to a share service, and
// come back when the sharing stops. The panel in the browser and tmt colab share
// ask for the same operations.

// sharingMark tells the browser that this build can share pages.
const sharingMark = `<meta name="tmt-colab-share" content="">`

// sharingAsk is what an operation takes. Each takes its own fields only.
type sharingAsk struct {
	Workspace string `json:"workspace,omitempty"`
	Right     string `json:"right,omitempty"`
	Client    string `json:"client,omitempty"`
	Name      string `json:"name,omitempty"`
	Address   string `json:"address,omitempty"`
	KeepLocal bool   `json:"keepLocal,omitempty"`
	Confirmed bool   `json:"confirmed,omitempty"` // what KeepLocal gives up was said
}

func (s *Server) sharingCommand(ctx context.Context, body []byte) (any, error) {
	var req struct {
		Version   int             `json:"version"`
		Page      string          `json:"page"`
		Operation string          `json:"operation"`
		Payload   json.RawMessage `json:"payload"`
	}
	if strict(body, &req) != nil || req.Version != 1 || !colabmodel.ValidGeneratedID(req.Page) {
		return nil, colabstore.ErrInvalid
	}
	return s.applySharing(ctx, req.Operation, req.Page, req.Payload)
}

func (s *Server) applySharing(ctx context.Context, operation, id string, payload []byte) (object, error) {
	var in sharingAsk
	if strict(payload, &in) != nil || !in.fits(operation) {
		return nil, colabstore.ErrInvalid
	}
	s.sharing.Lock()
	defer s.sharing.Unlock()
	out := object{}
	var err error
	switch operation {
	case "share.start":
		err = s.startSharing(ctx, id, in.Workspace)
	case "share.address":
		out["address"], err = s.addAddress(ctx, id, in)
	case "share.end":
		err = s.endAddress(ctx, id, in.Address)
	case "share.copy":
		out["url"], err = s.addressURL(id, in.Address)
		return out, sharingRefusal(err)
	case "share.stop":
		var saved string
		if in.KeepLocal {
			saved, err = s.giveUpShared(ctx, id, in.Confirmed)
		} else {
			saved, err = s.stopSharing(ctx, id)
		}
		if saved != "" {
			out["saved"] = saved
		}
	}
	if err != nil {
		return nil, sharingRefusal(err)
	}
	out["share"], err = s.sharingView(ctx, id)
	return out, sharingRefusal(err)
}

func (in sharingAsk) fits(operation string) bool {
	switch operation {
	case "share.read":
		return in == sharingAsk{}
	case "share.stop":
		return in == sharingAsk{KeepLocal: in.KeepLocal, Confirmed: in.Confirmed} && (in.KeepLocal || !in.Confirmed)
	case "share.start":
		return in == sharingAsk{Workspace: in.Workspace} // none is the default one
	case "share.copy", "share.end":
		return in == sharingAsk{Address: in.Address} && colabmodel.ValidGeneratedID(in.Address)
	case "share.address":
		name := in.Name == "" || in.Client == shares.MCP && strings.TrimSpace(in.Name) == in.Name && utf8.RuneCountInString(in.Name) <= 64 && !strings.ContainsFunc(in.Name, unicode.IsControl)
		return in.Workspace == "" && in.Address == "" && (in.Right == "edit" || in.Right == "view") && (in.Client == shares.Browser || in.Client == shares.MCP) && name
	}
	return false
}

// sharingRefusal gives each refusal its code. After a 503 it is not known what
// the service did.
func sharingRefusal(err error) error {
	var refused *shares.Refused
	for cause, code := range map[error]codedError{
		shares.ErrShared:      {409, "COLAB_SHARE_EXISTS", err},
		shares.ErrNotShared:   {409, "COLAB_SHARE_NONE", err},
		shares.ErrNoAddress:   {404, "COLAB_SHARE_ADDRESS_UNKNOWN", err},
		shares.ErrUnknown:     {404, "COLAB_SHARE_WORKSPACE_UNKNOWN", err},
		shares.ErrNoWorkspace: {404, "COLAB_SHARE_WORKSPACE_UNKNOWN", err},
		shares.ErrUnreachable: {503, "COLAB_SHARE_UNREACHABLE", err},
	} {
		if errors.Is(err, cause) {
			return code
		}
	}
	if errors.As(err, &refused) {
		if lost(refused) {
			return codedError{409, "COLAB_SHARE_LOST", err}
		}
		if refused.Code == "SHARE_DISK" {
			return codedError{409, "COLAB_SHARE_DISK", err}
		}
		return codedError{409, "COLAB_SHARE_REFUSED", err}
	}
	return err
}

var (
	errFileMissing = codedError{409, "COLAB_SHARE_FILE_MISSING", colabstore.ErrInvalid}
	errBlocksOnly  = codedError{409, "COLAB_SHARE_BLOCKS_ONLY", colabstore.ErrInvalid}
	errStillThere  = codedError{409, "COLAB_SHARE_STILL_THERE", colabstore.ErrInvalid}
	errUnconfirmed = codedError{409, "COLAB_CONFIRMATION_REQUIRED", colabstore.ErrInvalid}
)

// outgoing is what of a page goes to the service: what the page shows, and
// nothing that was deleted.
type outgoing struct {
	text    shares.Text
	files   []shares.File
	media   []string
	missing []string
}

func leaving(v *page.View) (*outgoing, error) {
	meta, _ := v.Content["meta"].(object)
	if meta["pageType"] != "blocks" || v.Archived() {
		return nil, errBlocksOnly
	}
	all, _ := v.Content["blocks"].(object)
	o := &outgoing{text: shares.Text{Title: str(meta["title"]), Icon: meta["icon"], Blocks: object{}}}
	for id, block := range all {
		if !colabschema.BlockHidden(all, id) {
			o.text.Blocks[id] = block
		}
	}
	var ids []string
	for _, c := range v.AttachmentCandidates() {
		d := c.Descriptor
		if c.Source != "document" || !colabschema.GuestFile(o.text.Blocks, d.AttachmentID) {
			continue
		}
		size, err := strconv.ParseUint(d.PlaintextBytes, 10, 64)
		if err != nil {
			return nil, err
		}
		ids = append(ids, d.AttachmentID)
		o.files = append(o.files, shares.File{ID: d.AttachmentID, Name: d.Filename, Bytes: size})
		o.media = append(o.media, d.MediaType)
	}
	o.missing = colabschema.MissingFiles(o.text.Blocks, ids)
	return o, nil
}

func (o *outgoing) summary() object {
	pictures, files, bytes := 0, 0, uint64(0)
	for i, f := range o.files {
		if bytes += f.Bytes; strings.HasPrefix(o.media[i], "image/") {
			pictures++
		} else {
			files++
		}
	}
	return object{"pictures": pictures, "files": files, "bytes": bytes, "missing": o.missing}
}

// sharingView is what a person sees of a page's sharing. It has no secret.
func (s *Server) sharingView(ctx context.Context, id string) (object, error) {
	list, err := shares.Read(s.root)
	if err != nil {
		return nil, err
	}
	workspaces := []object{}
	for _, w := range list.List {
		workspaces = append(workspaces, object{"name": w.Name, "address": w.Address, "default": w.Name == list.Default})
	}
	view := object{"shared": nil, "workspaces": workspaces}
	if p, err := list.Page(id); err == nil {
		w, err := list.Find(p.Workspace)
		if err != nil {
			return nil, err
		}
		open, err := w.Addresses(ctx, p)
		shown := []object{}
		for _, a := range p.Addresses {
			// An address whose making was cut off may never have opened.
			if p.State != shares.Shared || err == nil && !slices.Contains(open, a.ID) {
				continue
			}
			row := object{"id": a.ID, "right": "view", "client": a.Kind}
			if a.Edit {
				row["right"] = "edit"
			}
			if a.Name != "" {
				row["name"] = a.Name
			}
			shown = append(shown, row)
		}
		view["shared"] = object{"workspace": p.Workspace, "reachable": err == nil, "addresses": shown}
		return view, nil
	}
	v, err := s.owner.Read(ctx, id)
	if err != nil {
		return nil, err
	}
	switch o, err := leaving(v); {
	case errors.Is(err, errBlocksOnly):
		view["unavailable"] = "blocks-only"
	case err != nil:
		return nil, err
	default:
		view["goes"] = o.summary()
	}
	return view, nil
}

func (s *Server) sharedPage(id string) (p shares.Page, w shares.Workspace, err error) {
	list, err := shares.Read(s.root)
	if err != nil {
		return p, w, err
	}
	if p, err = list.Page(id); err != nil {
		return p, w, err
	}
	w, err = list.Find(p.Workspace)
	return p, w, err
}

// keep stores how far a page has come, also when whoever asked has gone.
func (s *Server) keep(ctx context.Context, p shares.Page) error {
	_, err := shares.Change(context.WithoutCancel(ctx), s.root, func(w *shares.Workspaces) error { w.Put(p); return nil })
	return err
}

// back ends the sharing here. From then on the page can be changed again.
func (s *Server) back(ctx context.Context, id string) error {
	_, err := shares.Change(context.WithoutCancel(ctx), s.root, func(w *shares.Workspaces) error { w.Forget(id); return nil })
	if err == nil {
		s.owner.Away.Set(id, false)
	}
	return err
}

func (s *Server) startSharing(ctx context.Context, id, workspace string) error {
	list, err := shares.Read(s.root)
	if err != nil {
		return err
	}
	if _, err = list.Page(id); err == nil {
		return shares.ErrShared
	}
	w, err := list.Find(workspace)
	if err != nil {
		return err
	}
	if err = w.Reach(ctx); err != nil {
		return err
	}
	p := shares.Page{ID: id, Workspace: w.Name, Remote: colabmodel.NewGeneratedID(), State: shares.Starting, Addresses: []shares.Address{shares.NewAddress(shares.Browser, true, "")}}
	out, err := s.leave(ctx, p)
	if err != nil {
		return errors.Join(err, s.back(ctx, id))
	}
	if err = w.Publish(ctx, p, out.text, out.files); err != nil {
		// Nobody has the address yet, so the page can go out again. If the
		// service does not answer now, stopping does this later.
		if undo := s.withdraw(context.WithoutCancel(ctx), w, p); undo != nil {
			return errors.Join(err, undo)
		}
		return errors.Join(err, s.back(ctx, id))
	}
	p.State = shares.Shared
	return s.keep(ctx, p)
}

// leave takes no change to the page any more and reads what goes out.
func (s *Server) leave(ctx context.Context, p shares.Page) (*outgoing, error) {
	read := func() (*page.View, error) {
		s.writer.Lock()
		defer s.writer.Unlock()
		if err := s.keep(ctx, p); err != nil {
			return nil, err
		}
		s.owner.Away.Set(p.ID, true)
		if s.owner.Pages != nil {
			s.owner.Pages.Settled(p.ID)
		}
		return s.owner.Read(ctx, p.ID)
	}
	v, err := read()
	if err != nil {
		return nil, err
	}
	out, err := leaving(v)
	if err != nil {
		return nil, err
	}
	if len(out.missing) > 0 {
		return nil, errFileMissing
	}
	for i, f := range out.files {
		body, err := json.Marshal(AttachReadRequest{Version: 1, Page: p.ID, Attachment: f.ID})
		if err != nil {
			return nil, err
		}
		got, err := s.readAttachment(ctx, body)
		if errors.Is(err, page.ErrAttachmentMissing) {
			return nil, errFileMissing
		}
		if err != nil {
			return nil, err
		}
		if out.files[i].Data, err = base64.RawURLEncoding.DecodeString(got.(AttachmentRead).Bytes); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Server) withdraw(ctx context.Context, w shares.Workspace, p shares.Page) error {
	if err := w.EndAll(ctx, p); err != nil {
		return err
	}
	return w.Drop(ctx, p)
}

func (s *Server) addAddress(ctx context.Context, id string, in sharingAsk) (string, error) {
	p, w, err := s.sharedPage(id)
	if err != nil {
		return "", err
	}
	if p.State != shares.Shared {
		return "", shares.ErrNotShared
	}
	// It is stored first: an address that opens and that nobody here knows could
	// never be shown or ended alone.
	a := shares.NewAddress(in.Client, in.Right == "edit", in.Name)
	before := p.Addresses
	p.Addresses = append(slices.Clone(before), a)
	if err = s.keep(ctx, p); err != nil {
		return "", err
	}
	if err = w.Open(ctx, p, a); err != nil {
		var refused *shares.Refused
		if errors.As(err, &refused) {
			p.Addresses = before
			err = errors.Join(err, s.keep(ctx, p))
		}
		return "", err
	}
	return a.ID, nil
}

func (s *Server) endAddress(ctx context.Context, id, address string) error {
	p, w, err := s.sharedPage(id)
	if err != nil {
		return err
	}
	if _, err = p.Address(address); err != nil {
		return err
	}
	if err = w.End(ctx, address); err != nil {
		return err
	}
	p.Addresses = slices.DeleteFunc(slices.Clone(p.Addresses), func(a shares.Address) bool { return a.ID == address })
	return s.keep(ctx, p)
}

func (s *Server) addressURL(id, address string) (string, error) {
	p, w, err := s.sharedPage(id)
	if err != nil {
		return "", err
	}
	a, err := p.Address(address)
	if err != nil || p.State != shares.Shared {
		return "", shares.ErrNoAddress
	}
	return p.URL(w, a), nil
}

// stopSharing ends every address, takes the text home and then takes the page
// out of the service. Cut off anywhere, it can be done again. saved names a new
// page if the text could not go into this one.
func (s *Server) stopSharing(ctx context.Context, id string) (saved string, err error) {
	p, w, err := s.sharedPage(id)
	if err != nil {
		return "", err
	}
	if p.State == shares.Starting {
		// Nobody had an address, and the page here is as it was.
		if err = s.withdraw(ctx, w, p); err != nil {
			return "", err
		}
		return "", s.back(ctx, id)
	}
	if p.State != shares.AtHome {
		if err = w.EndAll(ctx, p); err != nil {
			return "", err
		}
		p.State, p.Addresses = shares.Stopping, nil
		if err = s.keep(ctx, p); err != nil {
			return "", err
		}
		home, err := w.Fetch(ctx, p)
		if err != nil {
			return "", err
		}
		if p.Saved, err = s.takeHome(ctx, p, home); err != nil {
			return "", err
		}
		p.State = shares.AtHome
		if err = s.keep(ctx, p); err != nil {
			return "", err
		}
	}
	if err = w.Drop(ctx, p); err != nil {
		return "", err
	}
	return p.Saved, s.back(ctx, id)
}

// lost reports that a service does not have the page: it says so, or it is
// another one, with another key.
func lost(r *shares.Refused) bool {
	return r.Status == http.StatusNotFound || r.Status == http.StatusUnauthorized
}

// giveUpShared ends the sharing without the shared text, so that a page whose
// service is gone does not stay closed. A service that has the page gives it
// back instead. Text that is home already is not given up.
func (s *Server) giveUpShared(ctx context.Context, id string, confirmed bool) (saved string, err error) {
	p, w, err := s.sharedPage(id)
	if err != nil {
		return "", err
	}
	there, err := w.Has(ctx, p)
	var refused *shares.Refused
	switch {
	case there:
		return "", errStillThere
	case err != nil && !errors.Is(err, shares.ErrUnreachable) && !(errors.As(err, &refused) && lost(refused)):
		return "", err
	case !confirmed && p.State != shares.AtHome:
		return "", errUnconfirmed
	}
	return p.Saved, s.back(ctx, id)
}

// takeHome stores the shared text in the page it came from, as one more change,
// or in a new page when that one does not take it.
func (s *Server) takeHome(ctx context.Context, p shares.Page, home *shares.Home) (saved string, err error) {
	comments, err := commentsAsBlocks(p.Remote, home.Threads)
	if err != nil {
		return "", err
	}
	err = nativePage{s}.commit(ctx, p.ID, func(v *page.View) (*page.Publication, error) {
		content, err := s.homeContent(v.Content, home, comments)
		if err != nil {
			return nil, err
		}
		return s.owner.PrepareContent(ctx, v, s.local, colabmodel.NewGeneratedID(), colabdecoder.ContentEdit{Structured: object{"kind": "content", "action": "page.write-back", "body": content}})
	})
	if err == nil {
		return "", nil
	}
	var refused *colabschema.BlockRefused
	// ErrRejected: it differs in more than one change can hold.
	if code := contentCode(err); !errors.As(err, &refused) && !errors.Is(err, colabdecoder.ErrRejected) && code != "COLAB_INVALID" && code != "COLAB_CAPACITY" {
		return "", err
	}
	id := workID("share-home", s.Space(), p.Remote)
	content, err := s.homeContent(object{"html": "", "meta": object{"pageType": "blocks"}, "blocks": object{}}, home, comments)
	if err != nil {
		return "", err
	}
	s.writer.Lock()
	defer s.writer.Unlock()
	if _, err = s.owner.Store.Snapshot(ctx, s.owner.Key, id); err == nil {
		return id, nil // an earlier try made it
	}
	return id, s.owner.CreateIn(ctx, id, s.local, content, "")
}

// homeContent is base with the shared text. What was deleted before the page was
// shared stayed here, and stays.
func (s *Server) homeContent(base object, home *shares.Home, comments []any) (object, error) {
	meta, _ := base["meta"].(object)
	meta = maps.Clone(meta)
	meta["title"] = home.Meta.Title
	if delete(meta, "icon"); home.Meta.Icon != nil {
		meta["icon"] = home.Meta.Icon
	}
	blocks := maps.Clone(home.Blocks)
	old, _ := base["blocks"].(object)
	for more := true; more; {
		more = false
		for id, value := range old {
			block, _ := value.(object)
			parent := str(block["parent"])
			if blocks[id] == nil && colabschema.BlockHidden(old, id) && (parent == "root" || blocks[parent] != nil) {
				blocks[id], more = value, true
			}
		}
	}
	content := object{"html": base["html"], "meta": meta, "blocks": blocks}
	for ops := range slices.Chunk(comments, 200) {
		edit := object{"kind": "blocks", "action": "block.batch", "body": object{"ops": ops}}
		attribute(edit, s.local.ID)
		var err error
		if content, err = colabschema.EditContent(content, "", nil, nil, nil, edit, nil); err != nil {
			return nil, err
		}
	}
	return content, nil
}

// commentsAsBlocks are the comments made while the page was shared, as a list
// for its end. Their IDs come from the comments, so that a second try makes the
// same blocks.
func commentsAsBlocks(remote string, threads json.RawMessage) ([]any, error) {
	var all []page.Thread
	if err := json.Unmarshal(threads, &all); err != nil {
		return nil, fmt.Errorf("%w: %w", shares.ErrUnreachable, err)
	}
	var ops []any
	for _, t := range all {
		for _, m := range t.Comments {
			if t.Deleted || m.Deleted || strings.TrimSpace(m.Body) == "" {
				continue
			}
			who := m.DeviceName
			if who == "" {
				who = "Guest"
			}
			text := who
			if at, err := strconv.ParseInt(m.At, 10, 64); err == nil {
				text += ", " + time.UnixMilli(at).UTC().Format("2006-01-02 15:04") + " UTC"
			}
			ops = append(ops, object{"op": "insert", "id": workID("share-comment", remote, t.Id+m.Id), "type": "list", "text": text + ": " + m.Body})
		}
	}
	if len(ops) == 0 {
		return nil, nil
	}
	heading := object{"op": "insert", "id": workID("share-comment", remote, "heading"), "type": "heading", "text": "Comments made while this page was shared"}
	return append([]any{heading}, ops...), nil
}
