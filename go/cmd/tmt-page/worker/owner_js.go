package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strconv"
	"strings"
	"syscall/js"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pagefile"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/sharepage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/objectstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

func bytesOf(v js.Value) []byte {
	b := make([]byte, v.Length())
	js.CopyBytesToGo(b, v)
	return b
}

func array(b []byte) js.Value {
	a := js.Global().Get("Uint8Array").New(len(b))
	js.CopyBytesToJS(a, b)
	return a
}

// One synchronous call handles at most one piece. The bridge supplies
// the seed from this object's private publication row.
func (t *turn) piece(op string) error {
	p, err := t.store.Staged([32]byte(bytesOf(t.in.Get("seed"))))
	if err != nil {
		return err
	}
	v := t.in.Get("data")
	if v.Length() > (512<<10)+2048 {
		return sharepage.ErrInvalid
	}
	raw := bytesOf(v)
	defer clear(raw)
	var data []byte
	if op == "seal" {
		if len(raw) > 512<<10 {
			return sharepage.ErrInvalid
		}
		var d colabmodel.AttachmentDescriptor
		d, data, err = sharepage.Stage(p, t.text("file"), raw)
		t.out["descriptor"] = encode(d)
	} else {
		var d colabmodel.AttachmentDescriptor
		if json.Unmarshal([]byte(t.text("descriptor")), &d) != nil || d.AttachmentID != t.text("file") {
			return sharepage.ErrInvalid
		}
		data, err = sharepage.OpenPiece(p, d, raw)
	}
	if err != nil {
		return err
	}
	t.out["data"] = array(data)
	clear(data)
	return nil
}

func (t *turn) decode(dst any) error {
	d := json.NewDecoder(strings.NewReader(t.text("body")))
	d.DisallowUnknownFields()
	d.UseNumber()
	if d.Decode(dst) != nil {
		return sharepage.ErrInvalid
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return sharepage.ErrInvalid
	}
	return nil
}

func (t *turn) owner(op string) error {
	switch op {
	case "upgrade":
		return t.store.Upgrade(t)
	case "expire":
		more, err := t.store.Clean(t, uint64(time.Now().UnixMilli()))
		t.out["more"] = more
		return err
	case "room", "stage":
		var sizes []uint64
		if json.Unmarshal([]byte(t.text("sizes")), &sizes) != nil {
			return sharepage.ErrInvalid
		}
		limit := uint64(pagefile.PageBytes)
		if t.in.Get("guest").Bool() {
			limit = sharepage.FilesBytes
		}
		if op == "room" {
			// No other transfer can start on this page until this one ends.
			// Search the native store's rounded accounting for the last byte.
			n := sort.Search(colabmodel.AttachmentPlaintextBytes, func(i int) bool {
				fits, err := pagefile.Room(nil, limit, append(sizes, uint64(i+1))...)
				return err != nil || !fits
			})
			t.out["bytes"] = n
			return nil
		}
		if fits, err := pagefile.Room(nil, limit, sizes...); err != nil || !fits {
			return sharepage.ErrFiles
		}
	case "publish":
		return t.publish()
	case "add":
		var g sharepage.GivenAddress
		if err := t.decode(&g); err != nil {
			return err
		}
		hashes, list, err := sharepage.ReadGrants(t.id, []sharepage.GivenAddress{g})
		if err != nil {
			return err
		}
		return t.service.AddAddress(t, hashes[0], list[0])
	case "end":
		return t.service.End(t, t.text("address"), t.id, time.Now(), func(ids []string) { t.out["ended"] = encode(ids) })
	case "state":
		at, err := t.service.Standing(t, t.id)
		if err != nil {
			return err
		}
		t.answer(object{"state": at.State, "receipt": at.Receipt, "revision": at.Revision})
	case "begin":
		var given struct{ Receipt string }
		if err := t.decode(&given); err != nil {
			return err
		}
		at, err := t.service.Stage(t, t.id, given.Receipt)
		if err != nil {
			return err
		}
		t.answer(object{"state": at.State, "receipt": at.Receipt, "revision": at.Revision})
	case "freeze":
		revision, err := t.service.Freeze(t, t.id)
		if err != nil {
			return err
		}
		t.answer(object{"revision": revision})
	case "remove":
		return t.service.Remove(t, t.id)
	case "retire":
		return t.service.Retire(t, t.id)
	case "list":
		list, err := t.service.List(t)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return sharepage.ErrUnknown
		}
		open := []object{}
		for _, a := range list[0].Open {
			open = append(open, object{"id": a.ID, "name": a.Name, "kind": a.Kind, "edit": a.Edit, "made": a.Made})
		}
		t.answer(object{"page": t.id, "title": list[0].Title, "addresses": open})
	case "read":
		return t.read()
	case "file":
		return t.file(false)
	default:
		return sharepage.ErrInvalid
	}
	return nil
}

func (t *turn) file(shown bool) error {
	p, err := t.service.Page(t, t.id)
	if err != nil {
		return err
	}
	state, revision := p.View()
	id := t.text("file")
	if shown && !colabschema.GuestFile(state.Blocks, id) {
		return sharepage.ErrNoFile
	}
	list, err := sharepage.FilesOf(p)
	if err != nil {
		return err
	}
	for _, d := range list {
		if d.AttachmentID == id {
			t.out["object"] = d.ObjectID
			t.out["revision"] = int(revision)
			t.out["status"] = 200
			return nil
		}
	}
	return sharepage.ErrNoFile
}

func (t *turn) publish() error {
	var given struct {
		Title     string
		Icon      any
		SharedBy  string
		Blocks    json.RawMessage
		Addresses []sharepage.GivenAddress
		Files     []struct {
			ID, Name, SHA256 string
			Bytes            int
		}
	}
	if err := t.decode(&given); err != nil {
		return err
	}
	// Reject the content envelope before constructing the page's block map.
	meta := object{"title": given.Title, "pageType": "blocks"}
	if given.Icon != nil {
		meta["icon"] = given.Icon
	}
	n, err := sharepage.HostedBytes(meta, nil, len(given.Files))
	if err != nil || len(given.Blocks) == 0 || given.SharedBy != "" && !sharepage.ValidPersonName(given.SharedBy) {
		return sharepage.ErrInvalid
	}
	t.out["sharedBy"] = given.SharedBy
	if n-sharepage.HostedBraces(0)+len(given.Blocks) > sharepage.HostedLimit {
		return objectstore.ErrCapacity
	}
	hashes, list, err := sharepage.ReadGrants(t.id, given.Addresses)
	if err != nil || len(list) > objectstore.AddressLimit {
		return sharepage.ErrInvalid
	}
	var staged map[string]struct {
		Descriptor colabmodel.AttachmentDescriptor
		SHA256     string
	}
	if json.Unmarshal([]byte(t.text("staged")), &staged) != nil {
		return sharepage.ErrInvalid
	}
	files := []colabmodel.AttachmentDescriptor{}
	for _, f := range given.Files {
		found, ok := staged[f.ID]
		d := found.Descriptor
		if !ok || f.ID != d.AttachmentID || found.SHA256 != f.SHA256 || d.PlaintextBytes != strconv.Itoa(f.Bytes) {
			t.out = fail(409, "SHARE_INCOMPLETE")
			return nil
		}
		d.Filename = f.Name
		files = append(files, d)
		delete(staged, f.ID)
	}
	if len(staged) != 0 {
		return sharepage.ErrInvalid
	}
	fresh, err := t.store.Staged([32]byte(bytesOf(t.in.Get("seed"))))
	if err != nil {
		return err
	}
	var blocks object
	decoder := json.NewDecoder(bytes.NewReader(given.Blocks))
	decoder.UseNumber()
	if decoder.Decode(&blocks) != nil || blocks == nil {
		return sharepage.ErrInvalid
	}
	if n, err = sharepage.HostedBytes(meta, blocks, len(files)); err != nil || n > sharepage.HostedLimit {
		return objectstore.ErrCapacity
	}
	p := sharepage.Publication{Page: t.id, Title: given.Title, Icon: given.Icon, Blocks: blocks, Addresses: list, Hashes: hashes, Receipt: t.text("hash")}
	return t.service.PublishStaged(t, fresh, p, files, time.Now())
}

func (t *turn) read() error {
	p, err := t.service.Page(t, t.id)
	if err != nil {
		return err
	}
	state, revision := p.View()
	list, err := sharepage.FilesOf(p)
	if err != nil {
		return err
	}
	files := []object{}
	for _, d := range list {
		if colabschema.GuestFile(state.Blocks, d.AttachmentID) {
			size, err := strconv.Atoi(d.PlaintextBytes)
			if err != nil {
				return err
			}
			files = append(files, object{"id": d.AttachmentID, "name": d.Filename, "bytes": size, "sha256": t.bridge.Call("digest", d.AttachmentID).String()})
		}
	}
	meta := object{"title": state.Meta["title"]}
	if icon := state.Meta["icon"]; icon != nil {
		meta["icon"] = icon
	}
	t.answer(object{"meta": meta, "blocks": state.Blocks, "files": files, "replies": []object{}, "revision": revision})
	threads, err := p.Threads(t)
	if err != nil {
		return err
	}
	t.out["threads"] = encode(colabpage.GuestThreads(threads))
	return nil
}
