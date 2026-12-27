package sharepage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pagefile"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageops"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// FilesBytes is what the files of a page may take. All must find room on one
// page at home, also beside the step that a way home left when it was cut off.
const FilesBytes = pagefile.PageBytes - 9<<20

// File is a file with its content. Blocks name it by its ID.
type File struct {
	ID, Name string
	Data     []byte
}

// space stands where a file names the space of its page: a share service has none.
const space = "sharedpagesharedpagesharedpagesh"

// sealer has the keys of a page's files, which come from the page's own key.
func sealer(p colabpage.Handle, page string) pagefile.Sealer {
	key := func(use string) [32]byte { return [32]byte(p.Hash([]byte("tmt-colab-share-file-v1:" + use))) }
	return pagefile.Sealer{
		Context: colabmodel.ObjectContext{
			Space: space, Page: page, Epoch: "1", Kind: "asset", Namespace: "content",
			AuthorDevice: pageowner.NamedID(p.Hash([]byte("tmt-colab-share-file-v1:writer"))), MembershipRevision: "1", StreamSeq: "0",
		},
		Secret: key("secret"), SigningSeed: key("signature"), SourceDigest: sha256.Sum256(nil),
	}
}

// sealAll stores the files of a page that is not there yet, and returns what the
// page says of them, and what is stored, also when it fails.
func (s *Service) sealAll(p *colabpage.Page, files []File) (list []any, stored []string, err error) {
	w := sealer(p, p.ID)
	for _, f := range files {
		d, sealed, err := w.Seal(f.ID, f.Name, f.Data)
		if err != nil {
			return nil, stored, errors.Join(ErrInvalid, err)
		}
		stored = append(stored, d.ObjectID)
		if err = s.Files.Put(d.ObjectID, sealed); err != nil {
			return nil, stored, err
		}
		entry, err := pageowner.FileEntry(d)
		if err != nil {
			return nil, stored, err
		}
		list = append(list, entry)
	}
	return list, stored, nil
}

// FilesOf lists the files of a page, also those that no block shows.
func FilesOf(p *pageowner.Page) ([]colabmodel.AttachmentDescriptor, error) {
	state, _ := p.View()
	entries, _ := state.Meta["attachments"].([]any)
	var list []colabmodel.AttachmentDescriptor
	for _, entry := range entries {
		raw, err := json.Marshal(entry)
		if err != nil {
			return nil, err
		}
		d, err := colabmodel.ParseAttachmentDescriptor(raw)
		if err != nil {
			return nil, err
		}
		list = append(list, d)
	}
	return list, nil
}

func (s *Service) open(p *pageowner.Page, d colabmodel.AttachmentDescriptor) ([]byte, error) {
	sealed, err := s.Files.Get(d.ObjectID)
	if err != nil {
		return nil, err
	}
	w := sealer(p.Handle(), d.Page)
	defer clear(w.Secret[:])
	return d.Open(sealed, w.Context, w.Secret, colabmodel.SigningPublicKey(w.SigningSeed))
}

// File opens a file of a page. shown leaves out those that no block shows, which
// nobody but whoever shares may read.
func (s *Service) File(ctx context.Context, page, id string, shown bool) ([]byte, error) {
	p, err := s.Page(ctx, page)
	if err != nil {
		return nil, err
	}
	state, _ := p.View()
	if shown && !colabschema.GuestFile(state.Blocks, id) {
		return nil, ErrNoFile
	}
	list, err := FilesOf(p)
	if err != nil {
		return nil, err
	}
	for _, d := range list {
		if d.AttachmentID == id {
			return s.open(p, d)
		}
	}
	return nil, ErrNoFile
}

// AddFile puts a file on the page of an address. The same file again is no
// error: its sender may have missed the answer.
func (s *Service) AddFile(ctx context.Context, address string, f File, now time.Time) error {
	s.writer.Lock()
	defer s.writer.Unlock()
	a, err := s.StillOpen(ctx, address) // it may have ended while the file came
	if err != nil {
		return err
	}
	if !a.Edit {
		return pageops.ErrViewOnly
	}
	p, err := s.Page(ctx, a.Page)
	if err != nil {
		return err
	}
	list, err := FilesOf(p)
	if err != nil {
		return err
	}
	for _, d := range list {
		if d.AttachmentID == f.ID {
			had, err := s.open(p, d)
			if err == nil && (d.Filename != f.Name || !bytes.Equal(had, f.Data)) {
				err = ErrTaken
			}
			return err
		}
	}
	if room, err := pagefile.Room(list, FilesBytes, uint64(len(f.Data))); err != nil {
		return err
	} else if !room {
		return ErrFiles
	}
	d, sealed, err := sealer(p.Handle(), a.Page).Seal(f.ID, f.Name, f.Data)
	if err != nil {
		return errors.Join(ErrInvalid, err)
	}
	if err = s.Files.Put(d.ObjectID, sealed); err != nil {
		return errors.Join(err, s.Files.Delete(d.ObjectID))
	}
	err = p.ListFile(ctx, a.ID, d, now)
	if errors.Is(err, colabpage.ErrDenied) { // for certain not listed
		return errors.Join(pageops.ErrEnded, s.Files.Delete(d.ObjectID))
	}
	if errors.Is(err, colabpage.ErrFrozen) {
		return errors.Join(err, s.Files.Delete(d.ObjectID))
	}
	return err // if the list has it after all, it needs the bytes; a start removes them otherwise
}

// Objects names the files that some page lists.
func (s *Service) Objects(ctx context.Context) (map[string]bool, error) {
	ids, err := s.store.Pages(ctx)
	if err != nil {
		return nil, err
	}
	used := map[string]bool{}
	for _, id := range ids {
		p, err := s.Page(ctx, id)
		if err != nil {
			return nil, err
		}
		list, err := FilesOf(p)
		if err != nil {
			return nil, err
		}
		for _, d := range list {
			used[d.ObjectID] = true
		}
	}
	return used, nil
}

// Stage seals one upload before the owner sends the page and the file names.
// The caller commits the returned descriptor and sealed bytes together.
func Stage(p *colabpage.Page, id string, plain []byte) (colabmodel.AttachmentDescriptor, []byte, error) {
	return sealer(p, p.ID).Seal(id, "upload", plain)
}

// OpenPiece checks a sealed piece against the page that admits it.
func OpenPiece(p *colabpage.Page, d colabmodel.AttachmentDescriptor, raw []byte) ([]byte, error) {
	w := sealer(p, p.ID)
	defer clear(w.Secret[:])
	return d.Open(raw, w.Context, w.Secret, colabmodel.SigningPublicKey(w.SigningSeed))
}

// PublishStaged uses descriptors from the object's verified uploads. The
// caller holds the object's transaction throughout and checks retries against
// the original request, even if the page has been edited since.
func (s *Service) PublishStaged(ctx context.Context, fresh *colabpage.Page, p Publication, files []colabmodel.AttachmentDescriptor, now time.Time) error {
	if p.Page != fresh.ID || len(files) > colabmodel.DocumentAttachments || len(p.Files) != 0 {
		return ErrInvalid
	}
	ids := make([]string, len(files))
	entries := make([]any, len(files))
	for i, d := range files {
		if d.Page != p.Page || d.Validate() != nil {
			return ErrInvalid
		}
		ids[i] = d.AttachmentID
		entry, err := pageowner.FileEntry(d)
		if err != nil {
			return err
		}
		entries[i] = entry
	}
	state, err := p.content(ids)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		state.Meta["attachments"] = entries
	}
	return s.Pages.Publish(ctx, fresh, state, p.Hashes, p.Addresses, p.Receipt, now)
}
