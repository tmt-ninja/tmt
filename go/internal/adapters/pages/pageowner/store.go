package pageowner

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
)

// Store keeps a set's pages. Errors from storage, including a full disk,
// remain identifiable by the caller. Each implementation runs storetest.Run.
//
// Create makes all parts and trash visible together. Until commit, even on
// interruption, Pages omits the new page, Load returns ErrNoPage and creation
// can be retried. Creating an existing page fails and leaves it unchanged.
//
// Load supersedes earlier handles. Reads and writes with a foreign or
// superseded handle return ErrNotOwner, except Know which returns ErrDenied.
// Know and Save return ErrDenied for a writer without current access, checked
// in the transaction. Each step carries its own guest and device. Save commits
// the ordered steps and their receipts together, then updates Revision and
// Left. On failure neither the page nor the store advances.
type Store interface {
	Create(ctx context.Context, page string, at uint64, parts map[string][]byte, trash map[string]*colabpage.Trashed) error
	Load(ctx context.Context, page string) (*colabpage.Page, error)
	Reread(ctx context.Context, p *colabpage.Page) (map[string][]byte, error)
	Save(ctx context.Context, p *colabpage.Page, steps []*colabpage.Step) error
	InTrash(ctx context.Context, p *colabpage.Page, ids []string) (found bool, err error)
	Trash(ctx context.Context, p *colabpage.Page, now uint64) (map[string]*colabpage.Trashed, error)
	Versions(ctx context.Context, p *colabpage.Page, id string, now uint64) (list []colabpage.Version, err error)
	AllVersions(ctx context.Context, p *colabpage.Page, now uint64) ([]colabpage.Version, error)
	Know(ctx context.Context, p *colabpage.Page, writer, device, guest string, at uint64) error
	Admit(ctx context.Context, p *colabpage.Page, device string, may bool) error
	Expire(ctx context.Context, now uint64) error
	Recount(ctx context.Context, p *colabpage.Page) (known map[string]colabpage.Writer, err error)
	Delete(ctx context.Context, pages ...string) error
	Pages(ctx context.Context) (pages []string, err error)
	Close() error
}
