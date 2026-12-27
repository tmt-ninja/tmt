//go:build colabshare

package serve

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/test/colabpages/ownerline"
	"modernc.org/sqlite"
)

// Where the computer that shares goes down. The list of shares is written right
// after a commit or an answer, and a request follows it, so these are all places.
const (
	beforeRequest = "before a request goes out"
	afterAnswer   = "when an answer has come"
	afterCommit   = "after a commit, before the list of shares is written"
)

// downfall keeps what the disk has when the computer goes down at the chosen
// step. Whatever its process still does goes to the old folder, and no request
// of it reaches the service.
type downfall struct {
	sync.Mutex
	how        string
	left       int
	root, copy string
	at         string
	list       []byte // the list of shares at the chosen commit, until the next step
	waiting    bool
	err        error
}

// falls holds the one that is armed. The hook of a database has no other way to it.
var falls struct {
	sync.Mutex
	sync.Once
	now *downfall
}

func sharesFile(root string) string { return filepath.Join(root, "colab", "shares.json") }

func watchCommits() {
	falls.Do(func() {
		sqlite.RegisterConnectionHook(func(conn sqlite.ExecQuerierContext, dsn string) error {
			conn.(sqlite.HookRegisterer).RegisterCommitHook(func() int32 {
				falls.Lock()
				d := falls.now
				falls.Unlock()
				if d != nil && strings.Contains(dsn, d.root+"/colab/") {
					d.step(afterCommit, "a commit")
				}
				return 0
			})
			return nil
		})
	})
}

func (d *downfall) down() bool { return d.at != "" }

// step says that the process is at one of the places. down reports whether the
// computer is gone.
func (d *downfall) step(where, what string) (down bool) {
	d.Lock()
	defer d.Unlock()
	if d.waiting {
		d.late()
		return true
	}
	if d.down() {
		return true
	}
	if where != d.how {
		return false
	}
	if d.left--; d.left > 0 {
		return false
	}
	d.at = what
	if d.how == afterCommit { // which only the next step is
		d.list, d.err = os.ReadFile(sharesFile(d.root))
		d.waiting = true
		return true
	}
	d.err = copySpace(d.root, d.copy)
	return true
}

// late copies the disk with the commit and with the list as it was before it.
func (d *downfall) late() {
	d.waiting = false
	d.err = errors.Join(d.err, copySpace(d.root, d.copy), os.WriteFile(sharesFile(d.copy), d.list, 0600))
}

// killedLine lets the requests through until the computer is gone.
type killedLine struct {
	line *cutLine
	fall *downfall
}

func (l *killedLine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	what := r.Method + " " + r.URL.Path
	if l.fall != nil && l.fall.step(beforeRequest, what) {
		panic(http.ErrAbortHandler)
	}
	answer := httptest.NewRecorder()
	l.line.ServeHTTP(answer, r)
	if l.fall != nil && l.fall.step(afterAnswer, what) {
		panic(http.ErrAbortHandler)
	}
	for name, values := range answer.Header() {
		w.Header()[name] = values
	}
	w.WriteHeader(answer.Code)
	_, _ = w.Write(answer.Body.Bytes())
}

// The computer goes down in the middle of sharing a page or taking it home, at
// each of its own writes too. The next serve finds only what the disk has. The
// page is never open at both places, and nothing written in either is lost.
func TestAPageGoesAndComesHomeThoughTheComputerGoesDown(t *testing.T) {
	for name, fresh := range map[string]func(*testing.T) *ownerline.Carrier{"Native": native, "Hosted": ownerline.Hosted} {
		for _, how := range []string{beforeRequest, afterAnswer, afterCommit} {
			t.Run(name+"/"+strings.ReplaceAll(strings.ReplaceAll(how, ",", ""), " ", "-"), func(t *testing.T) { goesDown(t, fresh(t), how) })
		}
	}
}

func goesDown(t *testing.T, service *ownerline.Carrier, how string) {
	watchCommits()
	f, attach := withFiles(t)
	core, exe := f.core, f.exe
	photo := attach("plan.png", picture)
	image := func(file string) object {
		return object{"images": []any{object{"src": "colab-attachment:" + file, "alt": "Plan"}}}
	}
	f.command(t, object{"op": "insert", "id": id(12), "type": "image", "props": image(photo)})
	line := &killedLine{line: &cutLine{t: t, service: service}}
	between := httptest.NewServer(line)
	t.Cleanup(between.Close)
	_, err := shares.Change(t.Context(), f.root, func(w *shares.Workspaces) error {
		err := w.Add(shares.Workspace{Name: "home", Address: between.URL, Key: service.Key})
		w.List[0].Hosted, w.List[0].Access, w.List[0].Registration = service.Hosted, service.Access, service.Registration
		return err
	})
	must(t, err)

	// there gives the pages that the service has open or closed, also one that
	// nobody here knows.
	there := func() (live, frozen []string) {
		t.Helper()
		code, raw := ownerline.Ask(t, service.Workspace, "GET", "/owner/pages", service.Key, nil)
		var list struct{ Pages []struct{ Page string } }
		if code != 200 {
			t.Fatal(code, string(raw))
		}
		must(t, json.Unmarshal(raw, &list))
		for _, p := range list.Pages {
			switch ownerline.StateOf(t, service.Workspace, p.Page).State {
			case ownerline.Live:
				live = append(live, p.Page)
			case ownerline.Frozen:
				frozen = append(frozen, p.Page)
			}
		}
		return live, frozen
	}
	oneHome := func(at string) {
		t.Helper()
		if live, _ := there(); len(live) > 0 && !f.owner.Away.Has(id(1)) || len(live) > 1 {
			t.Fatalf("%s at %q: the page is open here and there, or twice there: %v", how, at, live)
		}
	}
	// goes does one operation, and the computer goes down at step n of it. It
	// returns where that was, or nothing if there were not so many steps.
	goes := func(n int, operation, payload string) string {
		t.Helper()
		base, err := os.MkdirTemp("", "cs-")
		must(t, err)
		t.Cleanup(func() { must(t, os.RemoveAll(base)) })
		d := &downfall{how: how, left: n, root: f.root, copy: filepath.Join(base, "data")}
		line.fall = d
		falls.Lock()
		falls.now = d
		falls.Unlock()
		_, failed := f.applySharing(t.Context(), operation, id(1), []byte(payload))
		falls.Lock()
		falls.now = nil
		falls.Unlock()
		d.Lock()
		if d.waiting {
			d.late()
		}
		at, wrong := d.at, d.err
		d.Unlock()
		must(t, wrong)
		if at == "" {
			line.fall = nil
			must(t, failed)
			return ""
		}
		f.Stop()
		must(t, <-f.done)
		line.fall = nil
		f = serveAt(t, d.copy, exe, core)
		f.remoteFiles(t)
		oneHome(at)
		return at
	}

	steps := map[string]int{}
	for n, more := 1, true; more; n++ {
		if n == 60 {
			t.Fatal("no end of the steps")
		}
		service.Workspace = service.Restart() // on a new day of a hosted one
		at := goes(n, "share.start", `{"workspace":"home"}`)
		if more = at != ""; more {
			steps["start"]++
		}
		list, err := shares.Read(f.root)
		must(t, err)
		if p, err := list.Page(id(1)); err != nil || p.State != shares.Shared {
			if _, err := f.applySharing(t.Context(), "share.start", id(1), []byte(`{"workspace":"home"}`)); err != nil {
				t.Fatalf("%s at %q: it does not start again: %v", how, at, err)
			}
		}
		oneHome(at)
		list, err = shares.Read(f.root)
		must(t, err)
		p, err := list.Page(id(1))
		must(t, err)
		agent := ownerline.OpenAgent(t, service.Workspace, p)
		file, bytesOfIt := colabmodel.NewGeneratedID(), fmt.Appendf(nil, "Picture number %d", n)
		if code, raw := ownerline.Upload(t, service.Workspace, p, p.Addresses[0], file, "new.png", bytesOfIt); code != 200 {
			t.Fatal(code, raw)
		}
		written, said, shown := fmt.Sprintf("Written there %d.", n), fmt.Sprintf(": Comment %d", n), id(1000+n)
		for tool, arguments := range map[string]object{
			"edit_blocks": {"ops": []any{object{"op": "insert", "id": id(2000 + n), "type": "paragraph", "text": written}, object{"op": "insert", "id": shown, "type": "image", "props": image(file)}}},
			"comment":     {"block": id(typedBlock), "body": fmt.Sprintf("Comment %d", n)},
		} {
			if ok, raw := ownerline.Tool(t, service.Workspace, p, agent, tool, arguments); !ok {
				t.Fatal(tool, raw)
			}
		}

		at = goes(n, "share.stop", `{}`)
		if at != "" {
			more = true
			steps["stop"]++
		}
		if _, err := f.applySharing(t.Context(), "share.stop", id(1), []byte(`{}`)); err != nil && !errors.Is(err, shares.ErrNotShared) {
			t.Fatalf("%s at %q: it does not come home: %v", how, at, err)
		}
		list, err = shares.Read(f.root)
		must(t, err)
		if len(list.Pages)+len(list.Unconfirmed) != 0 || f.owner.Away.Has(id(1)) {
			t.Fatalf("%s at %q: left on the list: %+v", how, at, list)
		}
		if live, frozen := there(); len(live)+len(frozen) != 0 {
			t.Fatalf("%s at %q: home, and the service still has %v and %v", how, at, live, frozen)
		}
		texts, comments := map[string]int{}, 0
		for _, b := range f.blocks(t) {
			texts[text(b)]++
			if strings.HasSuffix(text(b), said) {
				comments++
			}
		}
		if texts["Start."] != 1 || texts[written] != 1 || comments != 1 || n > 1 && texts[fmt.Sprintf("Mine %d.", n-1)] != 1 {
			t.Fatalf("%s at %q: not all came home once: %v", how, at, texts)
		}
		if !bytes.Equal(f.pictureIn(t, id(1), id(12)), picture) || !bytes.Equal(f.pictureIn(t, id(1), shown), bytesOfIt) {
			t.Fatalf("%s at %q: a picture is another one", how, at)
		}
		must(t, f.try(t, object{"op": "insert", "id": id(3000 + n), "type": "paragraph", "text": fmt.Sprintf("Mine %d.", n)}))
		must(t, f.try(t, object{"op": "delete", "id": shown}))
	}
	if steps["stop"] < 3 || steps["start"] < 1 {
		t.Fatal("steps:", steps)
	}
	t.Log("steps:", steps)
}
