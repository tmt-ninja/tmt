package serve

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/sharepage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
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
	err := sharepage.ErrUnknown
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
		err = h.change(func() error { return h.pages.Remove(r.Context(), parts[1]) })
	case len(parts) == 3 && parts[2] == "addresses" && r.Method == http.MethodPost:
		err = h.change(func() error { return h.addAddress(w, r, parts[1]) })
	case len(parts) == 3 && parts[2] == "addresses" && r.Method == http.MethodDelete:
		err = h.change(func() error { return h.endAddresses(r.Context(), "", parts[1]) })
	case len(parts) == 4 && parts[2] == "files" && r.Method == http.MethodGet && colabmodel.ValidGeneratedID(parts[3]):
		var data []byte
		if data, err = h.pages.File(r.Context(), parts[1], parts[3], false); err == nil {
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
		return sharepage.ErrInvalid
	}
	return nil
}

func tooLarge(err error) error {
	var most *http.MaxBytesError
	if errors.As(err, &most) {
		return colabstore.ErrCapacity
	}
	return errors.Join(sharepage.ErrInvalid, err)
}

// validPersonName admits what a person or an agent is called, on one line.
func validPersonName(name string) bool {
	return utf8.ValidString(name) && name != "" && strings.TrimSpace(name) == name && utf8.RuneCountInString(name) <= nameLength && !strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) })
}

func readAddresses(page string, given []givenAddress) (hashes [][32]byte, list []colabpage.Address, err error) {
	now := uint64(time.Now().UnixMilli())
	for _, g := range given {
		hash, ok := colabmodel.Binary(g.Hash, 32)
		if !ok || len(hash) != 32 || !colabmodel.ValidGeneratedID(g.ID) || g.Kind != colabpage.BrowserAddress && g.Kind != colabpage.MCPAddress || g.Name != "" && (g.Kind == colabpage.BrowserAddress || !validPersonName(g.Name)) {
			return nil, nil, sharepage.ErrInvalid
		}
		hashes = append(hashes, [32]byte(hash))
		list = append(list, colabpage.Address{ID: g.ID, Page: page, Edit: g.Edit, Kind: g.Kind, Name: g.Name, Made: now})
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
		return errors.Join(sharepage.ErrInvalid, err)
	}
	given, files, err := readPublication(form)
	if err != nil {
		return err
	}
	hashes, addresses, err := readAddresses(id, given.Addresses)
	if err != nil || len(addresses) == 0 {
		return errors.Join(sharepage.ErrInvalid, err)
	}
	return h.pages.Publish(r.Context(), sharepage.Publication{Page: id, Title: given.Title, Icon: given.Icon, Blocks: given.Blocks, Files: files, Hashes: hashes, Addresses: addresses}, time.Now())
}

func readPublication(form *multipart.Reader) (given givenPage, files []sharepage.File, err error) {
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
				return given, nil, sharepage.ErrInvalid
			}
			if err = decodeOwner(http.MaxBytesReader(nil, part, pageBytes), &given); err != nil {
				return given, nil, err
			}
			if given.Blocks == nil {
				return given, nil, sharepage.ErrInvalid
			}
			continue
		}
		if !colabmodel.ValidGeneratedID(name) || part.FileName() == "" || len(files) == colabmodel.DocumentAttachments {
			return given, nil, sharepage.ErrInvalid
		}
		data, err := io.ReadAll(io.LimitReader(part, colabmodel.AttachmentPlaintextBytes+1))
		if err != nil {
			return given, nil, tooLarge(err)
		}
		if len(data) > colabmodel.AttachmentPlaintextBytes {
			return given, nil, colabstore.ErrCapacity
		}
		files = append(files, sharepage.File{ID: name, Name: part.FileName(), Data: data})
	}
	if given.Blocks == nil {
		return given, nil, sharepage.ErrInvalid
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
	return h.pages.AddAddress(r.Context(), hashes[0], list[0])
}

func (h *ShareService) sharedPages(ctx context.Context) (any, error) {
	list, err := h.pages.List(ctx)
	if err != nil {
		return nil, err
	}
	pages := []object{}
	for _, p := range list {
		open := []object{}
		for _, a := range p.Open {
			open = append(open, object{"id": a.ID, "edit": a.Edit, "kind": a.Kind, "name": a.Name, "made": a.Made})
		}
		pages = append(pages, object{"page": p.ID, "title": p.Title, "addresses": open})
	}
	return object{"version": 1, "pages": pages}, nil
}

func (h *ShareService) sharedPage(ctx context.Context, id string) (any, error) {
	p, err := h.pages.Page(ctx, id)
	if err != nil {
		return nil, err
	}
	state, _ := p.View()
	listed, err := sharepage.FilesOf(p)
	if err != nil {
		return nil, err
	}
	files := []object{}
	for _, d := range listed {
		if !colabschema.GuestFile(state.Blocks, d.AttachmentID) {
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
	threads, err := p.Threads(ctx)
	if err != nil {
		return nil, err
	}
	return object{"meta": meta, "blocks": state.Blocks, "threads": colabpage.GuestThreads(threads), "replies": []object{}, "files": files}, nil
}
