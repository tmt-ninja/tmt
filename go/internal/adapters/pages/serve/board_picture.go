package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"image/png"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/boardowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
)

// A command can have a whiteboard's picture. Only a browser draws it as people
// see it, so the serve asks one tab after the other that has the page open. The
// tab reads the things and the pictures on them, and sends a PNG in parts.

const (
	boardPicturePath = "/api/board-picture"
	boardPictureRead = boardPicturePath + "/"
	// BoardPictureBytes is the largest PNG that is taken.
	BoardPictureBytes = 6 << 20
	pictureSide       = 1600
	pictureParts      = (BoardPictureBytes + chunkSize - 1) / chunkSize
)

// A tab has so long to draw. The next one is asked then, as long as there is time.
var pictureTab, pictureAll = 10 * time.Second, 25 * time.Second

type pictures struct {
	mu   sync.Mutex
	asks map[string]*pictureAsk
}

// pictureAsk is what one tab was asked to draw.
type pictureAsk struct {
	device string // only this one hears of it, and may answer
	place  boardPlace
	items  pageschema.Board
	parts  [][]byte
	count  int
	done   chan []byte // the PNG, or nil from a tab that cannot draw it
}

type picturePart struct {
	Version int    `json:"version"`
	Ask     string `json:"ask"`
	Index   int    `json:"index"`
	// Count is 0 from a tab that cannot draw the board.
	Count int    `json:"count"`
	Bytes string `json:"bytes"`
}

// drawPicture has a tab of one of these pages draw the things. Without a picture
// it says why there is none.
func (s *Server) drawPicture(ctx context.Context, pages []string, place boardPlace, items pageschema.Board) (picture []byte, missing string) {
	if len(items) == 0 {
		return nil, "The board is empty, so it has no picture."
	}
	ctx, cancel := context.WithTimeout(ctx, pictureAll)
	defer cancel()
	tabs := s.pictureTabs(pages)
	if len(tabs) == 0 {
		return nil, "No browser has the page open, and only a browser draws the picture. Ask the person to open the page, then run the command again."
	}
	for _, tab := range tabs {
		if picture = s.askPicture(ctx, tab, place, items); picture != nil {
			return picture, ""
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, "The browser that has the page open sent no picture in time. Run the command again, or ask the person to reload the page."
}

// pictureTabs are the owner's tabs on these pages, of this machine's door: one
// of another machine's browser reaches no more than the pages.
func (s *Server) pictureTabs(pages []string) (tabs []pictureTabOn) {
	s.hub.Lock()
	defer s.hub.Unlock()
	for _, page := range pages {
		for p := range s.peers {
			if p.boards && p.reader == "" && !p.pageMember() && !p.device.RemoteOwner() && p.scope.Page == page {
				tabs = append(tabs, pictureTabOn{p, p.scope})
			}
		}
	}
	return tabs
}

type pictureTabOn struct {
	*peer
	on scope
}

func (s *Server) askPicture(ctx context.Context, tab pictureTabOn, place boardPlace, items pageschema.Board) []byte {
	id := pagemodel.NewGeneratedID()
	ask := &pictureAsk{device: tab.device.ID, place: place, items: items, done: make(chan []byte, 1)}
	s.pictures.mu.Lock()
	if s.pictures.asks == nil {
		s.pictures.asks = map[string]*pictureAsk{}
	}
	s.pictures.asks[id] = ask
	s.pictures.mu.Unlock()
	defer func() {
		s.pictures.mu.Lock()
		defer s.pictures.mu.Unlock()
		delete(s.pictures.asks, id)
	}()
	if tab.send(tab.on, "board-picture", object{"ask": id}) != nil {
		return nil
	}
	late := time.NewTimer(pictureTab)
	defer late.Stop()
	select {
	case picture := <-ask.done:
		return picture
	case <-late.C:
	case <-tab.gone:
	case <-ctx.Done():
	}
	return nil
}

func (s *Server) pictureOf(id, device string) *pictureAsk {
	s.pictures.mu.Lock()
	defer s.pictures.mu.Unlock()
	if ask := s.pictures.asks[id]; ask != nil && ask.device == device {
		return ask
	}
	return nil
}

// readPicture gives the tab that was asked the things, or one picture on them:
// ASK, or ASK/FILE.
func (s *Server) readPicture(ctx context.Context, device, what string) (any, error) {
	id, file, one := strings.Cut(what, "/")
	ask := s.pictureOf(id, device)
	if ask == nil || one && !boardFileID.MatchString(file) {
		return nil, errNoPictureAsk
	}
	if !one {
		items, err := json.Marshal(ask.items)
		return boardExported{Items: items, Files: boardowner.Pictures(ask.items)}, err
	}
	set, err := s.openBoards(ctx)
	if err != nil {
		return nil, err
	}
	if set == nil {
		return nil, errNoPictureAsk
	}
	kind, raw, err := set.File(ctx, ask.place.page, ask.place.conversation, file)
	return boardExported{Kind: kind, Bytes: encode(raw)}, err
}

var errNoPictureAsk = codedError{http.StatusNotFound, "COLAB_STATE_MISSING", spacestore.ErrInvalid}

// takePicture takes the parts in their order.
func (s *Server) takePicture(device string, body []byte) (any, error) {
	var part picturePart
	if strict(body, &part) != nil || part.Version != 1 || part.Count < 0 || part.Count > pictureParts {
		return nil, spacestore.ErrInvalid
	}
	ask := s.pictureOf(part.Ask, device)
	if ask == nil {
		return nil, errNoPictureAsk
	}
	s.pictures.mu.Lock()
	defer s.pictures.mu.Unlock()
	end := func(picture []byte) {
		select {
		case ask.done <- picture:
		default: // it has ended
		}
	}
	if part.Count == 0 {
		end(nil)
		return object{}, nil
	}
	raw, ok := pagemodel.Binary(part.Bytes, chunkSize)
	if !ok || part.Index != len(ask.parts) || part.Index >= part.Count || part.Index > 0 && part.Count != ask.count {
		return nil, spacestore.ErrInvalid
	}
	ask.count, ask.parts = part.Count, append(ask.parts, raw)
	if len(ask.parts) < ask.count {
		return object{}, nil
	}
	picture := bytes.Join(ask.parts, nil)
	size, err := png.DecodeConfig(bytes.NewReader(picture))
	if err != nil || size.Width > pictureSide || size.Height > pictureSide || len(picture) > BoardPictureBytes {
		end(nil)
		return nil, spacestore.ErrInvalid
	}
	end(picture)
	return object{}, nil
}
