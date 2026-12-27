package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/boardowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// A tab opens a conversation's whiteboard on its page socket: it gets the
// board, then every change in order, its own included. See "Whiteboards" in
// colab-v1.md.

// A tab offers this protocol if it knows boards. Others never hear of them.
const boardProtocol = "colab-board-v1"

// liveBytes is the most that a tab may show the others at once, such as the
// stroke that it is drawing.
const liveBytes = 16 << 10

// boards is the space's boards.db. It is made when somebody opens a board.
type boards struct {
	mu   sync.Mutex
	root string // empty in a share service, which has no boards yet
	set  *boardowner.Set
	done bool // the serve is ending
	// failed is why the boards that are there did not open.
	failed error
	// rules has, for a page whose board somebody changed, what its signed
	// records said last. It is read again once the page has another revision.
	rules map[string]boardRules
}

type boardRules struct {
	revision string
	archived bool
	threads  map[string]bool   // whether each thread that is there is resolved
	deleted  map[string]uint64 // when each deleted one went
	keeps    boardPlace        // the whiteboard that this page is, if it is one
	// asked has the agents that a message went to, by board and identity.
	asked map[[2]string]bool
	chats map[string]bool // the threads that are the page's Chat
}

// boardPlace says which board is meant: that of a page's Chat or of a thread.
type boardPlace struct{ page, conversation string }

// Why a board takes no change now. It can still be seen.
var (
	errNoThread = &colabschema.BlockRefused{Code: "COLAB_THREAD_GONE", Reason: "the thread of this board is not there; a board belongs to a thread that has a comment"}
	errResolved = &colabschema.BlockRefused{Code: "COLAB_THREAD_RESOLVED", Reason: "the thread is resolved, so its board can only be seen; reopen the thread to draw"}
	errNoBoard  = &colabschema.BlockRefused{Code: "COLAB_STATE_MISSING", Reason: "the whiteboard of this page is not there"}
	errArchived = &colabschema.BlockRefused{Code: "COLAB_PAGE_ARCHIVED", Reason: "the page is archived, so its boards can only be seen; restore the page to draw"}
)

// errBoardPage refuses to share the page of a kept whiteboard: whoever is not the
// owner gets no boards, so the page would be empty for them.
var errBoardPage = codedError{409, "COLAB_SHARE_BOARD", colabstore.ErrInvalid}

// rulesOf reads what a page's signed records say about its boards now.
func (s *Server) rulesOf(ctx context.Context, page string) (boardRules, error) {
	revision, err := s.owner.Store.PageRevision(ctx, s.owner.Key, page)
	if err != nil {
		return boardRules{}, err
	}
	b := &s.boards
	b.mu.Lock()
	rules, known := b.rules[page]
	b.mu.Unlock()
	if known && rules.revision == revision {
		return rules, nil
	}
	v, err := s.owner.ReadBehind(ctx, page) // the text does not matter here
	if err != nil {
		return boardRules{}, err
	}
	rules = boardRules{revision: v.Revision, archived: v.Archived() || topicOf(v) != nil, threads: map[string]bool{}, deleted: map[string]uint64{}, asked: map[[2]string]bool{}, chats: map[string]bool{}}
	if meta, _ := v.Content["meta"].(object); meta["board"] != nil {
		of, _ := meta["board"].(object)
		rules.keeps = boardPlace{str(of["page"]), str(of["conversation"])}
	}
	c := v.Conversations()
	for _, t := range c.Threads {
		switch at, _ := strconv.ParseUint(t.At, 10, 63); {
		case t.Id == t.Writer && t.Anchor == nil: // the page's Chat is a thread too; its board has one name, "chat"
			rules.chats[t.Id] = true
		case t.Deleted:
			rules.deleted[t.Id] = at
		default:
			rules.threads[t.Id] = t.Resolved
		}
	}
	for _, a := range c.Asks {
		board := a.Thread
		if rules.chats[board] || board == a.Writer {
			board = boardowner.Chat
		}
		rules.asked[[2]string{board, a.Agent}] = true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.rules == nil {
		b.rules = map[string]boardRules{}
	}
	b.rules[page] = rules
	return rules, nil
}

// placeOf finds the board that a page shows under a name. The page of a kept
// whiteboard is that board, which stays where it was drawn. The board itself
// says which page keeps it, so no page gets a board by naming it.
func (s *Server) placeOf(ctx context.Context, set *boardowner.Set, page, board string) (boardPlace, error) {
	rules, err := s.rulesOf(ctx, page)
	if err != nil || board != boardowner.Chat || rules.keeps == (boardPlace{}) {
		return boardPlace{page, board}, err
	}
	keeper, err := set.Keeper(ctx, rules.keeps.page, rules.keeps.conversation)
	if err == nil && keeper != page {
		err = errNoBoard
	}
	return rules.keeps, err
}

// mayDraw says whether a conversation's board takes changes, by what is stored
// now. It is asked before each change, so hidden tools are not what protects it.
// One that a page keeps takes changes from its conversation while both allow it.
func (s *Server) mayDraw(ctx context.Context, set *boardowner.Set, page, board string) error {
	rules, err := s.rulesOf(ctx, page)
	resolved, there := rules.threads[board]
	switch {
	case err != nil:
		return err
	case set == nil: // the serve is ending
		return boardowner.ErrClosed
	case rules.archived:
		return errArchived
	case board != boardowner.Chat && !there:
		return errNoThread
	case resolved:
		return errResolved
	case board == boardowner.Chat && rules.keeps != (boardPlace{}):
		_, err = s.placeOf(ctx, set, page, board)
		return err
	}
	keeper, err := set.Keeper(ctx, page, board)
	if errors.Is(err, boardowner.ErrMark) {
		return nil // its conversation has it in any case
	}
	if err != nil || keeper == "" {
		return err
	}
	if rules, err = s.rulesOf(ctx, keeper); err == nil && rules.archived {
		return errArchived
	}
	return err
}

type joinedBoard struct {
	name  string
	board *boardowner.Board
	sub   *boardowner.Sub
}

// startBoards opens the boards that there are. One that does not open stays as
// it is, and the pages go on without it.
func (s *Server) startBoards(ctx context.Context, root string) {
	s.boards.root = root
	if _, err := os.Lstat(filepath.Join(root, "colab", pagestore.BoardsName)); errors.Is(err, os.ErrNotExist) {
		return // only this says that there are none
	}
	if _, err := s.openBoards(ctx); err != nil {
		log.Printf("colab: whiteboards are not available: %v", err)
		s.boards.root, s.boards.failed = "", err
	}
}

func (s *Server) openBoards(ctx context.Context) (*boardowner.Set, error) {
	b := &s.boards
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.set != nil || b.root == "" || b.done {
		return b.set, nil
	}
	key, err := findPageKey(b.root, s.Space())
	if err != nil {
		return nil, err
	}
	store, err := pagestore.OpenBoards(ctx, b.root, s.Space(), key)
	if err != nil {
		return nil, err
	}
	b.set = boardowner.NewSet(store)
	b.set.There = func(ctx context.Context, page string) (bool, error) {
		ids, err := s.pageIDs(ctx)
		return slices.Contains(ids, page), err
	}
	return b.set, nil
}

// openedBoards is nil while nobody has opened a board.
func (s *Server) openedBoards() *boardowner.Set {
	s.boards.mu.Lock()
	defer s.boards.mu.Unlock()
	return s.boards.set
}

func (s *Server) closeBoards() error {
	b := &s.boards
	b.mu.Lock()
	defer b.mu.Unlock()
	b.done = true
	if b.set == nil {
		return nil
	}
	err := b.set.Close()
	b.set = nil
	return err
}

// tendBoards removes the boards of deleted pages and what is past its time.
func (s *Server) tendBoards(ctx context.Context, now time.Time) {
	set := s.openedBoards()
	if set == nil {
		return
	}
	// The board of a deleted thread waits as long as anything deleted does. One
	// whose page cannot be read now stays.
	gone := func(page, board string) bool {
		if board == boardowner.Chat {
			return false
		}
		rules, err := s.rulesOf(ctx, page)
		at, deleted := rules.deleted[board]
		return err == nil && deleted && uint64(now.UnixMilli()) > at+colabpage.KeptFor
	}
	if err := set.Tend(ctx, now, func() ([]string, error) { return s.pageIDs(ctx) }, gone); err != nil {
		log.Printf("colab: whiteboards: %v", err)
	}
}

func (s *Server) pageIDs(ctx context.Context) ([]string, error) {
	c, err := s.owner.Store.Catalog(ctx, s.owner.Key)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, p := range c.Pages {
		ids = append(ids, p.ID)
	}
	return ids, nil
}

// deletedPage removes the boards of a page that was just deleted.
func (s *Server) deletedPage(ctx context.Context, page string) {
	if set := s.openedBoards(); set != nil {
		s.boards.mu.Lock()
		delete(s.boards.rules, page)
		s.boards.mu.Unlock()
		if err := set.Delete(ctx, page); err != nil {
			log.Printf("colab: the whiteboards of page %s were not removed: %v", page, err)
		}
	}
}

func (p *peer) offerBoards(sc scope) error {
	if !p.boards || p.reader != "" || p.pageMember() || p.server.boards.root == "" {
		return nil
	}
	return p.send(sc, "board-ready", object{"keeps": p.keepsBoards()})
}

func (p *peer) leaveBoard() {
	p.boardParts.drop()
	p.boardAdd, p.boardRead = boardFile{}, boardFile{}
	if p.joinedBoard.sub != nil {
		p.joinedBoard.board.Leave(p.joinedBoard.sub)
		p.joinedBoard = joinedBoard{}
	}
}

type boardAnswer struct {
	Board string `json:"board"`
	// Kept is the page that keeps the board, for a tab of another page.
	Kept *keptBoard `json:"kept,omitempty"`
	boardowner.Joined
}

func (p *peer) joinBoard(ctx context.Context, f frame) error {
	from, ok := colabmodel.Decimal(f.From, true)
	if !ok || !colabmodel.ValidGeneratedID(f.Writer) || f.Board != boardowner.Chat && !colabmodel.ValidGeneratedID(f.Board) || p.scope != f.scope {
		return colabstore.ErrInvalid
	}
	if !p.boards || p.reader != "" || p.pageMember() {
		return colabstore.ErrDenied
	}
	p.leaveBoard()
	if !p.server.admit() {
		return colabstore.ErrDenied
	}
	defer p.server.admitted.Done()
	set, err := p.server.openBoards(ctx)
	if err != nil {
		log.Printf("colab: whiteboards: %v", err)
	}
	if err != nil || set == nil {
		return p.send(f.scope, "board-refused", object{"board": f.Board, "number": "0", "code": "COLAB_UNAVAILABLE"})
	}
	// A board that takes no change can still be seen, if it is there.
	place, err := p.server.placeOf(ctx, set, f.Page, f.Board)
	if err == nil {
		err = p.server.mayDraw(ctx, set, f.Page, f.Board)
	}
	if refused := (*colabschema.BlockRefused)(nil); errors.Is(err, errNoThread) || errors.Is(err, errNoBoard) {
		errors.As(err, &refused)
		return p.send(f.scope, "board-refused", object{"board": f.Board, "number": "0", "code": refused.Code, "message": refused.Reason})
	} else if errors.Is(err, boardowner.ErrMark) {
		log.Printf("colab: whiteboards: %v", err)
		return p.send(f.scope, "board-refused", object{"board": f.Board, "number": "0", "code": "COLAB_UNAVAILABLE"})
	} else if err != nil && !errors.As(err, &refused) {
		return err
	}
	board, sub, joined, err := set.Join(ctx, place.page, place.conversation, boardowner.Sub{Device: p.device.ID, Name: p.device.Name, Writer: f.Writer}, f.Fresh, from)
	if errors.Is(err, boardowner.ErrDenied) {
		return colabstore.ErrDenied
	}
	if err != nil {
		return err
	}
	p.joinedBoard = joinedBoard{f.Board, board, sub}
	var kept *keptBoard
	if place == (boardPlace{f.Page, f.Board}) {
		kept = p.server.keeperOf(ctx, set, f.Page, f.Board)
	}
	if err = p.sendWhole(f.scope, "board-joined", boardAnswer{f.Board, kept, joined}); err != nil {
		return err
	}
	// Started like the package's other workers. It ends with the connection.
	time.AfterFunc(0, func() {
		for e := range sub.Out {
			if e.Live != nil {
				err = p.send(f.scope, "board-live", object{"board": f.Board, "live": e.Live})
			} else {
				err = p.sendWhole(f.scope, "board-changed", boardEvent{f.Board, e.Change})
			}
			if err != nil {
				break
			}
		}
		// The board no longer sends to this tab, which has to come back.
		if !p.lanes.closed.Load() && board.Ended(sub) {
			_ = p.send(f.scope, "board-ended", object{"board": f.Board})
		}
	})
	return nil
}

type boardEvent struct {
	Board  string                          `json:"board"`
	Change *colabschema.AppliedBoardChange `json:"change"`
}

// changeBoard makes a tab's change. Its answer is the change itself, in order
// with everyone's, or a refusal that leaves the number free.
func (p *peer) changeBoard(ctx context.Context, f frame) error {
	raw, err := p.boardParts.take(f.Change, f.Index, f.Count, f.Bytes, p.end)
	if err != nil || raw == nil {
		return err
	}
	joined := p.joinedBoard
	if joined.sub == nil || joined.name != f.Board || p.scope != f.scope {
		return nil // the board went away while the change was on its way
	}
	var c colabschema.BoardChange
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	d.UseNumber()
	if d.Decode(&c) != nil || c.Number == 0 {
		return colabstore.ErrInvalid
	}
	if !p.server.admit() {
		return colabstore.ErrDenied
	}
	defer p.server.admitted.Done()
	if err = p.server.mayDraw(ctx, p.server.openedBoards(), f.Page, f.Board); err == nil {
		err = joined.board.Change(ctx, joined.sub, c, uint64(time.Now().UnixMilli()))
	}
	var refused *colabschema.BlockRefused
	refusal := object{"board": f.Board, "number": number(c.Number), "code": "COLAB_UNAVAILABLE"}
	switch {
	case err == nil, errors.Is(err, boardowner.ErrClosed): // that connection has heard that it ended
		return nil
	case errors.Is(err, boardowner.ErrDenied):
		return colabstore.ErrDenied
	case errors.As(err, &refused):
		refusal["code"], refusal["message"] = refused.Code, refused.Reason
	case errors.Is(err, boardowner.ErrInvalid), errors.Is(err, boardowner.ErrOther), errors.Is(err, boardowner.ErrUnknown):
		refusal["code"] = "COLAB_INVALID"
	default:
		log.Printf("colab: whiteboards: %v", err)
	}
	return p.send(f.scope, "board-refused", refusal)
}

func (p *peer) showOnBoard(f frame) error {
	if len(f.Live) > liveBytes {
		return colabstore.ErrInvalid
	}
	if p.joinedBoard.sub == nil || p.joinedBoard.name != f.Board || p.scope != f.scope {
		return nil
	}
	if err := p.joinedBoard.board.Show(p.joinedBoard.sub, f.Live); !errors.Is(err, boardowner.ErrClosed) {
		return err
	}
	return nil
}
