package serve

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/boardowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
)

// A command reads a conversation's whiteboard, and an agent draws on it. The
// running serve does both, as it alone changes boards.

const boardCommandPath = local + "board"

// BoardCommand reads a board, or draws on it when it has operations.
type BoardCommand struct {
	Version int    `json:"version"`
	Page    string `json:"pageId"`
	Board   string `json:"board"` // "chat", or the thread's ID
	// Agent is the caller's TMT identity, and Name the name to show. Without them a
	// person runs the command.
	Agent string              `json:"agent,omitempty"`
	Name  string              `json:"name,omitempty"`
	Draw  []boardowner.DrawOp `json:"draw,omitempty"`
	// Picture asks for the board as people see it, beside the words.
	Picture bool `json:"picture,omitempty"`
}

// BoardShown is a board in words.
type BoardShown struct {
	Revision uint64           `json:"revision"`
	Items    []map[string]any `json:"items"`
	// VisitorItems are those that a visitor drew or changed.
	VisitorItems []map[string]any `json:"visitorItems"`
	Removed      []string         `json:"removed"`
	// Picture is a PNG of these things. When it was asked for and there is none,
	// NoPicture says why.
	Picture   []byte `json:"picture,omitempty"`
	NoPicture string `json:"noPicture,omitempty"`
}

var errNotAsked = &pageschema.BlockRefused{Code: "COLAB_NOT_ASKED", Reason: "no message of this conversation went to you, so its board is not yours to use; a person asks you there first"}

type boardAnswered struct {
	BoardShown
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// AskBoard has the running serve do a board command.
func AskBoard(ctx context.Context, root string, command BoardCommand) (*BoardShown, error) {
	command.Version = 1
	raw, err := json.Marshal(command)
	if err != nil {
		return nil, err
	}
	code, reply, err := Post(ctx, root, boardCommandPath, raw)
	switch {
	case errors.Is(err, ErrNotServing), errors.Is(err, ErrBusy):
		return nil, err
	case err != nil && len(command.Draw) > 0:
		return nil, errors.New("COLAB_OUTCOME_UNKNOWN: the page server stopped before it answered, so the drawing may be on the board. Read the board before you draw again.")
	case err != nil:
		return nil, err
	case code == http.StatusNotFound:
		return nil, errors.New("the running page server has no whiteboards; restart it with tmt page stop and tmt page serve")
	case code == http.StatusBadRequest && command.Picture:
		// A serve from before the picture takes no command that names it.
		command.Picture = false
		shown, err := AskBoard(ctx, root, command)
		if err == nil {
			shown.NoPicture = "The running page server is older and draws no pictures. Restart it with tmt page stop and tmt page serve."
		}
		return shown, err
	case code != http.StatusOK:
		return nil, spacestore.ErrInvalid
	}
	var out boardAnswered
	d := json.NewDecoder(bytes.NewReader(reply))
	d.UseNumber()
	if err = d.Decode(&out); err != nil {
		return nil, err
	}
	if out.Code != "" {
		return nil, &pageschema.BlockRefused{Code: out.Code, Reason: out.Message}
	}
	// Lists that a program can go through, also when nothing is in them.
	if out.VisitorItems == nil {
		out.VisitorItems = []map[string]any{}
	}
	if out.Removed == nil {
		out.Removed = []string{}
	}
	return &out.BoardShown, nil
}

func (s *Server) boardCommand(ctx context.Context, raw []byte) (any, error) {
	var c BoardCommand
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	d.UseNumber()
	if d.Decode(&c) != nil || c.Version != 1 || !pagemodel.ValidGeneratedID(c.Page) || c.Board != boardowner.Chat && !pagemodel.ValidGeneratedID(c.Board) || c.Name != "" && !pageschema.ValidMetaValue("publisherAgent", c.Name) || (c.Agent == "") != (c.Name == "") || c.Picture && len(c.Draw) > 0 {
		return nil, spacestore.ErrInvalid
	}
	shown, err := s.useBoard(ctx, c)
	var refused *pageschema.BlockRefused
	switch {
	case errors.As(err, &refused):
		return boardAnswered{Code: refused.Code, Message: refused.Reason}, nil
	case errors.Is(err, boardowner.ErrInvalid):
		return boardAnswered{Code: "COLAB_INVALID", Message: "a field of the drawing has a value that the board does not take"}, nil
	case err != nil:
		return nil, err
	}
	return boardAnswered{BoardShown: *shown}, nil
}

func (s *Server) useBoard(ctx context.Context, c BoardCommand) (*BoardShown, error) {
	rules, err := s.rulesOf(ctx, c.Page)
	if err != nil {
		return nil, err
	}
	if rules.chats[c.Board] { // tmt page threads lists Chat with an ID as well
		c.Board = boardowner.Chat
	}
	if _, there := rules.threads[c.Board]; c.Board != boardowner.Chat && !there {
		return nil, errNoThread
	}
	if c.Agent != "" && !rules.asked[[2]string{c.Board, c.Agent}] {
		return nil, errNotAsked
	}
	set, err := s.openBoards(ctx)
	if err != nil {
		return nil, err
	}
	if set == nil {
		return nil, &pageschema.BlockRefused{Code: "COLAB_UNAVAILABLE", Reason: "whiteboards are not available here"}
	}
	// The page of a kept whiteboard has that one as the board of its Chat.
	place, err := s.placeOf(ctx, set, c.Page, c.Board)
	if errors.Is(err, boardowner.ErrMark) {
		return nil, &pageschema.BlockRefused{Code: "COLAB_UNAVAILABLE", Reason: err.Error()}
	}
	if err != nil {
		return nil, err
	}
	if len(c.Draw) == 0 {
		board, revision, err := set.View(ctx, place.page, place.conversation)
		if err != nil {
			return nil, err
		}
		out := inWords(boardowner.Words(board))
		out.Revision = revision
		if c.Picture {
			pages := []string{c.Page}
			if place.page != c.Page {
				pages = append(pages, place.page)
			} else if keeper, err := set.Keeper(ctx, place.page, place.conversation); err == nil && keeper != "" {
				pages = append(pages, keeper)
			}
			out.Picture, out.NoPicture = s.drawPicture(ctx, pages, place, board)
		}
		return out, nil
	}
	if err = s.mayDraw(ctx, set, c.Page, c.Board); err != nil {
		return nil, err
	}
	name := c.Name
	if name == "" {
		name = "Local CLI" // as for a thread that a command resolves
	}
	// One writer for each agent on each board. It joins for this change alone.
	writer := sha256.Sum256([]byte("tmt-colab-board-agent-v1:" + s.local.ID + ":" + c.Agent))
	sub := boardowner.Sub{Device: s.local.ID, Name: name, Writer: pageowner.NamedID(writer[:]), Agent: c.Agent != ""}
	board, joined, _, err := set.Join(ctx, place.page, place.conversation, sub, true, 0)
	if err != nil {
		return nil, err
	}
	defer board.Leave(joined)
	drawn, err := board.Draw(ctx, joined, c.Draw, uint64(time.Now().UnixMilli()))
	if errors.Is(err, boardowner.ErrClosed) {
		return nil, fmt.Errorf("%w: another command of the same agent drew on this board just now", spacestore.ErrConflict)
	}
	if err != nil {
		return nil, err
	}
	out := inWords(drawn.Items)
	out.Revision, out.Removed = drawn.Revision, drawn.Removed
	if c.Agent != "" {
		s.tellDrawn(place.page, place.conversation, name)
		if keeper, err := set.Keeper(ctx, place.page, place.conversation); err == nil && keeper != "" {
			s.tellDrawn(keeper, boardowner.Chat, name)
		}
	}
	return out, nil
}

// inWords keeps what visitors drew apart.
func inWords(items []map[string]any) *BoardShown {
	out := &BoardShown{Items: []map[string]any{}}
	for _, item := range items {
		if item["guest"] == true {
			out.VisitorItems = append(out.VisitorItems, item)
		} else {
			out.Items = append(out.Items, item)
		}
	}
	return out
}

// tellDrawn tells the tabs on a page that an agent drew, also those that have
// the board closed.
func (s *Server) tellDrawn(page, board, agent string) {
	s.tellBoards(page, "board-drawn", object{"board": board, "agent": agent})
}

// tellBoards sends to every tab on a page that has boards.
func (s *Server) tellBoards(page, kind string, value object) {
	s.hub.Lock()
	defer s.hub.Unlock()
	for p := range s.peers {
		if p.boards && p.reader == "" && !p.pageMember() && p.scope.Page == page {
			_ = p.send(p.scope, kind, value)
		}
	}
}
