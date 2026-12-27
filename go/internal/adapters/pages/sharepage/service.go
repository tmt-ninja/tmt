// Package sharepage is what a share service does with its pages, wherever it
// runs: publish them, let addresses in, keep files, and take a page away. It
// knows no store, file system or network. See share-service-v1.md.
package sharepage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pageops"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
)

var (
	ErrInvalid = errors.New("the request does not fit")
	ErrUnknown = errors.New("no such page")
	ErrOpen    = errors.New("people may still change the page")
	ErrNoFile  = errors.New("no such file")
	ErrTaken   = errors.New("another file has this ID")
	ErrFiles   = errors.New("the page has as many files as it can hold")
)

// Store keeps the pages with their addresses and comments.
type Store interface {
	pageowner.SharedStore
	// MakeAddresses stores more addresses of pages, all or none. The same ones
	// again change nothing. ErrAddressTaken reports an ID or secret in use.
	MakeAddresses(ctx context.Context, hashes [][32]byte, list []pagerecord.Address) error
	// EndAddresses ends an address, every one of a page, or with both an address
	// if it is one of this page. It returns those.
	EndAddresses(ctx context.Context, id, page string, now uint64) ([]string, error)
	// FindAddress and OpenAddress return an open address, or ErrDenied.
	FindAddress(ctx context.Context, page string, hash [32]byte, kind string) (pagerecord.Address, error)
	OpenAddress(ctx context.Context, id string) (pagerecord.Address, error)
	// Addresses lists all, the ended ones too.
	Addresses(ctx context.Context) ([]pagerecord.Address, error)
}

// Files keeps the sealed bytes of files. What Put stored stays when it returns.
// Deleting what is not there is no error.
type Files interface {
	Put(id string, sealed []byte) error
	Get(id string) ([]byte, error)
	Delete(id string) error
}

// Host is the program around the service.
type Host interface {
	// Commented hears of each page that got a comment, or had one changed.
	Commented(page string)
	// DiskRefuses tells a full or read-only disk from other failures.
	DiskRefuses(error) bool
	Report(error)
}

// Service has the pages.
type Service struct {
	Files Files // nil when the store takes its own files with the page
	Pages *pageowner.Set
	host  Host
	store Store
	// writer is held by what changes which pages, addresses or files there are.
	writer sync.Mutex
	turns  sync.Map // one MCP writer's edits at a time, by address
}

func New(store Store, files Files, host Host) *Service {
	return &Service{Files: files, Pages: pageowner.NewSharedSet(store, host.Report), host: host, store: store}
}

func (s *Service) Close() error { return s.Pages.Close() }

// Publication is a new page with everything on it.
type Publication struct {
	Page, Title string
	Icon        any
	Blocks      map[string]any
	Files       []File
	Hashes      [][32]byte
	Addresses   []pagerecord.Address
	// Receipt is the SHA-256 of the request's JSON in hex. Whoever shares can
	// tell from it whether a request without an answer was done.
	Receipt string
}

func (p Publication) content(ids []string) (pageschema.PageState, error) {
	if len(p.Addresses) == 0 {
		return pageschema.PageState{}, ErrInvalid
	}
	meta := map[string]any{"title": p.Title, "pageType": "blocks"}
	if p.Icon != nil {
		meta["icon"] = p.Icon
	}
	content := pageschema.PageState{Meta: meta, Blocks: p.Blocks}
	if err := pageschema.ValidateContent(map[string]any{"html": "", "meta": meta, "blocks": p.Blocks}); err != nil {
		return pageschema.PageState{}, errors.Join(ErrInvalid, err)
	}
	if !pageschema.ShowsExactly(p.Blocks, ids) { // also when an ID comes twice
		return pageschema.PageState{}, ErrInvalid
	}
	return content, nil
}

// Publish makes a page with its files and addresses, all of it or nothing. The
// same request again is no error, whatever people did on the page meanwhile.
func (s *Service) Publish(ctx context.Context, p Publication, now time.Time) error {
	var ids []string
	for _, f := range p.Files {
		ids = append(ids, f.ID)
	}
	content, err := p.content(ids)
	if err != nil {
		return err
	}
	s.writer.Lock()
	defer s.writer.Unlock()
	if again, err := s.sameAgain(ctx, p); err != nil || again {
		return err
	}
	fresh, err := s.store.Fresh(p.Page)
	if err != nil {
		return err
	}
	list, stored, err := s.sealAll(fresh, p.Files)
	if err == nil {
		if len(list) > 0 {
			content.Meta["attachments"] = list
		}
		err = s.Pages.Publish(ctx, fresh, content, p.Hashes, p.Addresses, p.Receipt, now)
	}
	if err == nil {
		return nil
	}
	// The page may be there all the same, if only the answer was lost. Then a
	// start decides what to do with the files.
	if have, e := s.store.Pages(ctx); e != nil || slices.Contains(have, p.Page) {
		return errors.Join(err, e)
	}
	for _, id := range stored {
		err = errors.Join(err, s.Files.Delete(id))
	}
	return err
}

// sameAgain reports whether this request made the page before.
func (s *Service) sameAgain(ctx context.Context, p Publication) (bool, error) {
	at, err := s.store.Standing(ctx, p.Page)
	if err != nil || at.State == pagerecord.None {
		return false, err
	}
	if at.State == pagerecord.Retired || at.Receipt != p.Receipt {
		return false, pagerecord.ErrPageTaken
	}
	return at.State != pagerecord.Staged, nil
}

// Stage notes a page before anything of it comes, and tells how it stands.
func (s *Service) Stage(ctx context.Context, id, receipt string) (pagerecord.Standing, error) {
	s.writer.Lock()
	defer s.writer.Unlock()
	if sum, err := hex.DecodeString(receipt); err != nil || len(sum) != 32 || hex.EncodeToString(sum) != receipt {
		return pagerecord.Standing{}, ErrInvalid
	}
	return s.store.Stage(ctx, id, receipt)
}

// Standing tells how a page stands, also one that is not here.
func (s *Service) Standing(ctx context.Context, id string) (pagerecord.Standing, error) {
	return s.store.Standing(ctx, id)
}

// Freeze stops every change to a page for good, and returns its last revision.
func (s *Service) Freeze(ctx context.Context, id string) (uint64, error) {
	s.writer.Lock()
	defer s.writer.Unlock()
	revision, err := s.store.Freeze(ctx, id)
	if errors.Is(err, pagerecord.ErrNoPage) {
		err = ErrUnknown
	}
	return revision, err
}

// Listed is a page with its open addresses.
type Listed struct {
	ID, Title string
	Open      []pagerecord.Address
}

// List lists the pages, also those without an open address.
func (s *Service) List(ctx context.Context) ([]Listed, error) {
	ids, err := s.store.Pages(ctx)
	if err != nil {
		return nil, err
	}
	all, err := s.store.Addresses(ctx)
	if err != nil {
		return nil, err
	}
	out := []Listed{}
	for _, id := range ids {
		p, err := s.Pages.Open(ctx, id, time.Now())
		if err != nil {
			return nil, err
		}
		state, _ := p.View()
		title, _ := state.Meta["title"].(string)
		one := Listed{ID: id, Title: title}
		for _, a := range all {
			if a.Page == id && a.Ended == 0 {
				one.Open = append(one.Open, a)
			}
		}
		out = append(out, one)
	}
	return out, nil
}

// Page returns a page that the service has, or ErrUnknown.
func (s *Service) Page(ctx context.Context, id string) (*pageowner.Page, error) {
	p, err := s.Pages.Open(ctx, id, time.Now())
	if errors.Is(err, pagerecord.ErrNoPage) {
		err = ErrUnknown
	}
	return p, err
}

// AddAddress makes one more address of a page.
func (s *Service) AddAddress(ctx context.Context, hash [32]byte, a pagerecord.Address) error {
	s.writer.Lock()
	defer s.writer.Unlock()
	if _, err := s.Page(ctx, a.Page); err != nil {
		return err
	}
	return s.store.MakeAddresses(ctx, [][32]byte{hash}, []pagerecord.Address{a})
}

// End ends one address, or all of a page. ended hears of each before anybody can
// make another. Once it returns, nothing more is stored through them.
func (s *Service) End(ctx context.Context, id, page string, now time.Time, ended func([]string)) error {
	s.writer.Lock()
	defer s.writer.Unlock()
	list, err := s.store.EndAddresses(ctx, id, page, uint64(now.UnixMilli()))
	if err == nil {
		ended(list)
	}
	return err
}

// Remove takes a page away that is not live, and nobody gets its ID again.
func (s *Service) Remove(ctx context.Context, id string) error {
	s.writer.Lock()
	defer s.writer.Unlock()
	at, err := s.store.Standing(ctx, id)
	switch {
	case err != nil:
		return err
	case at.State == pagerecord.Live:
		return ErrOpen
	case at.State == pagerecord.None, at.State == pagerecord.Staged:
		return s.store.Delete(ctx, id)
	case at.State == pagerecord.Retired:
		return nil
	}
	p, err := s.Page(ctx, id)
	if err != nil {
		return err
	}
	listed, err := FilesOf(p)
	if err != nil {
		return err
	}
	if err = s.Pages.Take(ctx, id); err != nil {
		return err
	}
	if s.Files == nil {
		return nil
	}
	for _, d := range listed {
		if err = s.Files.Delete(d.ObjectID); err != nil {
			return err // the page is gone, and the next start removes the rest
		}
	}
	return nil
}

// Retire sees to it that a page which was never published never comes. One that
// came, also one that is frozen, has to be read first and is refused.
func (s *Service) Retire(ctx context.Context, id string) error {
	s.writer.Lock()
	defer s.writer.Unlock()
	at, err := s.store.Standing(ctx, id)
	switch {
	case err != nil:
		return err
	case at.State == pagerecord.None, at.State == pagerecord.Staged:
		return s.store.Delete(ctx, id)
	case at.State == pagerecord.Retired:
		return nil
	}
	return ErrOpen
}

// Address finds the open address of a page that has this secret. Whatever is
// wrong with them, the answer is pageops.ErrEnded.
func (s *Service) Address(ctx context.Context, page, secret, kind string) (pagerecord.Address, error) {
	raw, ok := pagemodel.Binary(secret, 32)
	if !ok || len(raw) != 32 || !pagemodel.ValidGeneratedID(page) {
		return pagerecord.Address{}, pageops.ErrEnded
	}
	a, err := s.store.FindAddress(ctx, page, sha256.Sum256(raw), kind)
	return a, ended(err)
}

// Person returns what lets the person who signed in use a page.
func (s *Service) Person(ctx context.Context, page, hash string) (pagerecord.Address, error) {
	raw, err := hex.DecodeString(hash)
	if err != nil || len(raw) != 32 || !pagemodel.ValidGeneratedID(page) {
		return pagerecord.Address{}, pageops.ErrEnded
	}
	a, err := s.store.FindAddress(ctx, page, [32]byte(raw), pagerecord.PersonAddress)
	return a, ended(err)
}

// StillOpen returns an address as it is now, or pageops.ErrEnded.
func (s *Service) StillOpen(ctx context.Context, id string) (pagerecord.Address, error) {
	a, err := s.store.OpenAddress(ctx, id)
	return a, ended(err)
}

func ended(err error) error {
	if errors.Is(err, pagerecord.ErrDenied) {
		return pageops.ErrEnded
	}
	return err
}
