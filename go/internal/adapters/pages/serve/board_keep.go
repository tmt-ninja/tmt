package serve

import (
	"context"
	"errors"
	"log"
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/boardowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// keptBoard names the page that keeps a board.
type keptBoard struct {
	Page   string `json:"page"`
	Number string `json:"workNumber,omitempty"`
}

var (
	errKeepEmpty = &colabschema.BlockRefused{Code: "COLAB_INVALID", Reason: "Draw something first."}
	errKeepTitle = &colabschema.BlockRefused{Code: "COLAB_INVALID", Reason: "The page needs a name of one line, at most 512 bytes."}
	errKeepFull  = &colabschema.BlockRefused{Code: "COLAB_CAPACITY", Reason: "This space is full. Delete a page that you no longer need, then try again."}
)

// keepsBoards says whether a tab may make pages: a browser that comes over a
// remote connection only edits those that there are.
func (p *peer) keepsBoards() bool { return !p.device.RemoteOwner() }

// keepBoard gives a conversation's board a page of its own. The board stays
// where it is, and whoever comes second gets the page of the first.
func (s *Server) keepBoard(ctx context.Context, set *boardowner.Set, page, board, title string) (keptBoard, error) {
	title = strings.TrimSpace(title)
	if title == "" || len(title) > 512 || strings.ContainsFunc(title, unicode.IsControl) {
		return keptBoard{}, errKeepTitle
	}
	// Pages are made and deleted under this lock.
	s.writer.Lock()
	defer s.writer.Unlock()
	rules, err := s.rulesOf(ctx, page)
	if err != nil {
		return keptBoard{}, err
	}
	_, there := rules.threads[board]
	switch {
	case rules.archived:
		return keptBoard{}, errArchived
	case board != boardowner.Chat && !there:
		return keptBoard{}, errNoThread
	case board == boardowner.Chat && rules.keeps != (boardPlace{}): // it is that page
		_, err = s.placeOf(ctx, set, page, board)
		return s.keptAs(ctx, page), err
	}
	v, err := s.owner.Read(ctx, page)
	if err != nil {
		return keptBoard{}, err
	}
	catalog, err := s.owner.Store.Catalog(ctx, s.owner.Key)
	if err != nil {
		return keptBoard{}, err
	}
	// It goes on with the page's work: the same agent and the same project.
	meta := object{"title": title, "pageType": "blocks", "board": object{"page": page, "conversation": board}}
	from, _ := v.Content["meta"].(object)
	if owner := colabschema.PageOwner(from); owner != nil {
		meta["owner"] = owner
	}
	project := ""
	for _, row := range catalog.Pages {
		if row.ID == page && len(row.Projects) > 0 {
			project = row.Projects[0]
		}
	}
	by, err := set.Keep(ctx, page, board, colabmodel.NewGeneratedID(), func(id string) error {
		return s.owner.CreateIn(context.WithoutCancel(ctx), id, s.local, object{"html": "", "blocks": object{}, "meta": meta}, project)
	})
	if by == "" {
		return keptBoard{}, err
	}
	if err != nil { // the page is there, and its mark says so once more later
		log.Printf("colab: whiteboards: %v", err)
	}
	return s.keptAs(ctx, by), nil
}

func (s *Server) keptAs(ctx context.Context, page string) keptBoard {
	kept := keptBoard{Page: page}
	if catalog, err := s.owner.Store.Catalog(ctx, s.owner.Key); err == nil {
		kept.Number = catalog.Number(page)
	}
	return kept
}

// keeperOf is the page that keeps a conversation's board, if one does.
func (s *Server) keeperOf(ctx context.Context, set *boardowner.Set, page, board string) *keptBoard {
	by, err := set.Keeper(ctx, page, board)
	if err != nil {
		log.Printf("colab: whiteboards: %v", err)
	}
	if err != nil || by == "" {
		return nil
	}
	kept := s.keptAs(ctx, by)
	return &kept
}

// keepBoardAs answers a tab, and tells the others on the page which page keeps
// the board now.
func (p *peer) keepBoardAs(ctx context.Context, f frame) error {
	if f.Board != boardowner.Chat && !colabmodel.ValidGeneratedID(f.Board) || p.scope != f.scope {
		return colabstore.ErrInvalid
	}
	if !p.boards || p.reader != "" || p.pageMember() || !p.keepsBoards() || !p.server.admit() {
		return colabstore.ErrDenied
	}
	defer p.server.admitted.Done()
	refusal := object{"board": f.Board, "code": "COLAB_UNAVAILABLE"}
	set, err := p.server.openBoards(ctx)
	if err == nil && set == nil {
		err = boardowner.ErrClosed
	}
	var kept keptBoard
	if err == nil {
		kept, err = p.server.keepBoard(ctx, set, f.Page, f.Board, f.Title)
	}
	if err == nil {
		p.server.tellKept(f.Page, f.Board, kept)
		return nil
	}
	if errors.Is(err, boardowner.ErrEmpty) {
		err = errKeepEmpty
	} else if errors.Is(err, colabstore.ErrSpaceFull) {
		err = errKeepFull
	}
	if refused := (*colabschema.BlockRefused)(nil); errors.As(err, &refused) {
		refusal["code"], refusal["message"] = refused.Code, refused.Reason
	} else {
		log.Printf("colab: whiteboards: %v", err)
	}
	return p.send(f.scope, "board-keep-refused", refusal)
}

func (s *Server) tellKept(page, board string, kept keptBoard) {
	s.tellBoards(page, "board-kept", object{"board": board, "kept": kept})
}
