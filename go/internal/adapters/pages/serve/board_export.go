package serve

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/boardowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// The page of a kept whiteboard is exported with the board. Only the serve reads
// boards, so the command asks it: first for the things, then for each picture.

const boardExportPath = local + "board-export"

type boardExportRequest struct {
	Version int    `json:"version"`
	Page    string `json:"page"`
	File    string `json:"file,omitempty"` // a picture, or empty for the things
}

type boardExported struct {
	Items json.RawMessage `json:"items,omitempty"`
	Files []string        `json:"files,omitempty"`
	Kind  string          `json:"kind,omitempty"`
	Bytes string          `json:"bytes,omitempty"`
}

func (s *Server) exportBoard(ctx context.Context, body []byte) (any, error) {
	var r boardExportRequest
	if strict(body, &r) != nil || r.Version != 1 || !colabmodel.ValidGeneratedID(r.Page) || r.File != "" && !boardFileID.MatchString(r.File) {
		return nil, colabstore.ErrInvalid
	}
	out, err := s.readKept(ctx, r)
	var refused *colabschema.BlockRefused
	if errors.As(err, &refused) || errors.Is(err, boardowner.ErrNoFile) {
		err = codedError{404, "COLAB_STATE_MISSING", err}
	}
	return out, err
}

func (s *Server) readKept(ctx context.Context, r boardExportRequest) (*boardExported, error) {
	set, err := s.openBoards(ctx)
	if err != nil {
		return nil, err
	}
	if set == nil {
		return nil, errors.New("whiteboards are not available")
	}
	place, err := s.placeOf(ctx, set, r.Page, boardowner.Chat)
	if err != nil {
		return nil, err
	}
	if place.page == r.Page { // it keeps none; its own Chat's board is not part of an export
		return nil, errNoBoard
	}
	if r.File != "" {
		kind, raw, err := set.File(ctx, place.page, place.conversation, r.File)
		return &boardExported{Kind: kind, Bytes: encode(raw)}, err
	}
	board, _, err := set.View(ctx, place.page, place.conversation)
	if err != nil {
		return nil, err
	}
	items, err := json.Marshal(board)
	return &boardExported{Items: items, Files: boardowner.Pictures(board)}, err
}

// ExportBoard reads the whiteboard that a page keeps from the running serve.
func ExportBoard(ctx context.Context, root, id string) (*page.ExportBoard, error) {
	ask := func(file string) (*boardExported, error) {
		body, err := json.Marshal(boardExportRequest{1, id, file})
		if err != nil {
			return nil, err
		}
		code, reply, err := Post(ctx, root, boardExportPath, body)
		if err != nil {
			return nil, err
		}
		var out boardExported
		if code != http.StatusOK || json.Unmarshal(reply, &out) != nil {
			return nil, errors.New("COLAB_STATE_MISSING: the whiteboard of this page could not be read, so nothing was exported")
		}
		return &out, nil
	}
	things, err := ask("")
	if err != nil {
		return nil, err
	}
	board := &page.ExportBoard{Items: things.Items, Pictures: map[string]page.ExportPicture{}}
	for _, file := range things.Files {
		picture, err := ask(file)
		if err != nil {
			return nil, err
		}
		raw, ok := colabmodel.Binary(picture.Bytes, boardowner.FileBytes)
		if !ok || boardowner.FileID(raw) != file {
			return nil, colabstore.ErrInvalid
		}
		board.Pictures[file] = page.ExportPicture{Kind: picture.Kind, Bytes: raw}
	}
	return board, nil
}
