package main

import (
	json "encoding/json/v2"
	"errors"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageops"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/sharepage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/objectstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

func (t *turn) guest(op string) error {
	a := t.address
	switch op {
	case "check":
		right := "view"
		if a.Edit {
			right = "edit"
		}
		t.answer(object{"right": right, "stream": true, "name": a.Name})
		return nil
	case "row":
		return t.row()
	case "download":
		return t.file(true)
	}
	var f sharepage.GuestFrame
	if op == "socket" {
		// The grant is the author on every device, by the name that came with it.
		if json.Unmarshal([]byte(t.text("body")), &f, json.RejectUnknownMembers(true)) != nil || f.Name != "" {
			return sharepage.ErrInvalid
		}
		if f.Type != "page-join" { // that one names its writer itself
			t.store.Only(t.text("writer"))
		}
	}
	p, err := t.service.Page(t, t.id)
	if err != nil {
		return err
	}
	// Use the same projection a connected guest gets, including the
	// moment a block first shows an uploaded file.
	watch, _ := p.WatchGuest(a.ID)
	defer p.Leave(watch)
	switch op {
	case "upload":
		if !a.Edit {
			return pageops.ErrViewOnly
		}
		var d colabmodel.AttachmentDescriptor
		if json.Unmarshal([]byte(t.text("descriptor")), &d) != nil || d.Validate() != nil || d.Page != t.id || d.AttachmentID != t.text("file") {
			return sharepage.ErrInvalid
		}
		if err = p.ListFile(t, a.ID, d, time.Now()); err != nil {
			return err
		}
		size, _ := strconv.Atoi(d.PlaintextBytes)
		t.answer(object{"id": d.AttachmentID, "name": d.Filename, "bytes": size})
	case "socket":
		if err = t.frame(p, f); err != nil {
			return err
		}
	}
	select {
	case change := <-watch.Out:
		t.out["change"] = encode(change)
		if change.Blocks { // every tab gets the comments of what the page shows now
			t.out["commented"] = true
		}
	default:
	}
	if t.out["commented"] == true || t.out["joined"] != nil {
		threads, err := p.GuestThreads(t)
		if err != nil {
			return err
		}
		t.out["threads"] = encode(threads)
	}
	return nil
}

// row is what the list of all pages shows of this one. It leaves the text unread.
func (t *turn) row() error {
	raw, err := t.store.Meta(t)
	if err != nil {
		return err
	}
	var meta struct {
		Title string `json:"title"`
		Icon  any    `json:"icon,omitzero"`
	}
	if err = json.Unmarshal(raw, &meta); err != nil {
		return err
	}
	row := object{"id": t.id, "title": meta.Title, "state": t.state, "at": t.address.Made}
	if meta.Icon != nil {
		row["icon"] = meta.Icon
	}
	if by := t.text("sharedBy"); by != "" {
		row["sharedBy"] = by
	}
	t.answer(row)
	return nil
}

func (t *turn) frame(p *pageowner.Page, f sharepage.GuestFrame) error {
	a := t.address
	if !a.Edit && f.Type != "page-join" {
		return pageops.ErrViewOnly
	}
	now := time.Now()
	identity := ""
	if a.Edit {
		identity = pageowner.WriterOf(p.Handle(), a.ID, a.ID)
	}
	switch f.Type {
	case "page-join":
		var j pageowner.Joined
		if a.Edit {
			if !colabmodel.ValidGeneratedID(f.Writer) {
				return sharepage.ErrInvalid
			}
			_, joined, err := p.JoinGuest(t, a.ID, a.ID, identity, "", f.Writer, f.Fresh, uint64(now.UnixMilli()))
			if err != nil {
				return err
			}
			j = joined
		} else {
			if f.Writer != "" {
				return sharepage.ErrInvalid
			}
			_, j = p.WatchGuest(a.ID)
		}
		t.out["writer"] = f.Writer
		t.out["identity"] = identity
		t.out["joined"] = encode(sharepage.PageJoined{Stored: true, Revision: j.Revision, Last: j.Last, Known: j.Known, Page: j.Page})
	case "page-change":
		c, err := sharepage.PageChange(f.Change)
		if err != nil {
			return err
		}
		sub, j, err := p.JoinGuest(t, a.ID, a.ID, identity, "", t.text("writer"), false, uint64(now.UnixMilli()))
		if err != nil {
			return err
		}
		if !j.Known {
			return sharepage.ErrInvalid
		}
		result, err := p.Change(t, sub, c, t.service.Attribution(now))
		if err == nil {
			if result.Revision <= j.Revision {
				t.out["repeat"] = encode(result)
			}
			return nil
		}
		refusal := object{"number": strconv.FormatUint(c.Number, 10), "code": "COLAB_INVALID"}
		var r *colabschema.BlockRefused
		switch {
		case errors.As(err, &r):
			refusal["code"], refusal["message"] = r.Code, r.Error()
		case errors.Is(err, objectstore.ErrCapacity):
			refusal["code"] = "COLAB_CAPACITY"
		case errors.Is(err, colabschema.ErrInvalid), errors.Is(err, colabschema.ErrDelta), errors.Is(err, colabschema.ErrAttachment), errors.Is(err, pageowner.ErrOther):
		default:
			return err
		}
		t.out["refused"] = encode(refusal)
	case "comment":
		if !colabmodel.ValidGeneratedID(f.Operation) {
			return sharepage.ErrInvalid
		}
		answer := object{"operation": f.Operation}
		err := t.service.Comment(t, t.id, pageowner.Commenter{Address: a.ID, Person: a.ID, Name: a.Name}, f.Operation, f.Comment, now)
		switch {
		case err == nil:
		case errors.Is(err, colabpage.ErrFull):
			answer["code"] = "COLAB_CAPACITY"
		case errors.Is(err, colabmodel.ErrInvalid), errors.Is(err, colabpage.ErrNoThread), errors.Is(err, colabpage.ErrStale):
			answer["code"] = "COLAB_INVALID"
		default:
			return err
		}
		t.out["comment"] = encode(answer)
	default:
		return sharepage.ErrInvalid
	}
	return nil
}
