package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// What whoever shares can ask for: publish a page, make and end its addresses,
// read it, and take it away.

const (
	publishWithin = 5 * time.Minute
	publishBytes  = 256 << 20 // a page with all its files
	pageBytes     = colabschema.MaxStateBytes
	nameLength    = 64
)

var (
	errShareInvalid = errors.New("the request does not fit")
	errShareUnknown = errors.New("no such page")
	errShareOpen    = errors.New("an address of the page is still open")
	errShareExists  = errors.New("the page's ID is taken")
)

type givenAddress struct {
	ID   string `json:"id"`
	Hash string `json:"hash"`
	Edit bool   `json:"edit"`
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
}

type givenPage struct {
	Title     string         `json:"title"`
	Icon      any            `json:"icon,omitempty"`
	Blocks    object         `json:"blocks"`
	Addresses []givenAddress `json:"addresses"`
}

func (h *ShareService) ownerRequest(w http.ResponseWriter, r *http.Request, rest string) {
	if !h.isOwner(r) {
		h.refuse(w, http.StatusUnauthorized, "SHARE_KEY")
		return
	}
	var out any
	err := errShareUnknown
	parts := strings.Split(rest, "/")
	valid := len(parts) > 1 && colabmodel.ValidGeneratedID(parts[1])
	switch what := r.Method + " " + parts[0]; {
	case what == "GET pages" && len(parts) == 1:
		out, err = h.sharedPages(r.Context())
	case what == "DELETE addresses" && len(parts) == 2 && valid:
		err = h.change(func() error { return h.endAddresses(r.Context(), parts[1], "") })
	case parts[0] != "pages" || !valid:
	case len(parts) == 2 && r.Method == http.MethodPost:
		err = h.change(func() error { return h.publishPage(w, r, parts[1]) })
	case len(parts) == 2 && r.Method == http.MethodGet:
		out, err = h.sharedPage(r.Context(), parts[1])
	case len(parts) == 2 && r.Method == http.MethodDelete:
		err = h.change(func() error { return h.removePage(r.Context(), parts[1]) })
	case len(parts) == 3 && parts[2] == "addresses" && r.Method == http.MethodPost:
		err = h.change(func() error { return h.addAddress(w, r, parts[1]) })
	case len(parts) == 3 && parts[2] == "addresses" && r.Method == http.MethodDelete:
		err = h.change(func() error { return h.endAddresses(r.Context(), "", parts[1]) })
	case len(parts) == 4 && parts[2] == "files" && r.Method == http.MethodGet && colabmodel.ValidGeneratedID(parts[3]):
		var data []byte
		if data, err = h.sharedFile(r.Context(), parts[1], parts[3]); err == nil {
			sendFile(w, data)
			return
		}
	}
	switch {
	case err != nil:
		h.failed(w, err)
	case out == nil:
		w.WriteHeader(http.StatusNoContent)
	default:
		respond(w, http.StatusOK, out)
	}
}

// change runs a write that stopping waits for.
func (h *ShareService) change(do func() error) error {
	if !h.admit() {
		return ErrUnavailable
	}
	defer h.admitted.Done()
	return do()
}

func decodeOwner(r io.Reader, into any) error {
	d := json.NewDecoder(r)
	d.UseNumber()
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return tooLarge(err)
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return errShareInvalid
	}
	return nil
}

func tooLarge(err error) error {
	var most *http.MaxBytesError
	if errors.As(err, &most) {
		return colabstore.ErrCapacity
	}
	return errors.Join(errShareInvalid, err)
}

// validPersonName admits what a person or an agent is called, on one line.
func validPersonName(name string) bool {
	return utf8.ValidString(name) && name != "" && strings.TrimSpace(name) == name && utf8.RuneCountInString(name) <= nameLength && !strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) })
}

func readAddresses(page string, given []givenAddress) (hashes [][32]byte, list []pagestore.Address, err error) {
	now := uint64(time.Now().UnixMilli())
	for _, g := range given {
		hash, ok := colabmodel.Binary(g.Hash, 32)
		if !ok || len(hash) != 32 || !colabmodel.ValidGeneratedID(g.ID) || g.Kind != pagestore.BrowserAddress && g.Kind != pagestore.MCPAddress || g.Name != "" && (g.Kind == pagestore.BrowserAddress || !validPersonName(g.Name)) {
			return nil, nil, errShareInvalid
		}
		hashes = append(hashes, [32]byte(hash))
		list = append(list, pagestore.Address{ID: g.ID, Page: page, Edit: g.Edit, Kind: g.Kind, Name: g.Name, Made: now})
	}
	return hashes, list, nil
}

func (h *ShareService) publishPage(w http.ResponseWriter, r *http.Request, id string) error {
	h.publish.Lock() // one at a time: all of it is in memory
	defer h.publish.Unlock()
	limits := http.NewResponseController(w)
	_ = limits.SetReadDeadline(time.Now().Add(publishWithin))
	_ = limits.SetWriteDeadline(time.Now().Add(publishWithin))
	r.Body = http.MaxBytesReader(w, r.Body, publishBytes)
	form, err := r.MultipartReader()
	if err != nil {
		return errors.Join(errShareInvalid, err)
	}
	given, files, err := readPublication(form)
	if err != nil {
		return err
	}
	hashes, addresses, err := readAddresses(id, given.Addresses)
	if err != nil || len(addresses) == 0 {
		return errors.Join(errShareInvalid, err)
	}
	meta := object{"title": given.Title, "pageType": "blocks"}
	if given.Icon != nil {
		meta["icon"] = given.Icon
	}
	content := object{"html": "", "meta": meta, "blocks": given.Blocks}
	if err = colabschema.ValidateContent(content); err != nil {
		return errors.Join(errShareInvalid, err)
	}
	var ids []string
	for _, f := range files {
		ids = append(ids, f.id)
	}
	if !colabschema.ShowsExactly(given.Blocks, ids) { // also when an ID comes twice
		return errShareInvalid
	}
	known, err := h.sameAgain(r.Context(), id, content, addresses)
	if err != nil {
		return err
	}
	if !known {
		seal, forget := h.sealFiles(files)
		h.writer.Lock()
		err = h.owner.CreateWithFiles(r.Context(), id, h.local, content, seal)
		h.writer.Unlock()
		if err != nil {
			return errors.Join(err, forget())
		}
	}
	return h.makeAddresses(r.Context(), hashes, addresses)
}

// sameAgain reports whether this very request made the page before, perhaps
// without its addresses. An ID that anything else has or had is taken.
func (h *ShareService) sameAgain(ctx context.Context, id string, content object, given []pagestore.Address) (bool, error) {
	catalog, err := h.Catalog(ctx)
	if err != nil {
		return false, err
	}
	i := slices.IndexFunc(catalog.All, func(p colabstore.PageID) bool { return p.ID == id })
	if i < 0 {
		return false, nil
	}
	if catalog.All[i].Deleted {
		return false, errShareExists
	}
	all, err := h.addresses().Addresses(ctx)
	if err != nil {
		return false, err
	}
	had := map[string]bool{}
	for _, a := range all {
		if a.Page == id {
			had[a.ID] = true
		}
	}
	if len(had) > 0 { // people may have changed the page since
		if slices.ContainsFunc(given, func(a pagestore.Address) bool { return !had[a.ID] }) {
			return false, errShareExists
		}
		return true, nil
	}
	v, err := h.owner.Read(ctx, id)
	if err != nil {
		return false, err
	}
	was, _ := v.Content["meta"].(object)
	meta := content["meta"].(object)
	for _, pair := range [][2]any{{was["title"], meta["title"]}, {was["icon"], meta["icon"]}, {v.Content["blocks"], content["blocks"]}} {
		before, err := json.Marshal(pair[0])
		if err != nil {
			return false, err
		}
		now, err := json.Marshal(pair[1])
		if err != nil {
			return false, err
		}
		if !bytes.Equal(before, now) {
			return false, errShareExists
		}
	}
	return true, nil
}

func readPublication(form *multipart.Reader) (given givenPage, files []newFile, err error) {
	for {
		part, err := form.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return given, nil, tooLarge(err)
		}
		name := part.FormName()
		if given.Blocks == nil {
			if name != "page" {
				return given, nil, errShareInvalid
			}
			if err = decodeOwner(http.MaxBytesReader(nil, part, pageBytes), &given); err != nil {
				return given, nil, err
			}
			if given.Blocks == nil {
				return given, nil, errShareInvalid
			}
			continue
		}
		if !colabmodel.ValidGeneratedID(name) || part.FileName() == "" || len(files) == colabmodel.DocumentAttachments {
			return given, nil, errShareInvalid
		}
		data, err := io.ReadAll(io.LimitReader(part, colabmodel.AttachmentPlaintextBytes+1))
		if err != nil {
			return given, nil, tooLarge(err)
		}
		if len(data) > colabmodel.AttachmentPlaintextBytes {
			return given, nil, colabstore.ErrCapacity
		}
		files = append(files, newFile{name, part.FileName(), data})
	}
	if given.Blocks == nil {
		return given, nil, errShareInvalid
	}
	return given, files, nil
}

func (h *ShareService) addAddress(w http.ResponseWriter, r *http.Request, id string) error {
	var given givenAddress
	if err := decodeOwner(http.MaxBytesReader(w, r.Body, 4<<10), &given); err != nil {
		return err
	}
	hashes, list, err := readAddresses(id, []givenAddress{given})
	if err != nil {
		return err
	}
	return h.makeAddresses(r.Context(), hashes, list)
}

// makeAddresses takes the writer's turn, so that no page goes while it gets one.
func (h *ShareService) makeAddresses(ctx context.Context, hashes [][32]byte, list []pagestore.Address) error {
	h.writer.Lock()
	defer h.writer.Unlock()
	if _, err := h.readShared(ctx, list[0].Page); err != nil { // the page store has it from here on
		return err
	}
	return h.addresses().MakeAddresses(ctx, hashes, list)
}

func (h *ShareService) hasPage(ctx context.Context, id string) (bool, error) {
	catalog, err := h.Catalog(ctx)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(catalog.Pages, func(p colabstore.CatalogPage) bool { return p.ID == id }), nil
}

func (h *ShareService) readShared(ctx context.Context, id string) (*page.View, error) {
	if known, err := h.hasPage(ctx, id); err != nil {
		return nil, err
	} else if !known {
		return nil, errShareUnknown
	}
	return h.readForGuest(ctx, id)
}

func (h *ShareService) sharedPages(ctx context.Context) (any, error) {
	catalog, err := h.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	addresses, err := h.addresses().Addresses(ctx)
	if err != nil {
		return nil, err
	}
	pages := []object{}
	for _, p := range catalog.Pages {
		v, err := h.readForGuest(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		open := []object{}
		for _, a := range addresses {
			if a.Page == p.ID && a.Ended == 0 {
				open = append(open, object{"id": a.ID, "edit": a.Edit, "kind": a.Kind, "name": a.Name, "made": a.Made})
			}
		}
		meta, _ := v.Content["meta"].(object)
		pages = append(pages, object{"page": p.ID, "title": meta["title"], "addresses": open})
	}
	return object{"version": 1, "pages": pages}, nil
}

func (h *ShareService) sharedPage(ctx context.Context, id string) (any, error) {
	v, err := h.readShared(ctx, id)
	if err != nil {
		return nil, err
	}
	owner, err := h.owner.Pages.Open(ctx, id, time.Now())
	if err != nil {
		return nil, err
	}
	state, _ := owner.View()
	files := []object{}
	for _, c := range v.AttachmentCandidates() {
		d := c.Descriptor
		if c.Source != "document" || !colabschema.GuestFile(state.Blocks, d.AttachmentID) {
			continue
		}
		size, err := strconv.ParseUint(d.PlaintextBytes, 10, 64)
		if err != nil {
			return nil, err
		}
		files = append(files, object{"id": d.AttachmentID, "name": d.Filename, "bytes": size})
	}
	meta := object{"title": state.Meta["title"]}
	if icon := state.Meta["icon"]; icon != nil {
		meta["icon"] = icon
	}
	all := v.Conversations()
	return object{"meta": meta, "blocks": state.Blocks, "threads": all.GuestThreads(), "replies": all.GuestReplies(), "files": files}, nil
}

func (h *ShareService) sharedFile(ctx context.Context, id, file string) ([]byte, error) {
	v, err := h.readShared(ctx, id)
	if err != nil {
		return nil, err
	}
	return h.shareFile(v, file)
}

// removePage takes a page out of the service once nobody can use it.
func (h *ShareService) removePage(ctx context.Context, id string) error {
	h.writer.Lock()
	defer h.writer.Unlock()
	list, err := h.addresses().Addresses(ctx)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(list, func(a pagestore.Address) bool { return a.Page == id && a.Ended == 0 }) {
		return errShareOpen
	}
	v, err := h.readShared(ctx, id)
	if errors.Is(err, errShareUnknown) {
		return nil // it is gone already
	}
	if err != nil {
		return err
	}
	objects := pageObjects(v)
	if _, err = h.owner.Transition(ctx, v, colabmodel.NewGeneratedID(), "page.delete", object{}, &colabstore.DeleteActor{Kind: "cli"}); err != nil {
		return err
	}
	for _, o := range objects {
		if err = h.files.Delete(o); err != nil {
			return err // the page is gone, and the next start removes the rest
		}
	}
	return nil
}
