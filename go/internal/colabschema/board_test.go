package colabschema

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
)

// boardVector is the file that Go and TypeScript share.
type boardVector struct {
	Changes []struct {
		Name            string
		Board, Trash    Board
		By              BoardAuthor
		Ops, Applied    []BoardOp
		Refused         string
		Result, Deleted Board
		Restored        []string
	}
}

func TestBoardChangesFollowTheSharedCases(t *testing.T) {
	var corpus boardVector
	readVector(t, "board-v1.json", &corpus)
	if len(corpus.Changes) < 20 {
		t.Fatalf("only %d cases", len(corpus.Changes))
	}
	for _, c := range corpus.Changes {
		t.Run(c.Name, func(t *testing.T) {
			before := asJSON(t, c.Board)
			got, err := ApplyBoardChange(c.Board, c.Trash, c.Ops, c.By)
			if asJSON(t, c.Board) != before {
				t.Error("the board before was changed")
			}
			var refused *BlockRefused
			switch {
			case c.Refused == "COLAB_INVALID":
				if !errors.Is(err, ErrInvalid) {
					t.Fatalf("got %v", err)
				}
				return
			case c.Refused != "":
				if !errors.As(err, &refused) || refused.Code != c.Refused {
					t.Fatalf("got %v", err)
				}
				return
			case err != nil:
				t.Fatal(err)
			}
			if got.Ops == nil {
				got.Ops = []BoardOp{}
			}
			if got.Restored == nil {
				got.Restored = []string{}
			}
			for what, pair := range map[string][2]any{"ops": {c.Applied, got.Ops}, "board": {c.Result, got.Board}, "deleted": {c.Deleted, got.Deleted}, "restored": {c.Restored, got.Restored}} {
				if want, have := asJSON(t, pair[0]), asJSON(t, pair[1]); want != have {
					t.Errorf("%s\nwant %s\nhave %s", what, want, have)
				}
			}
		})
	}
}

func TestABoardHasRoomForItsLimitAndNoMore(t *testing.T) {
	if err := WithinBoardLimits(BoardItems, BoardBytes); err != nil {
		t.Fatal(err)
	}
	for _, over := range [][2]int{{BoardItems + 1, 0}, {1, BoardBytes + 1}} {
		var refused *BlockRefused
		if err := WithinBoardLimits(over[0], over[1]); !errors.As(err, &refused) || refused.Code != "COLAB_CAPACITY" {
			t.Errorf("%v: got %v", over, err)
		}
	}
}

func TestOneChangeCanReplaceAFullBoard(t *testing.T) {
	board, ops := Board{}, []BoardOp{}
	for n := range BoardItems {
		id := fmt.Sprint("old", n)
		board[id] = map[string]any{"id": id, "kind": "box", "at": []any{json.Number("0"), json.Number("0"), json.Number("1"), json.Number("1")}, "order": "a1"}
		ops = append(ops, BoardOp{ID: id, Delete: true})
	}
	for n := range BoardItems {
		id := fmt.Sprint("new", n)
		item := copied(board["old0"])
		item["id"] = id
		ops = append(ops, BoardOp{ID: id, Put: item})
	}
	got, err := ApplyBoardChange(board, nil, ops, BoardAuthor{})
	if err != nil || len(got.Board) != BoardItems || got.Board["old0"] != nil {
		t.Fatal(len(got.Board), err)
	}
}
