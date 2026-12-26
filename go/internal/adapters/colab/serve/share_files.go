package serve

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageops"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// A visitor adds a file: the bytes come first and are on the disk and in the
// page's list when the answer goes out, then the visitor's tab writes the block
// that shows it. Until then nobody can read it.

var errFilesFull = errors.New("the page has as many files as it can hold")

// uploads is how many files come in at once. More are refused, not kept waiting.
const uploads = 16

// sharedFiles is what the files of a page may take. All must find room on one
// page at home, also beside the step that a way home left when it was cut off.
const sharedFiles = objectchannel.PageBytes - 9<<20

// uploadWithin bounds one upload.
const uploadWithin = 2 * time.Minute

func (h *ShareService) takeFile(w http.ResponseWriter, r *http.Request, page string, release func()) {
	a, err := h.address(r.Context(), page, bearer(r), pagestore.BrowserAddress)
	if err == nil && !a.Edit {
		err = pageops.ErrViewOnly
	}
	release() // a slow upload keeps no place that another request needs
	if err != nil {
		h.failed(w, err)
		return
	}
	select {
	case h.uploads <- struct{}{}:
		defer func() { <-h.uploads }()
	default:
		h.refuse(w, http.StatusServiceUnavailable, "UNAVAILABLE")
		return
	}
	limits := http.NewResponseController(w)
	_ = limits.SetReadDeadline(time.Now().Add(uploadWithin))
	_ = limits.SetWriteDeadline(time.Now().Add(uploadWithin + writeWithin))
	r.Body = http.MaxBytesReader(w, r.Body, colabmodel.AttachmentPlaintextBytes+64<<10)
	f, err := readUpload(r)
	if err == nil {
		err = h.change(func() error { return h.addFile(context.WithoutCancel(r.Context()), a, f) })
	}
	if err == nil {
		err = h.through(w, r, a.ID, func() { respond(w, http.StatusOK, object{"id": f.id, "name": f.name, "bytes": len(f.data)}) })
	}
	if err != nil {
		h.failed(w, err)
	}
}

// readUpload reads a form with one file, whose field name is its ID.
func readUpload(r *http.Request) (f newFile, err error) {
	form, err := r.MultipartReader()
	if err != nil {
		return f, errors.Join(errShareInvalid, err)
	}
	part, err := form.NextPart()
	if err != nil {
		return f, tooLarge(err)
	}
	f = newFile{id: part.FormName(), name: part.FileName()}
	if !colabmodel.ValidGeneratedID(f.id) || !colabmodel.ValidAttachmentLabels(f.name, "application/octet-stream") {
		return f, errShareInvalid
	}
	if f.data, err = io.ReadAll(io.LimitReader(part, colabmodel.AttachmentPlaintextBytes+1)); err != nil {
		return f, tooLarge(err)
	}
	if len(f.data) > colabmodel.AttachmentPlaintextBytes {
		return f, colabstore.ErrCapacity
	}
	if _, err = form.NextPart(); !errors.Is(err, io.EOF) || len(f.data) == 0 {
		return f, errShareInvalid
	}
	return f, nil
}

// addFile puts a file on the page of an address. The same file again is no
// error: its sender may have missed the answer.
func (h *ShareService) addFile(ctx context.Context, a pagestore.Address, f newFile) error {
	h.writer.Lock()
	defer h.writer.Unlock()
	defer h.pause(a.Page)()
	// The address may have ended while the file came.
	if now, err := h.stillOpen(ctx, a.ID); err != nil {
		return err
	} else if !now.Edit {
		return pageops.ErrViewOnly
	}
	v, err := h.owner.ReadToWrite(ctx, a.Page)
	if err != nil {
		return err
	}
	var listed []colabmodel.AttachmentDescriptor
	for _, c := range v.AttachmentCandidates() {
		if c.Source != "document" {
			continue
		}
		if listed = append(listed, c.Descriptor); c.Descriptor.AttachmentID == f.id {
			had, err := h.shareFile(v, f.id)
			if err == nil && (c.Descriptor.Filename != f.name || !bytes.Equal(had, f.data)) {
				err = errShareExists
			}
			return err
		}
	}
	if room, err := objectchannel.Room(listed, sharedFiles, uint64(len(f.data))); err != nil {
		return err
	} else if !room {
		return errFilesFull
	}
	if _, err = h.owner.CombineGuests(ctx, v, h.local); err != nil {
		return err
	}
	var stored string
	err = objectchannel.List(ctx, heldPage{nativePage{h.Server}}, a.Page, []objectchannel.File{{ID: f.id, Name: f.name, Data: f.data}}, func(u objectchannel.Upload, sealed []byte) error {
		stored = u.Object()
		return h.files.Put(stored, sealed)
	})
	if errors.Is(err, objectchannel.ErrUsed) {
		return errShareExists // a kill came between its record and the list
	}
	if err == nil {
		// The tabs that are open can show the file from now on.
		_, err = h.owner.Read(ctx, a.Page)
		return err
	}
	if stored == "" {
		return err
	}
	// Whether the list has it is not known if the answer to the write was lost.
	if v, e := h.owner.Read(ctx, a.Page); e == nil && !slices.Contains(pageObjects(v), stored) {
		err = errors.Join(err, h.files.Delete(stored))
	}
	return err
}
