package serve

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageops"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/sharepage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// A visitor adds a file: the bytes come first and are on the disk and in the
// page's list when the answer goes out, then the visitor's tab writes the block
// that shows it. Until then nobody can read it.

// uploads is how many files come in at once. More are refused, not kept waiting.
const uploads = 16

// uploadWithin bounds one upload.
const uploadWithin = 2 * time.Minute

func (h *ShareService) takeFile(w http.ResponseWriter, r *http.Request, page string, release func()) {
	a, err := h.pages.Address(r.Context(), page, bearer(r), colabpage.BrowserAddress)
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
		err = h.change(func() error { return h.pages.AddFile(context.WithoutCancel(r.Context()), a.ID, f, time.Now()) })
	}
	if err == nil {
		err = h.through(w, r, a.ID, func() { respond(w, http.StatusOK, object{"id": f.ID, "name": f.Name, "bytes": len(f.Data)}) })
	}
	if err != nil {
		h.failed(w, err)
	}
}

// readUpload reads a form with one file, whose field name is its ID.
func readUpload(r *http.Request) (f sharepage.File, err error) {
	form, err := r.MultipartReader()
	if err != nil {
		return f, errors.Join(sharepage.ErrInvalid, err)
	}
	part, err := form.NextPart()
	if err != nil {
		return f, tooLarge(err)
	}
	f = sharepage.File{ID: part.FormName(), Name: part.FileName()}
	if !colabmodel.ValidGeneratedID(f.ID) || !colabmodel.ValidAttachmentLabels(f.Name, "application/octet-stream") {
		return f, sharepage.ErrInvalid
	}
	if f.Data, err = io.ReadAll(io.LimitReader(part, colabmodel.AttachmentPlaintextBytes+1)); err != nil {
		return f, tooLarge(err)
	}
	if len(f.Data) > colabmodel.AttachmentPlaintextBytes {
		return f, colabstore.ErrCapacity
	}
	if _, err = form.NextPart(); !errors.Is(err, io.EOF) || len(f.Data) == 0 {
		return f, sharepage.ErrInvalid
	}
	return f, nil
}
