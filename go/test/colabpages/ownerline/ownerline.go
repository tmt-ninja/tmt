// Package ownerline exercises what whoever shares asks of a share service. The
// service of this computer and the hosted one pass the same cases.
package ownerline

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

type object = map[string]any

// Carrier is a running service with nothing in it. Restart ends it at once and
// starts it with the same data. Its address may be another one then. The factory
// owns the cleanup.
type Carrier struct {
	shares.Workspace
	Restart func() shares.Workspace
	// UsedUp does the same, and the day's limits are used up then. It is nil for a
	// service that has none. Restart brings the next day.
	UsedUp func() shares.Workspace
}

// States of a page as the service tells them.
const (
	None    = "none"
	Staged  = "staged"
	Live    = "live"
	Frozen  = "frozen"
	Retired = "retired"
)

// State is the answer to GET pages/<ID>/state.
type State struct {
	State    string `json:"state"`
	Receipt  string `json:"receipt"`
	Revision uint64 `json:"revision"`
}

// Run checks a carrier with a fresh service for each case.
func Run(t *testing.T, fresh func(*testing.T) *Carrier) {
	for name, check := range map[string]func(*testing.T, *line){
		"State":     checkState,
		"Again":     checkAgain,
		"Freeze":    checkFreeze,
		"Retire":    checkRetire,
		"Read":      checkRead,
		"OtherPage": checkOtherPage,
	} {
		t.Run(name, func(t *testing.T) { check(t, &line{t: t, Carrier: fresh(t)}) })
	}
}

type line struct {
	t *testing.T
	*Carrier
}

func (l *line) restart() { l.Workspace = l.Restart() }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Ask sends a request as it is, and returns the status and the answer.
func Ask(t *testing.T, w shares.Workspace, method, path, bearer string, body []byte, header ...string) (int, []byte) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), method, w.Address+path, bytes.NewReader(body))
	must(t, err)
	r.Header.Set("Authorization", "Bearer "+bearer)
	if w.Hosted && strings.HasPrefix(path, "/owner/") {
		r.Header.Set("X-Colab-Registration", strconv.FormatUint(w.Registration, 10))
	}
	for i := 0; i < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	reply, err := http.DefaultClient.Do(r)
	must(t, err)
	defer reply.Body.Close()
	raw, err := io.ReadAll(reply.Body)
	must(t, err)
	return reply.StatusCode, raw
}

// StateOf asks for the state of a page.
func StateOf(t *testing.T, w shares.Workspace, page string) (s State) {
	t.Helper()
	code, raw := Ask(t, w, "GET", "/owner/pages/"+page+"/state", w.Key, nil)
	if code != 200 {
		t.Fatalf("state: %d %s", code, raw)
	}
	must(t, json.Unmarshal(raw, &s))
	return s
}

func (l *line) state(p shares.Page, want string) State {
	l.t.Helper()
	s := StateOf(l.t, l.Workspace, p.Remote)
	if s.State != want {
		l.t.Fatalf("the page is %+v, want %s", s, want)
	}
	return s
}

func (l *line) freeze(p shares.Page) uint64 {
	l.t.Helper()
	code, raw := Ask(l.t, l.Workspace, "POST", "/owner/pages/"+p.Remote+"/freeze", l.Key, nil)
	var out struct{ Revision uint64 }
	if code != 200 || json.Unmarshal(raw, &out) != nil || out.Revision == 0 {
		l.t.Fatalf("freeze: %d %s", code, raw)
	}
	return out.Revision
}

// refused reports whether err is a refusal of the service with one of these codes.
func refused(err error, codes ...string) bool {
	var r *shares.Refused
	if !errors.As(err, &r) {
		return false
	}
	for _, code := range codes {
		if r.Code == code {
			return true
		}
	}
	return false
}

const block, shown = "10000000-0000-4000-8000-000000000011", "10000000-0000-4000-8000-000000000021"

// larger than one piece of the hosted service
var file = bytes.Repeat([]byte("some bytes of a file. "), 40_000)

func plan(title string) (shares.Text, []shares.File) {
	return shares.Text{Title: title, Icon: "🌿", Blocks: object{
		block:                                  object{"type": "paragraph", "parent": "root", "pos": "a", "props": object{}, "text": object{"s": "Start.", "marks": []any{}}},
		"10000000-0000-4000-8000-000000000012": object{"type": "image", "parent": "root", "pos": "m", "props": object{"variant": "file", "files": []any{object{"name": "notes.txt", "href": "colab-attachment:" + shown}}}},
	}}, []shares.File{{ID: shown, Name: "notes.txt", Bytes: uint64(len(file)), Data: file}}
}

// newPage is a page with a way in for each right and each kind of client that
// the service takes.
func (l *line) newPage() shares.Page {
	l.t.Helper()
	first, err := l.FirstAddress()
	must(l.t, err)
	p := shares.Page{ID: colabmodel.NewGeneratedID(), Workspace: "home", Remote: colabmodel.NewGeneratedID(), Addresses: []shares.Address{first}}
	if !l.Hosted {
		p.Addresses = append(p.Addresses, shares.NewAddress(shares.MCP, true, "Robin"), shares.NewAddress(shares.Browser, false, ""))
	}
	return p
}

// agent is the way in that Tool takes. A hosted service has only the person.
func agent(p shares.Page) shares.Address { return p.Addresses[min(1, len(p.Addresses)-1)] }

// OpenAgent makes one more way in for Tool where the service has one for tools.
func OpenAgent(t *testing.T, w shares.Workspace, p shares.Page) shares.Address {
	t.Helper()
	if w.Hosted {
		return p.Addresses[0]
	}
	a := shares.NewAddress(shares.MCP, true, "Robin")
	must(t, w.Open(t.Context(), p, a))
	return a
}

func (l *line) publish() shares.Page {
	l.t.Helper()
	p := l.newPage()
	text, files := plan("Plan")
	must(l.t, l.Publish(l.t.Context(), p, text, files))
	return p
}

// Tool uses a tool as an agent does that has the address, or does the same as the
// person where only they come in. said is the answer, or why it was refused.
func Tool(t *testing.T, w shares.Workspace, p shares.Page, a shares.Address, tool string, arguments map[string]any) (ok bool, said string) {
	t.Helper()
	if a.Kind == shares.Person {
		return byPerson(t, w, p, tool, arguments)
	}
	url := p.URL(w, a)
	body, err := json.Marshal(object{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": object{"name": tool, "arguments": arguments}})
	must(t, err)
	code, raw := Ask(t, w, "POST", strings.TrimPrefix(url, w.Address), "", body, "Content-Type", "application/json", "Accept", "application/json, text/event-stream", "MCP-Protocol-Version", "2025-11-25")
	return code == 200 && !bytes.Contains(raw, []byte(`"isError":true`)) && bytes.Contains(raw, []byte(`"result"`)), fmt.Sprintf("%d %s", code, raw)
}

// Upload adds a file as a browser does that has the address.
func Upload(t *testing.T, w shares.Workspace, p shares.Page, a shares.Address, id, name string, data []byte) (code int, said string) {
	t.Helper()
	path := "/api/guest/" + p.Remote + "/files"
	if w.Hosted {
		sum := sha256.Sum256(data)
		code, raw := Ask(t, w, "PUT", path+"/"+id, a.Secret, data, "X-Content-SHA256", hex.EncodeToString(sum[:]), "X-Colab-Name", name)
		return code, string(raw)
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile(id, name)
	must(t, err)
	_, err = part.Write(data)
	must(t, errors.Join(err, form.Close()))
	code, raw := Ask(t, w, "POST", path, a.Secret, body.Bytes(), "Content-Type", form.FormDataContentType())
	return code, string(raw)
}

func inserted(text string) object {
	return object{"ops": []any{object{"op": "insert", "type": "paragraph", "text": text}}}
}

func checkState(t *testing.T, l *line) {
	p := l.newPage()
	l.state(p, None)
	text, files := plan("Plan")
	must(t, l.Publish(t.Context(), p, text, files))
	first := l.state(p, Live)
	if len(first.Receipt) != 64 || first.Revision != 1 {
		t.Fatalf("%+v", first)
	}
	if ok, said := Tool(t, l.Workspace, p, agent(p), "edit_blocks", inserted("More.")); !ok {
		t.Fatal(said)
	}
	l.restart()
	// The receipt is of what was published, whatever people did meanwhile.
	if now := l.state(p, Live); now.Receipt != first.Receipt || now.Revision != 2 {
		t.Fatalf("%+v, first %+v", now, first)
	}
	if at := l.freeze(p); at != 2 {
		t.Fatal(at)
	}
	l.restart()
	if now := l.state(p, Frozen); now.Receipt != first.Receipt || now.Revision != 2 {
		t.Fatalf("%+v, first %+v", now, first)
	}
	must(t, l.Drop(t.Context(), p))
	l.state(p, Retired)
	l.restart()
	l.state(p, Retired)
}

func checkAgain(t *testing.T, l *line) {
	p := l.newPage()
	text, files := plan("Plan")
	other, _ := plan("Another plan")
	for range 2 {
		must(t, l.Publish(t.Context(), p, text, files))
		before := l.state(p, Live)
		if err := l.Publish(t.Context(), p, other, files); !refused(err, "SHARE_EXISTS") {
			t.Fatal("another page under the same ID:", err)
		}
		if after := l.state(p, Live); after != before {
			t.Fatalf("%+v, before %+v", after, before)
		}
		l.restart()
	}
	// Asked again it is no error, but it opens nothing that was closed.
	l.freeze(p)
	must(t, l.Publish(t.Context(), p, text, files))
	l.state(p, Frozen)
}

func checkFreeze(t *testing.T, l *line) {
	p := l.publish()
	browser, tools := p.Addresses[0], agent(p)
	comment := object{"block": block, "body": "A comment."}
	if ok, said := Tool(t, l.Workspace, p, tools, "comment", comment); !ok {
		t.Fatal(said)
	}
	at := l.freeze(p)
	another := shares.NewAddress(shares.Browser, true, "")
	if l.Hosted {
		hash := colabpage.PersonHash("kim@example.com")
		another = shares.Address{ID: another.ID, Edit: true, Kind: shares.Person, Name: "Kim", Person: base64.RawURLEncoding.EncodeToString(hash[:])}
	}
	for range 2 {
		for tool, arguments := range map[string]object{"edit_blocks": inserted("Late."), "comment": comment} {
			if ok, said := Tool(t, l.Workspace, p, tools, tool, arguments); ok {
				t.Errorf("%s was taken: %s", tool, said)
			}
		}
		if code, said := Upload(t, l.Workspace, p, browser, colabmodel.NewGeneratedID(), "late.txt", []byte("late")); code/100 == 2 {
			t.Error("a file was taken:", code, said)
		}
		if err := l.Open(t.Context(), p, another); !refused(err, "SHARE_FROZEN") {
			t.Error("another way in was made:", err)
		}
		if again := l.freeze(p); again != at {
			t.Fatal("frozen at", at, "and then at", again)
		}
		l.restart()
	}
	home, err := l.Fetch(t.Context(), p)
	must(t, err)
	var threads []struct{ Comments []any }
	must(t, json.Unmarshal(home.Threads, &threads))
	if len(home.Blocks) != 2 || len(home.Files) != 1 || len(threads) != 1 || len(threads[0].Comments) != 1 {
		t.Fatalf("%d blocks, %d files, %d threads", len(home.Blocks), len(home.Files), len(threads))
	}
	if code, raw := Ask(t, l.Workspace, "POST", "/owner/pages/"+colabmodel.NewGeneratedID()+"/freeze", l.Key, nil); code != 404 {
		t.Fatalf("a page that is not there was frozen: %d %s", code, raw)
	}
}

func checkRetire(t *testing.T, l *line) {
	text, files := plan("Plan")
	live := l.publish()
	// Also without a way in: only frozen text is known to be the last.
	for range 2 {
		if err := l.Drop(t.Context(), live); !refused(err, "SHARE_OPEN") {
			t.Fatal("a page that is not frozen was taken away:", err)
		}
		if err := l.Retire(t.Context(), live); !refused(err, "SHARE_OPEN") {
			t.Fatal("a page that came was retired unread:", err)
		}
		l.state(live, Live)
		must(t, l.EndAll(t.Context(), live))
	}
	l.freeze(live)
	if err := l.Retire(t.Context(), live); !refused(err, "SHARE_OPEN") {
		t.Fatal("a frozen page was retired unread:", err)
	}
	l.state(live, Frozen)
	coming := l.newPage()
	for range 2 {
		must(t, l.Retire(t.Context(), coming))
		l.restart()
		l.state(coming, Retired)
		if err := l.Publish(t.Context(), coming, text, files); !refused(err, "SHARE_EXISTS") {
			t.Fatal("a retired ID was taken:", err)
		}
	}
	never, staged := l.newPage(), l.newPage()
	if code, raw := Ask(t, l.Workspace, "POST", "/owner/pages/"+staged.Remote+"/stage", l.Key, []byte(`{"receipt":"`+strings.Repeat("a", 64)+`"}`)); code != 200 {
		t.Fatalf("stage: %d %s", code, raw)
	}
	l.restart()
	l.state(staged, Staged)
	for _, p := range []shares.Page{live, never, staged} {
		for range 2 {
			must(t, l.Drop(t.Context(), p))
			l.restart()
			l.state(p, Retired)
			if err := l.Publish(t.Context(), p, text, files); !refused(err, "SHARE_EXISTS") {
				t.Fatal("a retired ID was taken again:", err)
			}
			if _, err := l.Fetch(t.Context(), p); !refused(err, "NOT_FOUND") {
				t.Fatal("a retired page was read:", err)
			}
			if ok, said := Tool(t, l.Workspace, p, agent(p), "read_page", object{}); ok {
				t.Fatal("a retired page is open:", said)
			}
		}
	}
	if there, err := l.Has(t.Context(), live); err != nil || there {
		t.Fatal("a retired page is listed", err)
	}
}

func checkRead(t *testing.T, l *line) {
	p := l.publish()
	at := l.freeze(p)
	l.restart()
	home, err := l.Fetch(t.Context(), p)
	must(t, err)
	if home.Meta.Title != "Plan" || home.Meta.Icon != "🌿" || len(home.Files) != 1 {
		t.Fatalf("%+v", home.Meta)
	}
	sum := sha256.Sum256(file)
	if f := home.Files[0]; f.ID != shown || f.Name != "notes.txt" || f.Bytes != uint64(len(file)) || f.SHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("%+v", f)
	}
	got, err := l.Download(t.Context(), p, home.Files[0])
	must(t, err)
	if !bytes.Equal(got, file) {
		t.Fatal("the file is another one")
	}
	_, raw := Ask(t, l.Workspace, "GET", "/owner/pages/"+p.Remote, l.Key, nil)
	var said struct{ Revision uint64 }
	must(t, json.Unmarshal(raw, &said))
	if said.Revision != at {
		t.Fatalf("read at revision %d, frozen at %d", said.Revision, at)
	}
}

// What is done to one page leaves the others as they are.
func checkOtherPage(t *testing.T, l *line) {
	first, second := l.publish(), l.publish()
	l.freeze(first)
	must(t, l.Drop(t.Context(), first))
	l.restart()
	l.state(second, Live)
	if ok, said := Tool(t, l.Workspace, second, agent(second), "edit_blocks", inserted("Still here.")); !ok {
		t.Fatal(said)
	}
}
