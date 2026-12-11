//go:build darwin || linux

package api

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	opsNotesRead         = "notes.read"
	opsNotebookReadLimit = 1 << 20
)

type opsNotebook struct {
	IdentityID core.IdentityID `json:"identityId"`
	Name       core.Name       `json:"name"`
	Content    string          `json:"content"`
}

func (s *requestSession) respondOpsNotes(ctx context.Context, request Request) (any, *Fault) {
	var input struct {
		IdentityID core.IdentityID `json:"identityId"`
	}
	if !decodeObject(request.Input, &input) || !validOpsReferenceID(string(input.IdentityID)) {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		if fault.Code == "API_UNAVAILABLE" {
			fault = opsNotebookFault("NOTEBOOK_UNAVAILABLE")
		}
		return nil, fault
	}
	var identity *core.Identity
	err := s.store.Read(ctx, func(tx ports.StoreTx) error {
		var lookupErr error
		identity, lookupErr = tx.Identities().FindByID(input.IdentityID)
		return lookupErr
	})
	switch {
	case err != nil:
		return nil, opsNotebookFault("NOTEBOOK_UNAVAILABLE")
	case identity == nil:
		return nil, opsNotebookFault("NOTEBOOK_IDENTITY_NOT_FOUND")
	case identity.Lifetime != core.LifetimeSaved:
		return nil, opsNotebookFault("NOTEBOOK_SAVED_IDENTITY_REQUIRED")
	case !core.IsCanonicalIdentityID(string(identity.ID)):
		return nil, opsNotebookFault("NOTEBOOK_INVALID_IDENTITY")
	}
	text, fault := readOpsNotebook(s.root.Dir, identity.ID)
	if fault != nil {
		return nil, fault
	}
	return opsNotebook{IdentityID: identity.ID, Name: identity.Name, Content: text}, nil
}

func opsNotebookFault(code string) *Fault {
	return &Fault{Code: code, Message: "Saved-identity notes could not be read."}
}

func readOpsNotebook(root string, id core.IdentityID) (string, *Fault) {
	file, err := OpenNotebook(root, id)
	if errors.Is(err, os.ErrNotExist) {
		return "", opsNotebookFault("NOTEBOOK_NOT_FOUND")
	}
	if err != nil {
		return "", opsNotebookFault("NOTEBOOK_UNAVAILABLE")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", opsNotebookFault("NOTEBOOK_UNAVAILABLE")
	}
	bytes, err := io.ReadAll(io.LimitReader(file, opsNotebookReadLimit+1))
	switch {
	case err != nil:
		return "", opsNotebookFault("NOTEBOOK_UNAVAILABLE")
	case len(bytes) > opsNotebookReadLimit:
		return "", opsNotebookFault("NOTEBOOK_TOO_LARGE")
	case !utf8.Valid(bytes):
		return "", opsNotebookFault("NOTEBOOK_INVALID_TEXT")
	default:
		return string(bytes), nil
	}
}

// OpenNotebook is native notes::open_existing: one no-follow open per path
// component, starting at the selected root, so no component can initialize a
// notebook. The Ops notes read and the CLI's driver handoff share it.
func OpenNotebook(root string, id core.IdentityID) (*os.File, error) {
	root = filepath.Clean(root)
	if !filepath.IsAbs(root) || !core.IsCanonicalIdentityID(string(id)) {
		return nil, os.ErrInvalid
	}
	parent := filepath.Dir(root)
	open, err := os.Open(parent)
	if err != nil {
		return nil, err
	}
	parts := []string{"notes", string(id), "notes.md"}
	if parent != root {
		parts = append([]string{filepath.Base(root)}, parts...)
	}
	for _, part := range parts {
		next, err := sys.OpenEntryNoFollow(open, part, os.O_RDONLY, 0)
		_ = open.Close()
		if err != nil {
			return nil, err
		}
		open = next
	}
	return open, nil
}
