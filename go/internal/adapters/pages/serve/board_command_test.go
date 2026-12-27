package serve

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/boardowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// asksAgent signs a message of a device to an agent, as its tab does.
func (f *fixture) asksAgent(t *testing.T, w page.Writer, n int, thread, agent string) {
	t.Helper()
	framed := func(fields ...string) (out []byte) {
		for _, field := range fields {
			out = append(binary.BigEndian.AppendUint32(out, uint32(len(field))), field...)
		}
		return out
	}
	final := []byte("Please draw it")
	hash := sha256.Sum256(final)
	messages := append(binary.BigEndian.AppendUint32(nil, 1), framed(id(n+1))...)
	input := framed("tmt-colab-send-v1", "1", f.Space(), id(1), thread, string(messages), id(90), agent, id(n), string(hash[:]), w.ID, "1", "none", "1000", "2000")
	text := base64.RawURLEncoding.EncodeToString
	var value object
	must(t, json.Unmarshal(wire(t, object{"version": 1, "kind": "ask", "agentName": "sol", "deviceName": "Laptop", "signed": object{
		"operationId": id(n), "senderDevice": w.ID, "input": text(input), "signature": text(ed25519.Sign(ed25519.NewKeyFromSeed(w.Seed[:]), input)), "finalBytes": text(final)}}), &value))
	f.commitPage(t, func(v *page.View) (*page.Publication, error) {
		return f.owner.PrepareOwn(t.Context(), v, w, colabmodel.NewGeneratedID(), []page.Record{{Root: "intents", Key: id(n), Value: value}})
	})
}

func refusedWith(t *testing.T, err error, code string) {
	t.Helper()
	var refused *colabschema.BlockRefused
	if !errors.As(err, &refused) || refused.Code != code {
		t.Fatalf("%v, not %s", err, code)
	}
}

func TestAnAgentDrawsOnTheBoardOfAMessageToIt(t *testing.T) {
	f := boardFixture(t)
	sol, thread := id(31), id(77)
	tab := f.boardTab(t, 4)
	tab.joinBoard("chat", id(41), "0")
	tab.draws("chat", 1, boxNamed("a"))
	tab.sees()
	command := func(board, agent string, ops ...boardowner.DrawOp) (*BoardShown, error) {
		ask := BoardCommand{Page: id(1), Board: board, Agent: agent, Draw: ops}
		if agent != "" {
			ask.Name = "sol"
		}
		return AskBoard(t.Context(), f.root, ask)
	}
	add := boardowner.DrawOp{ID: "b", Put: map[string]any{"kind": "box", "text": "Ship <it>"}}
	arrow := boardowner.DrawOp{ID: "ab", Put: map[string]any{"kind": "arrow", "from": "a", "to": "b"}}
	for _, ops := range [][]boardowner.DrawOp{nil, {add}} {
		_, err := command("chat", sol, ops...)
		refusedWith(t, err, "COLAB_NOT_ASKED")
	}
	// A message in a comment opens that comment's board alone.
	f.startThread(t, otherDevice, thread)
	f.asksAgent(t, otherDevice, 80, thread, sol)
	empty, err := command(thread, sol)
	if err != nil {
		t.Fatal(err)
	}
	// A program gets lists, never null.
	if raw, _ := json.Marshal(empty); string(raw) != `{"revision":0,"items":[],"visitorItems":[],"removed":[]}` {
		t.Fatal(string(raw))
	}
	_, err = command("chat", sol)
	refusedWith(t, err, "COLAB_NOT_ASKED")
	_, err = command(id(78), sol)
	refusedWith(t, err, "COLAB_THREAD_GONE")

	f.comment(t, otherDevice, 60)
	f.register(t, 5)
	bob := f.boardTab(t, 5)
	f.asksAgent(t, otherDevice, 82, otherDevice.ID, sol) // Chat is this device's thread
	shown, err := command("chat", sol, add, arrow)
	if err != nil || len(shown.Items) != 2 || shown.Items[0]["by"] != "sol" || shown.Items[0]["text"] != "Ship <it>" {
		t.Fatal(shown, err)
	}
	// A tab that has the board closed hears of it, and gets what takes it back.
	if told := bob.next("board-drawn"); told["board"] != "chat" || told["agent"] != "sol" {
		t.Fatal(told)
	}
	var got struct {
		Drawn []struct {
			Agent     string
			Ops, Undo []object
		}
	}
	bob.put("board-join", object{"board": "chat", "writer": id(51), "fresh": true, "from": "0"})
	bob.whole("board-joined", &got)
	if len(got.Drawn) != 1 || got.Drawn[0].Agent != "sol" || len(got.Drawn[0].Ops) != 2 || len(got.Drawn[0].Undo) != 2 {
		t.Fatalf("%+v", got)
	}
	// Once more, and as a person who runs the command.
	if _, err = command("chat", sol, boardowner.DrawOp{ID: "b", Set: map[string]any{"text": "Ship"}}); err != nil {
		t.Fatal(err)
	}
	if shown, err = command("chat", ""); err != nil || len(shown.Items) != 3 {
		t.Fatal(shown, err)
	}
	_, err = command("chat", sol, boardowner.DrawOp{ID: "c", Put: map[string]any{"kind": "circle"}})
	refusedWith(t, err, "COLAB_INVALID")

	f.resolves(t, otherDevice, thread, id(61), true, nil)
	_, err = command(thread, sol, add)
	refusedWith(t, err, "COLAB_THREAD_RESOLVED")
	if _, err = command(thread, sol); err != nil {
		t.Fatal("a resolved thread's board is not seen:", err)
	}
}

func TestOnlyThisMachineAsksForABoardCommand(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	w := httptest.NewRecorder()
	body := fmt.Sprintf(`{"version":1,"pageId":%q,"board":"chat"}`, id(1))
	s.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "POST", boardCommandPath, strings.NewReader(body)))
	if w.Code < 400 || w.Code >= 500 {
		t.Fatal(w.Code, w.Body)
	}
}

func TestWhatVisitorsDrewIsApart(t *testing.T) {
	shown := inWords([]map[string]any{{"id": "a"}, {"id": "b", "guest": true}})
	if len(shown.Items) != 1 || len(shown.VisitorItems) != 1 || shown.VisitorItems[0]["id"] != "b" {
		t.Fatal(shown)
	}
}

func TestTheCommandsUseTheBoardThatAPageKeeps(t *testing.T) {
	f := boardFixture(t)
	sol := id(31)
	ann := f.boardTab(t, 4)
	ann.joinBoard("chat", id(41), "0")
	ann.draws("chat", 1, boxNamed("a"))
	ann.sees()
	f.comment(t, otherDevice, 60)
	f.asksAgent(t, otherDevice, 82, otherDevice.ID, sol)
	f.keepAs(t, 9, id(1), "chat")
	f.register(t, 5)
	bob := f.boardTabOn(t, 5, id(9))
	command := func(n int, agent, item string) (*BoardShown, error) {
		ask := BoardCommand{Page: id(n), Board: "chat", Agent: agent}
		if agent != "" {
			ask.Name = "sol"
		}
		if item != "" {
			ask.Draw = []boardowner.DrawOp{{ID: item, Put: map[string]any{"kind": "box"}}}
		}
		return AskBoard(t.Context(), f.root, ask)
	}
	// It was asked in the old conversation, and the tabs of the page hear of it, too.
	_, err := command(1, sol, "b")
	must(t, err)
	if told := bob.next("board-drawn"); told["board"] != "chat" || told["agent"] != "sol" {
		t.Fatal(told)
	}
	_, err = command(9, sol, "c")
	refusedWith(t, err, "COLAB_NOT_ASKED")
	_, err = command(9, "", "c")
	must(t, err)
	for _, n := range []int{1, 9} {
		if shown, err := command(n, "", ""); err != nil || len(shown.Items) != 3 {
			t.Fatal(n, shown, err)
		}
	}
	f.managePage(t, id(9), "page.archive", object{"pageId": id(9)})
	_, err = command(1, sol, "d")
	refusedWith(t, err, "COLAB_PAGE_ARCHIVED")
	// A page that only says that it keeps the board has none.
	f.keepsBoard(t, 8, id(1))
	_, err = command(8, "", "")
	refusedWith(t, err, "COLAB_STATE_MISSING")
}
