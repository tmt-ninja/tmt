//go:build colabshare

package serve

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pagefile"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// Sharing a page of this Colab: its text and files go to a share service, and
// come back when the sharing stops. The panel in the browser and tmt page share
// ask for the same operations.

// sharingBuilt: this build can share pages.
const sharingBuilt = true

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
	if req.Operation == "share.home" { // Page is the service's
		var in sharingAsk
		if strict(req.Payload, &in) != nil || in != (sharingAsk{Workspace: in.Workspace}) || in.Workspace == "" {
			return nil, colabstore.ErrInvalid
		}
		out, err := s.bringHome(ctx, req.Page, in.Workspace)
		return out, sharingRefusal(goesOn(ctx, err))
	}
	// Asked before: what ends meanwhile was at work then.
	busy := req.Operation == "share.read" && s.sharing.held(req.Page)
	out, err := s.applySharing(ctx, req.Operation, req.Page, req.Payload)
	if err == nil && busy {
		out["busy"] = true
	}
	return out, err
}

func (s *Server) applySharing(ctx context.Context, operation, id string, payload []byte) (object, error) {
	var in sharingAsk
	if strict(payload, &in) != nil || !in.fits(operation) {
		return nil, colabstore.ErrInvalid
	}
	if operation != "share.read" { // which shows a page also while it comes home
		defer s.sharing.lock(id)()
	}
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
		if in.KeepLocal {
			var ended bool
			if ended, err = s.giveUpShared(ctx, id, in.Confirmed); !ended {
				out["unconfirmed"] = true
			}
			if err == nil && !ended {
				// Asking the same service for the others would only wait once more.
				var list shares.Workspaces
				if list, err = shares.Read(s.root); slices.ContainsFunc(list.Earlier(id), func(p shares.Page) bool { return p.State == shares.AtHome }) {
					out["undeleted"] = true
				}
			}
		} else {
			err = s.stopSharing(ctx, id)
		}
		if again := !in.KeepLocal && errors.Is(err, shares.ErrNotShared); again || err == nil && out["unconfirmed"] == nil {
			// Whoever stops a page means its earlier shares too. What came home
			// just now is one of them until the service has deleted its copy.
			home, undeleted, earlier := s.endEarlier(ctx, id)
			if home != nil && home.Saved != "" {
				out["saved"] = home.Saved
			}
			if home != nil && len(home.Comments) > 0 {
				out["comments"] = home.Comments
			}
			if undeleted {
				out["undeleted"] = true
			}
			if again {
				if undeleted && earlier != nil { // an error would tell only the one
					out["unconfirmed"], earlier = true, nil
				}
				if err = earlier; err == nil {
					out["earlier"] = true
					if view, gone := s.sharingView(ctx, id); gone == nil {
						out["share"] = view
					}
					return out, nil // the page may be deleted here
				}
			} else if earlier != nil && !errors.Is(earlier, shares.ErrNotShared) {
				out["unconfirmed"] = true
			}
		}
	}
	if operation == "share.stop" && !in.KeepLocal {
		err = goesOn(ctx, err)
	}
	if err != nil {
		return nil, sharingRefusal(err)
	}
	out["share"], err = s.sharingView(ctx, id)
	return out, sharingRefusal(err)
}

// goesOn is errUnfinished for a way home that ran out of time, which asks for the
// next step. On a busy computer a large page can take a decoder longer than it may.
func goesOn(ctx context.Context, err error) error {
	var child *invoke.Error
	slow := errors.As(err, &child) && child.Kind == invoke.FailureDeadline
	if err != nil && (slow || ctx.Err() != nil) {
		return errUnfinished
	}
	return err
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

// tooLargeToShare reports whether a service refused a page because of its size.
// A page that grew in many changes can hold more than a new one takes at once.
func tooLargeToShare(ctx context.Context, s *Server, err error, text shares.Text) bool {
	var refused *shares.Refused
	if !errors.As(err, &refused) || refused.Code == shareDisk {
		return false
	}
	_, failed := s.owner.NewContent(ctx, object{"html": "", "meta": object{"title": text.Title, "pageType": "blocks"}, "blocks": text.Blocks})
	return failed != nil || refused.Status == http.StatusRequestEntityTooLarge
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
		shares.ErrUnfinished:  {409, "COLAB_SHARE_WORKSPACE_UNFINISHED", err},
		shares.ErrNoPerson:    {409, "COLAB_SHARE_NO_PERSON", err},
		shares.ErrSignIn:      {409, "COLAB_SHARE_SIGN_IN_ONLY", err},
		shares.ErrClosed:      {409, "COLAB_SHARE_CLOSED", err},
		shares.ErrDaily:       {409, "COLAB_SHARE_DAILY", err},
		shares.ErrTooLarge:    {409, "COLAB_SHARE_TOO_LARGE", err},
	} {
		if errors.Is(err, cause) {
			return code
		}
	}
	if _, full := objectchannel.Full(err); full {
		return codedError{409, "COLAB_SHARE_NO_ROOM", err}
	}
	if errors.As(err, &refused) {
		if refused.Code != shares.Replaced && lost(refused) {
			return codedError{409, "COLAB_SHARE_LOST", err}
		}
		switch refused.Code {
		case "SHARE_DISK":
			return codedError{409, "COLAB_SHARE_DISK", err}
		case shares.Replaced:
			return codedError{409, "COLAB_SHARE_REPLACED", err}
		case "SHARE_CLOSED":
			return codedError{409, "COLAB_SHARE_CLOSED", err}
		case "SHARE_OLD_LAYOUT":
			return codedError{409, "COLAB_SHARE_OLD_LAYOUT", err}
		case "SHARE_DAILY_LIMIT":
			return codedError{409, "COLAB_SHARE_DAILY", err}
		}
		return codedError{409, "COLAB_SHARE_REFUSED", err}
	}
	return err
}

var (
	errFileMissing = codedError{409, "COLAB_SHARE_FILE_MISSING", colabstore.ErrInvalid}
	errBlocksOnly  = codedError{409, "COLAB_SHARE_BLOCKS_ONLY", colabstore.ErrInvalid}
	// A service from before topic blocks takes no page that has one.
	errOldService  = codedError{409, "COLAB_SHARE_SERVICE_OLD", colabstore.ErrInvalid}
	errTooLarge    = codedError{409, "COLAB_SHARE_TOO_LARGE", colabstore.ErrCapacity}
	errUnfinished  = codedError{503, "COLAB_SHARE_UNFINISHED", context.DeadlineExceeded}
	errOtherWork   = codedError{409, "COLAB_SHARE_REFUSED", colabstore.ErrConflict}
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
	if topicOf(v) != nil {
		return nil, pageowner.ErrTopic
	}
	if meta["pageType"] != "blocks" || v.Archived() {
		return nil, errBlocksOnly
	}
	if meta["board"] != nil {
		return nil, errBoardPage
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
	workspaces, hosted := []object{}, false
	for _, w := range list.List {
		row := object{"name": w.Name, "address": w.Address, "default": w.Name == list.Default}
		if hosted = hosted || w.Hosted; w.Hosted {
			row["hosted"] = true
		}
		workspaces = append(workspaces, row)
	}
	view := object{"shared": nil, "workspaces": workspaces}
	if working := s.sharingAtWork(id); working != "" {
		view["working"] = working
	}
	if p, err := list.Page(id); err == nil {
		w, err := list.Find(p.Workspace)
		if err != nil {
			return nil, err
		}
		// An address whose making was cut off may never have opened.
		open, err := w.Addresses(ctx, p)
		if err != nil {
			open = p.Addresses
		}
		if p.State != shares.Shared {
			open = nil
		}
		shown := []object{}
		for _, a := range open {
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
	case errors.Is(err, errBoardPage):
		view["unavailable"] = "board"
	case err != nil:
		return nil, err
	default:
		goes := o.summary()
		if hosted { // what a hosted service counts, and the most it takes
			if goes["text"], err = o.text.Size(len(o.files)); err != nil {
				return nil, err
			}
			goes["hostedText"] = shares.HostedText
		}
		view["goes"] = goes
	}
	return view, nil
}

// held reports whether anything holds the page or waits for it.
func (l *pageLocks) held(page string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pages[page] != nil
}

func (s *Server) sharedPage(id string) (p shares.Page, w shares.Workspace, err error) {
	list, err := shares.Read(s.root)
	if err != nil {
		return p, w, err
	}
	if p, err = list.Page(id); err != nil {
		return p, w, err
	}
	if w, err = list.Find(p.Workspace); err == nil {
		err = w.Ready()
	}
	return p, w, err
}

// keep stores how far a page has come, also when whoever asked has gone. A
// workspace that was removed meanwhile takes no page.
func (s *Server) keep(ctx context.Context, p shares.Page) error {
	_, err := shares.Change(context.WithoutCancel(ctx), s.root, func(w *shares.Workspaces) error {
		if _, err := w.Find(p.Workspace); err != nil {
			return err
		}
		w.Put(p)
		return nil
	})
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
	p, begun := list.Page(id)
	if begun == nil {
		if p.State != shares.Starting || workspace != "" && workspace != p.Workspace {
			return shares.ErrShared
		}
		workspace = p.Workspace // a start that was cut off goes on there
	}
	w, err := list.Find(workspace)
	if err != nil {
		return err
	}
	if err = w.Ready(); err != nil {
		return err
	}
	first, err := w.FirstAddress()
	if err != nil {
		return err
	}
	if err = w.Reach(ctx); err != nil {
		return err
	}
	if begun == nil {
		at, err := w.State(ctx, p)
		if err != nil {
			return err
		}
		switch at.State {
		case "live": // it came through, and people may have written there since
			p.State = shares.Shared
			return s.keep(ctx, p)
		case "frozen": // it is on its way home, which stopping goes on with
			return shares.ErrShared
		case "retired": // it was undone
			begun = shares.ErrNotShared
		}
	}
	if begun != nil {
		p = shares.Page{ID: id, Workspace: w.Name, Remote: colabmodel.NewGeneratedID(), State: shares.Starting, Addresses: []shares.Address{first}, By: first.Name}
	}
	out, err := s.leave(ctx, p)
	if err != nil {
		if begun == nil { // the try before may still come through
			return s.unstart(ctx, w, p, err)
		}
		return errors.Join(err, s.back(ctx, id))
	}
	if err = w.Publish(ctx, p, out.text, out.files); begun != nil && shares.NothingSent(err) {
		return errors.Join(err, s.back(ctx, id))
	} else if err != nil {
		if tooLargeToShare(ctx, s, err, out.text) {
			err = errTooLarge
		} else if refused := (*shares.Refused)(nil); errors.As(err, &refused) && refused.Status == http.StatusBadRequest && colabschema.HasTopicBlock(out.text.Blocks) {
			err = errOldService
		}
		return s.unstart(ctx, w, p, err)
	}
	p.State = shares.Shared
	return s.keep(ctx, p)
}

// unstart opens a page here again whose start failed because of err. If the
// service does not answer now, it stays closed and on the list, and starting or
// stopping goes on later. One that came through after all is shared.
func (s *Server) unstart(ctx context.Context, w shares.Workspace, p shares.Page, err error) error {
	there, undo := takenBack(context.WithoutCancel(ctx), w, p)
	switch {
	case undo != nil:
		return errors.Join(err, undo)
	case there:
		p.State = shares.Shared
		return s.keep(ctx, p)
	}
	return errors.Join(err, s.back(ctx, p.ID))
}

// takenBack sees to it that a page which is not in its service never comes there.
// there tells that it is: whoever signs in may have written in it before anything
// here knew, so it is left as it is and has to come home first. The service checks
// that in the step that would delete it.
func takenBack(ctx context.Context, w shares.Workspace, p shares.Page) (there bool, err error) {
	at, err := w.State(ctx, p)
	if err != nil || at.State == "live" || at.State == "frozen" {
		return err == nil, err
	}
	if err = w.Drop(ctx, p); stillOpen(err) {
		return true, nil
	}
	return false, err
}

// stillOpen reports that a service did not delete a page that people can change.
func stillOpen(err error) bool {
	var refused *shares.Refused
	return errors.As(err, &refused) && refused.Code == "SHARE_OPEN"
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
	if len(out.files) == 0 {
		return out, nil
	}
	here, err := s.filesHere(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	for i, f := range out.files {
		out.files[i].Data, err = here.read(ctx, f.ID)
		if errors.Is(err, page.ErrAttachmentMissing) {
			return nil, errFileMissing
		}
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Server) withdraw(ctx context.Context, w shares.Workspace, p shares.Page) error {
	if _, err := endForGood(ctx, w, p); err != nil {
		return err
	}
	return w.Drop(ctx, p)
}

// endForGood stops every change to the shared page and then ends its addresses.
// A page that is not there has none. revision is the page's last.
func endForGood(ctx context.Context, w shares.Workspace, p shares.Page) (revision uint64, err error) {
	var refused *shares.Refused
	if revision, err = w.Freeze(ctx, p); err != nil && !(errors.As(err, &refused) && refused.Status == http.StatusNotFound) {
		return 0, err
	}
	return revision, w.EndAll(ctx, p)
}

func (s *Server) addAddress(ctx context.Context, id string, in sharingAsk) (string, error) {
	p, w, err := s.sharedPage(id)
	if err != nil {
		return "", err
	}
	if p.State != shares.Shared {
		return "", shares.ErrNotShared
	}
	if w.Hosted {
		return "", shares.ErrSignIn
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
		open, unread := w.Addresses(ctx, p)
		if unread != nil {
			return unread
		}
		if !slices.ContainsFunc(open, func(a shares.Address) bool { return a.ID == address }) {
			return err
		}
	}
	if err = w.End(ctx, p, address); err != nil {
		return err
	}
	p.Addresses = slices.DeleteFunc(slices.Clone(p.Addresses), func(a shares.Address) bool { return a.ID == address })
	return s.keep(ctx, p)
}

// addressURL returns an address as a person uses it.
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

// stopSharing freezes the page there, takes all of it home and opens it here
// again. endEarlier then takes the closed copy out of the service. Cut off
// anywhere, it can be done again.
func (s *Server) stopSharing(ctx context.Context, id string) error {
	p, w, err := s.sharedPage(id)
	if err != nil {
		return err
	}
	if p.State == shares.Starting {
		if there, err := takenBack(ctx, w, p); err != nil {
			return err
		} else if !there {
			return s.back(ctx, id) // the page here is as it was
		}
	}
	if p.State == shares.AtHome {
		return s.leaveThere(ctx, p) // an earlier build kept the page closed until its copy was deleted
	}
	last, err := endForGood(ctx, w, p)
	if err != nil {
		return err
	}
	p.State, p.Addresses = shares.Stopping, nil
	if err = s.keep(ctx, p); err != nil {
		return err
	}
	home, files, err := s.fetch(ctx, w, p, last)
	if err != nil {
		return err
	}
	if err = s.takeHome(ctx, &p, home, files); err != nil {
		return err
	}
	p.State = shares.AtHome
	return s.leaveThere(ctx, p)
}

// fetch reads the closed page there as of its last revision. files brings its files.
func (s *Server) fetch(ctx context.Context, w shares.Workspace, p shares.Page, last uint64) (*shares.Home, bringing, error) {
	home, err := w.Fetch(ctx, p)
	if err != nil {
		return nil, nil, err
	}
	if home.Revision != last {
		return nil, nil, fmt.Errorf("%w: not the page's last text", errUnfinished)
	}
	until := time.Now().Add(s.filesWithin)
	return home, func(page string) (map[string]string, error) {
		return s.filesHome(ctx, w, p, page, home.Files, until)
	}, nil
}

// leaveThere opens the page here and remembers the one that its service has.
func (s *Server) leaveThere(ctx context.Context, p shares.Page) error {
	_, err := shares.Change(context.WithoutCancel(ctx), s.root, func(w *shares.Workspaces) error { w.Leave(p); return nil })
	if err == nil {
		s.owner.Away.Set(p.ID, false)
	}
	return err
}

// lost reports that a service does not have the page: it says so, or it is
// another one, with another key, or another computer has it now.
func lost(r *shares.Refused) bool {
	return r.Status == http.StatusNotFound || r.Status == http.StatusUnauthorized || r.Code == shares.Replaced
}

// giveUpShared ends the sharing without the shared text, so that a page whose
// service is gone does not stay closed. A service that has the page gives it
// back instead.
//
// ended is whether nobody can open the shared page any more, as far as its
// service has said so. The page is remembered for endEarlier until the service
// has said that its copy is gone too.
func (s *Server) giveUpShared(ctx context.Context, id string, confirmed bool) (ended bool, err error) {
	p, w, err := s.sharedPage(id)
	if err != nil {
		return false, err
	}
	there, err := w.Has(ctx, p)
	var refused *shares.Refused
	switch {
	case there:
		return false, errStillThere
	case err != nil && !errors.Is(err, shares.ErrUnreachable) && !(errors.As(err, &refused) && lost(refused)):
		return false, err
	case !confirmed:
		return false, errUnconfirmed
	}
	// Taken out, it cannot come there later either.
	if err == nil {
		if gone := w.Drop(ctx, p); gone == nil {
			return true, s.back(ctx, id)
		} else if stillOpen(gone) {
			return false, errStillThere // it came there just now
		}
	}
	ended = err == nil || p.State == shares.Stopping
	if p.State == shares.Stopping {
		p.State = shares.AtHome // its addresses have ended, and the copy is left
	}
	return ended, s.leaveThere(ctx, p)
}

// endEarlier ends the shares of a page that giveUpShared left unconfirmed, and
// deletes what their services have of it. The page here does not change. home is
// the last one of them that nobody can open any more, and undeleted tells that
// the copy of such a one is left. failed is about the others.
func (s *Server) endEarlier(ctx context.Context, id string) (home *shares.Page, undeleted bool, failed error) {
	list, err := shares.Read(s.root)
	if err != nil {
		return nil, false, err
	}
	earlier := list.Earlier(id)
	if len(earlier) == 0 {
		return nil, false, shares.ErrNotShared
	}
	for _, p := range earlier { // one service that is gone does not keep the others
		w, err := list.Find(p.Workspace)
		if err = cmp.Or(err, w.Ready()); err == nil && p.State == shares.AtHome {
			err = w.Drop(ctx, p)
		}
		if err == nil && p.State != shares.AtHome || stillOpen(err) { // an earlier build did not close it
			err = s.withdraw(ctx, w, p)
		}
		if err == nil {
			_, err = shares.Change(context.WithoutCancel(ctx), s.root, func(w *shares.Workspaces) error { w.Confirm(p); return nil })
		}
		if p.State != shares.AtHome {
			failed = cmp.Or(failed, err)
			continue
		}
		home, undeleted = &p, undeleted || err != nil
	}
	return home, undeleted, failed
}

// takeHome stores the shared text in the page it came from, as one more change,
// or in a new page when that one does not take it. Comments that find no room
// beside the text get pages of their own. A second try finds what the first made.
func (s *Server) takeHome(ctx context.Context, p *shares.Page, home *shares.Home, files bringing) error {
	comments, err := commentsAsBlocks(p.Remote, home.Threads)
	if err != nil {
		return err
	}
	if err = s.writeHome(ctx, p, home, comments, files); err == nil || !doesNotFit(err) {
		return err
	}
	if err = s.writeHome(ctx, p, home, nil, files); doesNotFit(err) {
		if len(home.Files) == 0 {
			files = nil
		}
		if p.Saved, err = s.newHome(ctx, "share-home", p.Remote, home, nil, files); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	return s.commentsHome(ctx, p, home, comments)
}

// commentsHome puts the comments into pages of their own.
func (s *Server) commentsHome(ctx context.Context, p *shares.Page, home *shares.Home, comments []any) error {
	p.Comments = nil
	for n, part := range commentPages(comments) {
		var list shares.Home
		list.Meta.Title = "Comments: " + string([]rune(home.Meta.Title)[:min(len([]rune(home.Meta.Title)), 80)])
		if n > 0 {
			list.Meta.Title += fmt.Sprintf(" (%d)", n+1)
		}
		id, err := s.newHome(ctx, "share-comments", p.Remote+strconv.Itoa(n), &list, part, nil)
		if err != nil {
			return err
		}
		p.Comments = append(p.Comments, id)
	}
	return nil
}

// writeHome gives the page here the shared text and the comments, after the files.
func (s *Server) writeHome(ctx context.Context, p *shares.Page, home *shares.Home, comments []any, files bringing) error {
	names, err := files(p.ID)
	if err != nil {
		return err
	}
	text := *home
	text.Blocks = colabschema.RenameFiles(home.Blocks, names)
	var written object
	if err = (nativePage{s}).commit(ctx, p.ID, func(v *page.View) (*page.Publication, error) {
		content, err := s.homeContent(v.Content, &text, comments)
		if err != nil {
			return nil, err
		}
		written, _ = content["blocks"].(object)
		return s.wholeText(ctx, v, content)
	}); err != nil {
		return err
	}
	return s.readBack(ctx, p.ID, written, true, true, home, names)
}

// readBack reads a page from the store again, before its service is told to
// remove its copy: title, icon, every block as it was written, and each file's
// name and bytes. Another try writes what is not there. A page of comments that an
// earlier try made is only added to, so there a block may stand at another place:
// placed is false. titled is whether this try wrote the title: a page that an
// earlier one made got its title then, and may have been renamed since.
func (s *Server) readBack(ctx context.Context, id string, written object, placed, titled bool, home *shares.Home, names map[string]string) error {
	v, err := s.owner.Read(ctx, id)
	if err != nil {
		return err
	}
	stored, _ := v.Content["blocks"].(object)
	for block, value := range written {
		here := stored[block]
		if !placed {
			value, here = withoutPlace(value), withoutPlace(here)
		}
		same, err := sameJSON(value, here)
		if err != nil {
			return err
		}
		if !same {
			return fmt.Errorf("%w: a block is not here as it was sent", errUnfinished)
		}
	}
	meta, _ := v.Content["meta"].(object)
	for _, pair := range [][2]any{{home.Meta.Title, meta["title"]}, {home.Meta.Icon, meta["icon"]}} {
		if same, err := sameJSON(pair[0], pair[1]); err != nil {
			return err
		} else if titled && !same {
			return fmt.Errorf("%w: the title or icon is not here as it was sent", errUnfinished)
		}
	}
	if len(home.Files) == 0 {
		return nil
	}
	cut, err := nativePage{s}.Capture(ctx, id)
	if err != nil {
		return err
	}
	errFile := fmt.Errorf("%w: a file is not here as it was sent", errUnfinished)
	var listed []colabmodel.AttachmentDescriptor
	for _, f := range home.Files {
		name := cmp.Or(names[f.ID], f.ID)
		i := slices.IndexFunc(cut.Listed, func(d colabmodel.AttachmentDescriptor) bool { return d.AttachmentID == name })
		if i < 0 {
			return errFile
		}
		listed = append(listed, cut.Listed[i])
	}
	here, err := s.filesHere(ctx, id)
	if err != nil {
		return err
	}
	for i, f := range home.Files {
		if same, err := here.same(ctx, listed[i], f); err != nil {
			return err
		} else if !same {
			return errFile
		}
	}
	return nil
}

// filesHere reads the files of a page that nobody changes now, so the page is
// read only once for all of them: it can be large.
type filesHere struct {
	client *objectchannel.Client
	view   *page.View
}

func (s *Server) filesHere(ctx context.Context, id string) (f filesHere, err error) {
	if f.client = s.objectClient(ctx); f.client == nil {
		return f, objectchannel.ErrUnavailable
	}
	f.view, err = s.attachmentView(ctx, id)
	return f, err
}

func (f filesHere) read(ctx context.Context, id string) ([]byte, error) {
	found := f.view.AttachmentSelectors(id)
	if len(found) != 1 {
		return nil, ErrAttachmentNotFound
	}
	d, err := f.view.ResolveAttachment(found[0])
	if err != nil {
		return nil, err
	}
	secret, public, err := f.view.AttachmentKey(d)
	if err != nil {
		return nil, err
	}
	defer clear(secret[:])
	unchanged := func(context.Context) error { return nil }
	return f.client.Read(ctx, objectchannel.Binding{}, d, d.Epoch, found[0], objectchannel.Asset{Context: d.Context(), Secret: secret, Public: public}, unchanged)
}

// same compares a file here with the one that the page's service has.
func (f filesHere) same(ctx context.Context, d colabmodel.AttachmentDescriptor, file shares.File) (bool, error) {
	if d.Filename != file.Name || d.PlaintextBytes != strconv.FormatUint(file.Bytes, 10) {
		return false, nil
	}
	data, err := f.read(ctx, d.AttachmentID)
	return err == nil && shares.HashOf(data) == file.SHA256, err
}

func withoutPlace(value any) any {
	block, ok := value.(object)
	if !ok {
		return value
	}
	block = maps.Clone(block)
	delete(block, "pos")
	return block
}

// sameJSON compares values that came by different ways, whatever holds their numbers.
func sameJSON(a, b any) (bool, error) {
	var plain [2]any
	for i, value := range []any{a, b} {
		raw, err := json.Marshal(value)
		if err != nil {
			return false, err
		}
		if err = json.Unmarshal(raw, &plain[i]); err != nil {
			return false, err
		}
	}
	return reflect.DeepEqual(plain[0], plain[1]), nil
}

// bringing gives a page its files, and says which of them got other IDs.
type bringing = func(page string) (names map[string]string, err error)

// filesHome gives a page the files that it does not have yet. They keep their
// IDs. Only a file whose ID a try used that was cut off, or that another file here
// has, gets another, which names has. They come some at a time, so that a second try goes on where this one was
// cut off, and never all are in memory.
func (s *Server) filesHome(ctx context.Context, w shares.Workspace, p shares.Page, id string, files []shares.File, until time.Time) (names map[string]string, err error) {
	cut, err := nativePage{s}.Capture(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, nil
	}
	here, err := s.filesHere(ctx, id)
	if err != nil {
		return nil, err
	}
	listed := map[string]colabmodel.AttachmentDescriptor{}
	for _, d := range cut.Listed {
		listed[d.AttachmentID] = d
	}
	another := func(name string, file shares.File) (bool, error) {
		d, ok := listed[name]
		if !ok {
			return cut.Used(name), nil
		}
		same, err := here.same(ctx, d, file)
		return !same, err
	}
	names = map[string]string{}
	var missing []shares.File
	var sizes []uint64
	for _, file := range files {
		name := file.ID
		for n := 0; ; n++ {
			if taken, err := another(name, file); err != nil {
				return nil, err
			} else if !taken {
				break
			}
			name = workID("share-file", p.Remote, file.ID+strconv.Itoa(n))
		}
		if name != file.ID {
			names[file.ID] = name
		}
		if _, ok := listed[name]; !ok {
			missing, sizes = append(missing, file), append(sizes, file.Bytes)
		}
	}
	if len(missing) == 0 {
		return names, nil
	}
	if room, err := pagefile.Room(cut.Listed, pagefile.PageBytes, sizes...); err != nil {
		return nil, err
	} else if !room {
		return nil, colabstore.ErrCapacity // before any of them is on the page
	}
	// Nobody writes to the page, and List compares it again.
	target := objectchannel.Target{Current: func(context.Context, colabmodel.AttachmentDescriptor, string) error { return nil }}
	list := func(some []objectchannel.File) error {
		err := objectchannel.List(ctx, nativePage{s}, id, some, func(u objectchannel.Upload, sealed []byte) error {
			return here.client.Resume(ctx, target, u, sealed)
		})
		// A step that time cuts off leaves files at home that no page lists, so
		// none is begun late.
		if err == nil && time.Now().After(until) {
			err = errUnfinished
		}
		return err
	}
	var some []objectchannel.File
	size := uint64(0)
	for _, f := range missing {
		if len(some) == 16 || len(some) > 0 && size+f.Bytes > colabmodel.AttachmentPlaintextBytes {
			if err = list(some); err != nil {
				return nil, err
			}
			some, size = nil, 0
		}
		data, err := w.Download(ctx, p, f)
		if err != nil {
			return nil, err
		}
		some, size = append(some, objectchannel.File{ID: cmp.Or(names[f.ID], f.ID), Name: f.Name, Data: data}), size+f.Bytes
	}
	return names, list(some)
}

// doesNotFit reports a text that a page here does not take. The changes that it
// had since they were last combined are no reason: the write combines them first.
func doesNotFit(err error) bool {
	var refused *colabschema.BlockRefused
	code := contentCode(err)
	pageFull, _ := objectchannel.Full(err)
	return pageFull || errors.As(err, &refused) || errors.Is(err, colabdecoder.ErrRejected) || code == "COLAB_INVALID" || code == "COLAB_CAPACITY"
}

func emptyPage() object {
	return object{"html": "", "meta": object{"pageType": "blocks"}, "blocks": object{}}
}

// newHome makes a page for what came home, or finishes the one that an earlier
// try made. A page near its limits can be too large to be made in one step.
func (s *Server) newHome(ctx context.Context, domain, key string, home *shares.Home, comments []any, files bringing) (string, error) {
	id := workID(domain, s.Space(), key)
	content, err := s.homeContent(emptyPage(), home, comments)
	if err != nil {
		return "", err
	}
	there := false // since an earlier try
	create := func(blocks object) error {
		s.writer.Lock()
		defer s.writer.Unlock()
		if _, err := s.owner.Store.Snapshot(ctx, s.owner.Key, id); err == nil {
			there = true
			return nil
		}
		return s.owner.CreateIn(ctx, id, s.local, object{"html": "", "meta": content["meta"], "blocks": blocks}, "")
	}
	blocks := content["blocks"].(object)
	if files != nil {
		// Only a page that is there takes files, and they come before the text.
		if err = create(object{}); err != nil {
			return "", err
		}
		names, err := files(id)
		if err != nil {
			return "", err
		}
		blocks = colabschema.RenameFiles(blocks, names)
		if err = s.fill(ctx, id, blocks); err != nil {
			return "", err
		}
		return id, s.readBack(ctx, id, blocks, true, !there, home, names)
	}
	if err = create(blocks); doesNotFit(err) || errors.Is(err, colabdecoder.ErrInvalidOutput) {
		var some object
		if some, _, err = addBlocks(object{}, blocks, 2<<20); err == nil {
			err = create(some)
		}
	}
	if err != nil {
		return "", err
	}
	if err = s.fill(ctx, id, blocks); err != nil {
		return "", err
	}
	return id, s.readBack(ctx, id, blocks, comments == nil, !there, home, nil)
}

// fill adds the blocks that a new page does not have yet.
func (s *Server) fill(ctx context.Context, id string, blocks object) error {
	for more := true; more; {
		err := nativePage{s}.commit(ctx, id, func(v *page.View) (*page.Publication, error) {
			old, _ := v.Content["blocks"].(object)
			now, left, err := addBlocks(old, blocks, 1<<20)
			if more = left; err != nil || len(now) == len(old) {
				return nil, err
			}
			return s.wholeText(ctx, v, object{"html": v.Content["html"], "meta": v.Content["meta"], "blocks": now})
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// addBlocks adds blocks that a page does not have, parents first, until step
// bytes are passed. more reports that some are left.
func addBlocks(old, blocks object, step int) (now object, more bool, err error) {
	now = object{}
	maps.Copy(now, old)
	size := 0
	for added := true; added; {
		added = false
		for _, id := range slices.Sorted(maps.Keys(blocks)) {
			parent := str(blocks[id].(object)["parent"])
			if now[id] != nil || parent != "root" && now[parent] == nil {
				continue
			}
			if size > step {
				return now, true, nil
			}
			raw, err := json.Marshal(blocks[id])
			if err != nil {
				return nil, false, err
			}
			now[id], added = blocks[id], true
			size += len(raw)
		}
	}
	return now, false, nil
}

// A page of comments stays well within the limits of a page, by its size as it is
// stored.
const (
	pageComments     = 1500
	pageCommentBytes = 2 << 20
)

// commentPages divides the list of comments. Each part has the heading.
func commentPages(comments []any) (parts [][]any) {
	if len(comments) == 0 {
		return nil
	}
	for _, part := range inParts(comments[1:], pageComments, pageCommentBytes) {
		parts = append(parts, append([]any{comments[0]}, part...))
	}
	return parts
}

// inParts divides operations that add text into parts of at most most, and of
// this many bytes unless one alone has more.
func inParts(ops []any, most, bytes int) (parts [][]any) {
	size := 0
	for _, op := range ops {
		raw, _ := json.Marshal(op.(object)["text"]) // a string
		size += len(raw)
		if n := len(parts) - 1; n < 0 || size > bytes || len(parts[n]) == most {
			parts, size = append(parts, nil), len(raw)
		}
		parts[len(parts)-1] = append(parts[len(parts)-1], op)
	}
	return parts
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
	blocks := object{}
	maps.Copy(blocks, home.Blocks)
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
	for _, ops := range inParts(comments, 200, 512<<10) {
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
// same blocks. Every comment gets a block: where that ID is taken, it comes from
// the writers too. The others keep theirs, as a page of comments that an earlier
// try made is only added to.
func commentsAsBlocks(remote string, threads json.RawMessage) ([]any, error) {
	var all []page.Thread
	if err := json.Unmarshal(threads, &all); err != nil {
		return nil, fmt.Errorf("%w: %w", shares.ErrUnreachable, err)
	}
	// In the order of time. Answers stay with their comment.
	began := func(t page.Thread) int64 {
		if len(t.Comments) == 0 {
			return 0
		}
		at, _ := strconv.ParseInt(t.Comments[0].At, 10, 64)
		return at
	}
	slices.SortStableFunc(all, func(a, b page.Thread) int { return cmp.Compare(began(a), began(b)) })
	// A comment may have characters that a block does not take.
	plain := func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}
	var ops []any
	used := map[string]bool{}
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
			block := workID("share-comment", remote, t.Id+m.Id)
			if used[block] {
				block = workID("share-comment", remote, t.Writer+t.Id+m.Writer+m.Id)
			}
			used[block] = true
			ops = append(ops, object{"op": "insert", "id": block, "type": "list", "text": strings.Map(plain, text+": "+m.Body)})
		}
	}
	if len(ops) == 0 {
		return nil, nil
	}
	heading := object{"op": "insert", "id": workID("share-comment", remote, "heading"), "type": "heading", "text": "Comments made while this page was shared"}
	return append([]any{heading}, ops...), nil
}
