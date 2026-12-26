package serve

import (
	"context"
	"errors"
	"log"
	"regexp"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/boardowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// A picture crosses the page socket in parts, and the tab asks for each one or
// waits for its answer. So what people draw meanwhile goes between them.

var boardFileID = regexp.MustCompile(`^[0-9a-f]{64}$`)

// boardFile is a picture on its way in, or the one that was read last.
type boardFile struct {
	id, kind string
	raw      []byte
	count    int
}

func parts(size int) int { return (size + chunkSize - 1) / chunkSize }

func (p *peer) onBoard(f frame) (*boardowner.Board, *boardowner.Sub, error) {
	if !boardFileID.MatchString(f.File) || f.Index < 0 {
		return nil, nil, colabstore.ErrInvalid
	}
	if p.joinedBoard.sub == nil || p.joinedBoard.name != f.Board || p.scope != f.scope {
		return nil, nil, nil // the board went away while this was on its way
	}
	return p.joinedBoard.board, p.joinedBoard.sub, nil
}

func (p *peer) refuseFile(f frame, err error) error {
	out := object{"board": f.Board, "file": f.File, "code": "COLAB_UNAVAILABLE"}
	var refused *colabschema.BlockRefused
	switch {
	case errors.Is(err, boardowner.ErrClosed):
		return nil // that connection has heard that the board ended
	case errors.Is(err, boardowner.ErrDenied):
		return colabstore.ErrDenied
	case errors.Is(err, boardowner.ErrNoFile):
		out["code"] = "COLAB_STATE_MISSING"
	case errors.As(err, &refused):
		out["code"], out["message"] = refused.Code, refused.Reason
	case errors.Is(err, boardowner.ErrInvalid):
		out["code"] = "COLAB_INVALID"
	default:
		log.Printf("colab: whiteboards: %v", err)
	}
	return p.send(f.scope, "board-file-refused", out)
}

// readBoardFile sends one part of a picture.
func (p *peer) readBoardFile(ctx context.Context, f frame) error {
	board, _, err := p.onBoard(f)
	if board == nil {
		return err
	}
	if p.boardRead.id != f.File {
		kind, raw, err := board.File(ctx, f.File)
		if err != nil {
			return p.refuseFile(f, err)
		}
		p.boardRead = boardFile{f.File, kind, raw, parts(len(raw))}
	}
	r := p.boardRead
	if f.Index >= r.count {
		return colabstore.ErrInvalid
	}
	if f.Index == r.count-1 {
		p.boardRead = boardFile{}
	}
	return p.send(f.scope, "board-file", object{"board": f.Board, "file": f.File, "kind": r.kind, "index": f.Index, "count": r.count,
		"bytes": encode(r.raw[f.Index*chunkSize : min(len(r.raw), (f.Index+1)*chunkSize)])})
}

// addBoardFile takes one part of a picture and says which one is next. After
// the first part the tab knows whether the board takes the picture, or has it.
func (p *peer) addBoardFile(ctx context.Context, f frame) error {
	part, ok := colabmodel.Binary(f.Bytes, chunkSize)
	if !ok || len(part) == 0 || f.Count < 1 || f.Index >= f.Count || f.Index+1 < f.Count && len(part) != chunkSize {
		return colabstore.ErrInvalid
	}
	board, sub, err := p.onBoard(f)
	if board == nil {
		return err
	}
	if !p.server.admit() {
		return colabstore.ErrDenied
	}
	defer p.server.admitted.Done()
	next := func(n int) error {
		return p.send(f.scope, "board-file-added", object{"board": f.Board, "file": f.File, "next": n})
	}
	if f.Index == 0 {
		p.boardAdd = boardFile{}
		if err = p.server.mayDraw(ctx, p.server.openedBoards(), f.Page, f.Board); err == nil && f.Count > parts(boardowner.FileBytes) {
			err = boardowner.ErrTooLarge
		}
		if err != nil {
			return p.refuseFile(f, err)
		}
		size := len(part) // the least that this many parts can be
		if f.Count > 1 {
			size = (f.Count-1)*chunkSize + 1
		}
		there, err := board.Takes(ctx, f.File, size)
		if err != nil {
			return p.refuseFile(f, err)
		}
		if there {
			return next(f.Count)
		}
		p.boardAdd = boardFile{id: f.File, count: f.Count}
	}
	a := &p.boardAdd
	if a.id != f.File || a.count != f.Count || f.Index*chunkSize != len(a.raw) {
		return colabstore.ErrInvalid
	}
	a.raw = append(a.raw, part...)
	if f.Index+1 < f.Count {
		return next(f.Index + 1)
	}
	raw := a.raw
	p.boardAdd = boardFile{}
	if boardowner.FileID(raw) != f.File {
		return colabstore.ErrInvalid
	}
	// Asked again: the thread can have been resolved since the first part.
	if err = p.server.mayDraw(ctx, p.server.openedBoards(), f.Page, f.Board); err == nil {
		_, err = board.AddFile(ctx, sub, raw, uint64(time.Now().UnixMilli()))
	}
	if err != nil {
		return p.refuseFile(f, err)
	}
	return next(f.Count)
}
