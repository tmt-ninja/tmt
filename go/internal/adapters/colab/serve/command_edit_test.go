package serve

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// longPage makes a page of n paragraphs, id(100) and on.
func longPage(t *testing.T, s *Server, key string, n int) string {
	t.Helper()
	blocks := object{}
	for i := range n {
		blocks[id(100+i)] = object{"type": "paragraph", "parent": "root", "pos": fmt.Sprintf("V%05dV", i), "props": object{}, "text": object{"s": fmt.Sprint("Words ", i), "marks": []any{}}}
	}
	must(t, s.owner.Create(t.Context(), key, s.local, object{"html": "", "meta": object{"title": "Page", "pageType": "blocks"}, "blocks": blocks}))
	return key
}

func rewrite(n int, set string) object {
	return object{"op": "text", "id": id(100 + n), "base": fmt.Sprint("Words ", n), "set": set}
}

func lockBlocks(t *testing.T, s *Server, page, agent string, blocks ...any) string {
	t.Helper()
	v, err := s.owner.Read(t.Context(), page)
	must(t, err)
	lock := id(900 + len(v.EditLocks()))
	records, err := v.LockRecords(s.local.ID, nil, object{"id": agent, "name": "One"}, object{"blocks": blocks}, lock)
	must(t, err)
	p, err := s.owner.PrepareOwn(t.Context(), v, s.local, id(800+len(v.EditLocks())), records)
	must(t, err)
	_, _, err = s.owner.Commit(t.Context(), p)
	must(t, err)
	return lock
}

// Twelve commands that wait at one moment are signed by one write-back, on a
// small page and on a large one.
func TestCommandsThatWaitShareOneWriteBack(t *testing.T) {
	withPageStore(t)
	f := start(t)
	for n, size := range []int{30, 600} {
		key := longPage(t, f.Server, id(40+n), size)
		const commands = 12 // the listener has room for them
		answers := make([]*CommandEdited, commands)
		failures := make([]error, commands)
		turn := &commandTurn{}
		f.commandEdits.Store(key, turn)
		begun, end := make(chan struct{}), make(chan struct{})
		release := sync.OnceFunc(func() { close(end) })
		defer release()
		var done sync.WaitGroup
		done.Go(func() { turn.Do(&waitingEdit{}, func([]*waitingEdit) { close(begun); <-end }) })
		<-begun
		for i := range commands {
			done.Go(func() {
				answers[i], failures[i] = EditBlocks(t.Context(), f.root, CommandEdit{Page: key, Agent: fmt.Sprint("agent-", i), Ops: []any{rewrite(i, fmt.Sprint("New ", i))}})
			})
		}
		for start := time.Now(); turn.Waiting() < commands; time.Sleep(5 * time.Millisecond) {
			if time.Since(start) > 20*time.Second {
				t.Fatal("the commands do not wait")
			}
		}
		release()
		done.Wait()
		entries := map[string]bool{}
		for i, answer := range answers {
			if failures[i] != nil || answer == nil {
				t.Fatalf("%d blocks, command %d: %v %v", size, i, answer, failures[i])
			}
			if answer.Outcome.Status != "committed" || len(answer.Receipt.Ops) != 1 || answer.Receipt.Ops[0]["id"] != id(100+i) || answer.Outcome.Position == nil {
				t.Errorf("command %d: %+v", i, answer)
				continue
			}
			entries[fmt.Sprint(answer.Outcome.Position.Seq)] = true
		}
		shown := words(t, f.owner, key)
		for i := range commands {
			if strings.Count(shown, fmt.Sprintf("\"New %d\"", i)) != 1 {
				t.Errorf("%d blocks: change %d is not on the page once", size, i)
			}
		}
		if len(entries) != 1 {
			t.Errorf("%d blocks: %d write-backs", size, len(entries))
		}
	}
}

func waitingFor(key string, ctx *testing.T, edits ...CommandEdit) []*waitingEdit {
	var all []*waitingEdit
	for _, edit := range edits {
		edit.Page = key
		all = append(all, &waitingEdit{ctx: ctx.Context(), edit: edit})
	}
	return all
}

// Each answer of one turn carries a revision that the next command can expect,
// a refused change leaves the others stored, and the locks are released.
func TestAChangeIsRefusedAlone(t *testing.T) {
	withPageStore(t)
	f := start(t)
	key := longPage(t, f.Server, id(40), 30)
	lock := lockBlocks(t, f.Server, key, id(70), id(101))
	all := waitingFor(key, t,
		CommandEdit{Ops: []any{rewrite(0, "A person")}},
		CommandEdit{Ops: []any{rewrite(1, "Holds the lock")}, NeedsLock: true, Holder: id(70), Agent: "One"},
		CommandEdit{Ops: []any{rewrite(2, "Holds none")}, NeedsLock: true, Holder: id(71), Agent: "Two"},
		CommandEdit{Ops: []any{rewrite(2, "Unnamed")}, NeedsLock: true},
		CommandEdit{Ops: []any{object{"op": "delete", "id": id(999)}}},
		CommandEdit{Ops: []any{rewrite(3, "First of two"), object{"op": "delete", "id": id(999)}}},
		CommandEdit{Ops: []any{rewrite(4, "After the refused ones")}},
	)
	f.editTogether(&commandTurn{}, all)
	for i, taken := range []bool{true, true, false, false, false, false, true} {
		if all[i].out.Taken != taken {
			t.Errorf("change %d: taken %v", i, all[i].out.Taken)
		}
	}
	v, err := f.owner.Read(t.Context(), key)
	must(t, err)
	shown := string(wire(t, v.Content["blocks"]))
	for text, want := range map[string]bool{"A person": true, "Holds the lock": true, "Holds none": false, "Unnamed": false, "First of two": false, "After the refused ones": true} {
		if strings.Contains(shown, text) != want {
			t.Errorf("%q on the page: %v", text, !want)
		}
	}
	if out := all[1].out; len(out.Release) != 1 || out.Release[0] != lock || out.Released == "" {
		t.Errorf("release: %+v", out)
	}
	for _, one := range v.EditLocks() {
		if one["released"] != true {
			t.Errorf("left: %v", one)
		}
	}
	for _, i := range []int{0, 1, 6} {
		if got := all[i].out.Outcome.Revision; got == "" || got != v.Revision {
			t.Errorf("change %d says revision %q, the page has %q", i, got, v.Revision)
		}
	}
}

// Every one of twenty answers can be the --expected-revision of a next edit.
func TestTheAnswersRevisionCanBeExpected(t *testing.T) {
	withPageStore(t)
	f := start(t)
	for i := range 20 {
		key := longPage(t, f.Server, id(200+i), 20)
		var edits []CommandEdit
		for n := range 20 {
			edits = append(edits, CommandEdit{Ops: []any{rewrite(n, "New")}})
		}
		all := waitingFor(key, t, edits...)
		f.editTogether(&commandTurn{}, all)
		expected := all[i].out.Outcome.Revision
		out, err := Edit(t.Context(), f.root, f.exe, key, id(700+i), func(v *page.View) (colabdecoder.ContentEdit, error) {
			if v.Revision != expected {
				return colabdecoder.ContentEdit{}, colabstore.ErrConflict
			}
			return colabdecoder.ContentEdit{Structured: object{"kind": "title", "action": "page.title", "body": object{"title": "Next"}}}, nil
		})
		if err != nil || out.Status != "committed" {
			t.Errorf("answer %d: %v %v", i, out, err)
		}
	}
}

// What a command changed is on the disk before its history is signed.
func TestAStoredCommandEditOutlivesAStop(t *testing.T) {
	withPageStore(t)
	root, exe := privateRoot(t)
	s, err := openOwner(t.Context(), root, exe, false)
	must(t, err)
	key := longPage(t, s, id(40), 30)
	stored, err := s.storeEdits(t.Context(), key, &commandTurn{}, waitingFor(key, t, CommandEdit{Ops: []any{rewrite(0, "Before the stop")}}))
	must(t, err)
	if len(stored) != 1 || !s.owner.Pages.IsUnwritten(key) {
		t.Fatal("not stored, or already written back")
	}
	must(t, s.release())
	s, err = openOwner(t.Context(), root, exe, false)
	must(t, err)
	defer s.release()
	if s.owner.Pages.IsUnwritten(key) || !strings.Contains(words(t, s.owner, key), "Before the stop") {
		t.Fatal("the change is lost")
	}
}

// Nothing is done without the page store, and only this machine can ask.
func TestCommandEditsAreLocal(t *testing.T) {
	f := start(t)
	key := longPage(t, f.Server, id(40), 3)
	edit := CommandEdit{Version: 1, Page: key, Ops: []any{rewrite(0, "New")}}
	if done, err := EditBlocks(t.Context(), f.root, edit); (done != nil) != (f.owner.Pages != nil) || err != nil {
		t.Fatal(done, err)
	}
	body, err := json.Marshal(edit)
	must(t, err)
	for path, body := range map[string][]byte{commandEditPath: body, commandLockPath: []byte("{}"), boardCommandPath: []byte("{}")} {
		for _, header := range []string{"Tmt-Device-Context", "Tmt-Mount", "Origin"} {
			r, err := http.NewRequestWithContext(t.Context(), "POST", "http://localhost"+path, strings.NewReader(string(body)))
			must(t, err)
			r.Header.Set(header, `{"owner":true}`)
			resp, err := f.client.Do(r)
			must(t, err)
			resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Errorf("%s %s: %d", path, header, resp.StatusCode)
			}
		}
	}
	if _, err := EditBlocks(t.Context(), filepath.Join(t.TempDir(), "none"), edit); err != nil {
		t.Error("without a serve the command goes on by itself:", err)
	}
}

// A visitor's door has no such path.
func TestAVisitorCannotEditAsACommand(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	r := httptest.NewRequestWithContext(t.Context(), "POST", commandEditPath, strings.NewReader("{}"))
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code < 400 || w.Code >= 500 {
		t.Fatal(w.Code, w.Body)
	}
}

// A full listener is busy, not away.
func TestAFullListenerIsAskedAgain(t *testing.T) {
	f := start(t)
	var held []net.Conn
	for range 40 {
		c, err := net.Dial("unix", f.Path)
		must(t, err)
		defer c.Close()
		held = append(held, c)
	}
	// An answer before the request would be lost, and with it whether anything
	// was done.
	early := held[len(held)-1]
	early.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if n, err := early.Read(make([]byte, 1)); n != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("answered before the request", n, err)
	}
	early.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprint(early, "POST / HTTP/1.1\r\nHost: colab\r\nContent-Length: 2\r\n\r\n{}")
	if line, err := bufio.NewReader(early).ReadString('\n'); err != nil || !strings.Contains(line, " 429 ") {
		t.Fatal(line, err)
	}
	time.AfterFunc(300*time.Millisecond, func() {
		for _, c := range held {
			c.Close()
		}
	})
	if code, _, err := Post(t.Context(), f.root, settlePath, []byte(`{}`)); err != nil || code == http.StatusTooManyRequests {
		t.Fatal(code, err)
	}
}

// Agents that lock at one moment all get their lock. One whose blocks were
// taken since it read the page gets none, and reads again.
func TestAgentsLockTogether(t *testing.T) {
	f := start(t)
	key := longPage(t, f.Server, id(40), 30)
	taken := lockBlocks(t, f.Server, key, id(70), id(101))
	ask := func(agent int, seen []string, blocks ...string) *waitingLock {
		return &waitingLock{ctx: t.Context(), lock: CommandLock{Page: key, Holder: id(agent), Name: "Agent", Seen: seen, Blocks: blocks}}
	}
	all := []*waitingLock{
		ask(71, nil, id(102)),
		ask(72, nil, id(101)),             // locked
		ask(73, []string{taken}, id(101)), // locked, and its agent is gone
		ask(74, nil, id(102), id(103)),    // the first one has it
		ask(75, nil, id(104)),
		ask(76, nil, id(999)), // no such block
		ask(71, nil, id(105)), // again: its new lock takes the place of the old one
	}
	f.lockTogether(all)
	for i, want := range []bool{true, false, true, false, true, false, true} {
		if all[i].out.Taken != want {
			t.Errorf("lock %d: taken %v", i, !want)
		}
	}
	v, err := f.owner.Read(t.Context(), key)
	must(t, err)
	live := map[any]object{}
	for _, lock := range v.EditLocks() {
		if lock["released"] == false {
			live[lock["holder"].(object)["id"]] = lock
		}
	}
	if len(live) != 4 || live[id(71)]["lockId"] != all[6].out.Lock || live[id(75)]["lockId"] != all[4].out.Lock || all[4].out.Revision != v.Revision {
		t.Error(live)
	}
}

// A command that comes while a turn stores does not wait for a write-back of
// its own.
func TestALateCommandJoinsTheTurn(t *testing.T) {
	withPageStore(t)
	f := start(t)
	key := longPage(t, f.Server, id(40), 30)
	ask := func(n int) *waitingEdit {
		return &waitingEdit{ctx: t.Context(), edit: CommandEdit{Page: key, Agent: "One", Ops: []any{rewrite(n, fmt.Sprint("New ", n))}}}
	}
	turn, first, late := &commandTurn{}, ask(0), ask(1)
	var done sync.WaitGroup
	turn.Do(first, func(all []*waitingEdit) {
		done.Go(func() { turn.Do(late, func([]*waitingEdit) { t.Error("it had a turn of its own") }) })
		for start := time.Now(); turn.Waiting() == 0 && time.Since(start) < 20*time.Second; {
			time.Sleep(time.Millisecond)
		}
		f.editTogether(turn, all)
	})
	done.Wait()
	if !first.out.Taken || !late.out.Taken || first.out.Outcome.Position == nil || first.out.Outcome.Revision != late.out.Outcome.Revision {
		t.Error(first.out, late.out)
	}
	if shown := words(t, f.owner, key); !strings.Contains(shown, `"New 0"`) || !strings.Contains(shown, `"New 1"`) {
		t.Error("a change is not on the page")
	}
}
