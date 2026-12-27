package boardowner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

func readItems(t *testing.T, raw json.RawMessage) (board colabschema.Board, list []item) {
	t.Helper()
	must(t, decode(raw, &list))
	board = colabschema.Board{}
	for _, i := range list {
		board[i["id"].(string)] = i
	}
	return board, list
}

// The browser runs the same cases in board-words.test.ts.
func TestABoardInWordsFollowsTheSharedCases(t *testing.T) {
	raw, err := os.ReadFile("../../../../../extensions/tmt-colab/contracts/vectors/board-words-v1.json")
	must(t, err)
	var corpus struct {
		Marks []struct {
			Name  string
			Items json.RawMessage
			About map[string]any
		}
		Places []struct {
			Name  string
			Items json.RawMessage
			At    map[string]place
		}
	}
	must(t, decode(raw, &corpus))
	if len(corpus.Marks) < 9 || len(corpus.Places) < 7 {
		t.Fatal("cases are missing")
	}
	for _, c := range corpus.Marks {
		board, _ := readItems(t, c.Items)
		for n, id := range []string{"p", "a", "b", "q", "m"} { // the order in the file, from below
			if board[id] != nil {
				board[id]["order"] = "a" + string(rune('0'+n))
			}
		}
		said := map[string]any{}
		for _, i := range Words(board) {
			for _, key := range []string{"around", "over", "near", "on", "part"} {
				if i[key] != nil {
					said[key] = i[key]
				}
			}
			if i["line"] != nil || i["order"] != nil {
				t.Errorf("%s: an agent gets what only the drawing needs", c.Name)
			}
		}
		if !same(said, c.About) {
			t.Errorf("%s: %v, not %v", c.Name, said, c.About)
		}
	}
	for _, c := range corpus.Places {
		_, list := readItems(t, c.Items)
		if got := placed(list); !reflect.DeepEqual(got, c.At) {
			t.Errorf("%s: %v, not %v", c.Name, got, c.At)
		}
	}
}

func (s *Set) agent(t *testing.T) (*Board, *Sub) {
	t.Helper()
	b, sub, _, err := s.Join(context.Background(), pageID, Chat, Sub{Device: "machine", Name: "sol", Writer: "writer-of-sol", Agent: true}, true, 0)
	must(t, err)
	return b, sub
}

func draws(t *testing.T, b *Board, sub *Sub, raw string) (*Drawn, error) {
	t.Helper()
	var ops []DrawOp
	must(t, decode([]byte(raw), &ops))
	return b.Draw(context.Background(), sub, ops, start)
}

func TestAnAgentDrawsInOneStepThatCanBeTakenBack(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	set := openSet(t, root)
	ann, _ := set.tab(t, "ann", 0)
	must(t, ann.do(`[{"id":"a","put":{"id":"a","kind":"box","at":[0,0,100,60],"order":"a1","text":"Page"}},{"id":"b","put":{"id":"b","kind":"box","at":[300,0,100,60],"order":"a2"}},{"id":"ab","put":{"id":"ab","kind":"arrow","from":"a","to":"b","order":"a3"}}]`))
	before := ann.board.now.items
	board, sub := set.agent(t)
	done, err := draws(t, board, sub, `[{"id":"new","put":{"kind":"box","text":"Asks first"}},{"id":"x","put":{"kind":"arrow","from":"a","to":"new"}},{"id":"a","set":{"text":"The page","at":[10,0]}},{"id":"b","remove":true},{"id":"ab","remove":true}]`)
	must(t, err)
	if !slices.Equal(done.Removed, []string{"b", "ab"}) || len(done.Items) != 3 {
		t.Fatal(done)
	}
	now := board.now.items
	if now["new"]["by"] != "sol" || now["new"]["color"] != "blue" || !same(now["new"]["at"], []int{190, 0, 150, 58}) {
		t.Fatal(now["new"])
	}
	if now["a"]["by"] != "ANN" || !same(now["a"]["at"], []int{10, 0, 100, 60}) || now["b"] != nil || now["ab"] != nil {
		t.Fatal(now)
	}
	// It is still known after a restart who made it and what takes it back.
	must(t, set.Close())
	set = openSet(t, root)
	defer set.Close()
	bob, joined := set.tab(t, "bob", 0)
	if len(joined.Drawn) != 1 || joined.Drawn[0].Agent != "sol" || !slices.Equal(joined.Drawn[0].Others, []string{"a", "b", "ab"}) {
		t.Fatal(joined.Drawn)
	}
	undo, err := json.Marshal(joined.Drawn[0].Undo)
	must(t, err)
	must(t, bob.do(string(undo)))
	if !same(bob.board.now.items, before) {
		t.Fatalf("%v\nis not\n%v", bob.board.now.items, before)
	}
	// An agent's own arrow goes with what it holds on to.
	board, sub = set.agent(t)
	_, err = draws(t, board, sub, `[{"id":"c","put":{"kind":"box"}},{"id":"d","put":{"kind":"box"}},{"id":"cd","put":{"kind":"arrow","from":"c","to":"d"}}]`)
	must(t, err)
	done, err = draws(t, board, sub, `[{"id":"d","remove":true}]`)
	must(t, err)
	if last := board.now.changes[len(board.now.changes)-1]; !slices.Equal(done.Removed, []string{"d", "cd"}) || last.Others != nil {
		t.Fatal(done, last)
	}
	// The same ids again, after somebody took them back.
	board, sub = set.agent(t)
	done, err = draws(t, board, sub, `[{"id":"new","put":{"kind":"note","text":"Again"}}]`)
	must(t, err)
	if len(done.Items) != 1 || board.now.items["new"]["text"] != "Again" {
		t.Fatal(done.Items)
	}
}

func TestAnAgentHearsWhatIsWrongAndNothingIsDrawn(t *testing.T) {
	set := openSet(t, filepath.Join(t.TempDir(), "data"))
	defer set.Close()
	ann, _ := set.tab(t, "ann", 0)
	must(t, ann.do(`[{"id":"a","put":{"id":"a","kind":"box","at":[0,0,100,60],"order":"a1"}},{"id":"b","put":{"id":"b","kind":"box","at":[300,0,100,60],"order":"a2"}},{"id":"ab","put":{"id":"ab","kind":"arrow","from":"a","to":"b","order":"a3"}}]`))
	board, sub := set.agent(t)
	good := `{"id":"ok","put":{"kind":"box"}},`
	for raw, words := range map[string]string{
		`[]`: "no operation",
		`[` + good + `{"id":"","put":{"kind":"box"}}]`:                              "needs an \"id\"",
		`[` + good + `{"id":"ok","set":{"text":"x"}}]`:                              "another operation",
		`[` + good + `{"id":"z","set":{"text":"x"}}]`:                               "not on the board",
		`[` + good + `{"id":"z"}]`:                                                  "needs one of",
		`[` + good + `{"id":"z","put":{"kind":"box"},"remove":true}]`:               "needs one of",
		`[` + good + `{"id":"z","put":{"kind":"circle"}}]`:                          "\"kind\" is one of",
		`[` + good + `{"id":"z","put":{"kind":"box","color":"#f00"}}]`:              "\"color\" is one of",
		`[` + good + `{"id":"z","put":{"kind":"box","at":[1.5,2]}}]`:                "whole pixels",
		`[` + good + `{"id":"z","put":{"kind":"box","at":[0,0,-1,10]}}]`:            "operation 2 (\"z\"): \"at\"",
		`[` + good + `{"id":"a","set":{"thick":0}}]`:                                "operation 2 (\"a\"): the board does not take this value of \"thick\"",
		`[` + good + `{"id":"z","put":{"kind":"box","text":5}}]`:                    "operation 2 (\"z\"): the board does not take this value of \"text\"",
		`[` + good + `{"id":"z","put":{"kind":"arrow","from":"a","to":"nowhere"}}]`: "\"nowhere\", which is not",
		`[` + good + `{"id":"z","put":{"kind":"arrow","from":"a"}}]`:                "needs \"from\" and \"to\"",
		`[` + good + `{"id":"z","put":{"kind":"picture"}}]`:                         "only a person",
		`[` + good + `{"id":"a","set":{"by":"ann"}}]`:                               "leave it out",
		`[` + good + `{"id":"a","remove":true}]`:                                    "the arrow \"ab\", which ANN drew",
		`[` + good + `{"id":"a","set":{"kind":"note"}}]`:                            "neither",
	} {
		_, err := draws(t, board, sub, raw)
		var refused *colabschema.BlockRefused
		if !errors.As(err, &refused) || !strings.Contains(refused.Reason, words) {
			t.Errorf("%s: %v", raw, err)
		}
	}
	if len(board.now.items) != 3 {
		t.Fatal("a refused file drew something")
	}
}

func TestAFreshTabCanTakeBackWhatAnAgentChangedAndThenRemoved(t *testing.T) {
	set := openSet(t, filepath.Join(t.TempDir(), "data"))
	defer set.Close()
	ann, _ := set.tab(t, "ann", 0)
	must(t, ann.do(`[{"id":"a","put":{"id":"a","kind":"box","at":[0,0,100,60],"order":"a1","text":"Mine"}},{"id":"own","put":{"id":"own","kind":"box","at":[300,0,100,60],"order":"a2"}}]`))
	must(t, ann.do(`[{"id":"own","delete":true}]`))
	board, sub := set.agent(t)
	for _, ops := range []string{
		`[{"id":"a","set":{"text":"New"}},{"id":"b","put":{"kind":"box"}}]`,
		`[{"id":"a","remove":true},{"id":"b","remove":true}]`,
	} {
		_, err := draws(t, board, sub, ops)
		must(t, err)
	}
	// Only what an Undo would bring back, and not what a person deleted.
	_, joined := set.tab(t, "bob", 0)
	if len(joined.Gone) != 2 || joined.Gone["a"]["text"] != "New" || joined.Gone["b"] == nil {
		t.Fatal(joined.Gone)
	}
	// Under the id of a person's thing the agent's would take its place for good.
	for _, id := range []string{"a", "own"} {
		_, err := draws(t, board, sub, `[{"id":"ok","put":{"kind":"box"}},{"id":"`+id+`","put":{"kind":"box"}}]`)
		var refused *colabschema.BlockRefused
		if !errors.As(err, &refused) || !strings.Contains(refused.Reason, "operation 2") || len(board.now.items) != 0 {
			t.Fatal(err, board.now.items)
		}
	}
}
