//go:build colabshare

package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/test/colabpages/ownerline"
)

// Where the line is cut, counted in requests of whoever shares.
const (
	unsent   = "the request does not arrive"
	unheard  = "the answer does not arrive"
	restarts = "the service restarts before its answer arrives"
)

// cutLine stands between a Colab and a share service. It cuts one request.
type cutLine struct {
	sync.Mutex
	t       *testing.T
	service *ownerline.Carrier
	how     string
	left    int // requests until the cut; none is below 1
	cut     string
	after   int    // answers until heard is called
	heard   func() // or nil
}

func (l *cutLine) arm(how string, at int) {
	l.Lock()
	defer l.Unlock()
	l.how, l.left, l.cut = how, at, ""
}

// was names the request that was cut, or nothing if there were not so many.
func (l *cutLine) was() string {
	l.Lock()
	defer l.Unlock()
	l.left = 0
	return l.cut
}

func (l *cutLine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l.Lock()
	defer l.Unlock()
	l.left--
	cut := l.left == 0
	if cut {
		l.cut = r.Method + " " + r.URL.Path
	}
	if cut && l.how == unsent {
		panic(http.ErrAbortHandler)
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	out, err := http.NewRequestWithContext(l.t.Context(), r.Method, l.service.Address+r.URL.Path, bytes.NewReader(body))
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	out.Header = r.Header.Clone()
	reply, err := http.DefaultClient.Do(out)
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	defer reply.Body.Close()
	answer, err := io.ReadAll(reply.Body)
	if cut && l.how == restarts {
		l.service.Workspace = l.service.Restart()
	}
	if err != nil || cut {
		panic(http.ErrAbortHandler)
	}
	for name, values := range reply.Header {
		w.Header()[name] = values
	}
	w.WriteHeader(reply.StatusCode)
	_, _ = w.Write(answer)
	if l.after--; l.after == 0 {
		l.heard()
	}
}

// asks repeats an operation as a person does who sees that it did not finish.
func (f *fixture) asks(t *testing.T, line *cutLine, operation, payload string, looks func()) object {
	t.Helper()
	var err error
	for range 3 {
		var out object
		if out, err = f.applySharing(t.Context(), operation, id(1), []byte(payload)); err == nil {
			return out
		}
		looks()
	}
	t.Fatalf("%s after a cut at %q: %v", operation, line.was(), err)
	return nil
}

func TestAPageGoesAndComesHomeThroughACutAtEachStep(t *testing.T) {
	for name, fresh := range map[string]func(*testing.T) *ownerline.Carrier{"Native": native, "Hosted": ownerline.Hosted} {
		for _, how := range []string{unsent, unheard, restarts} {
			t.Run(name+"/"+strings.ReplaceAll(how, " ", "-"), func(t *testing.T) { cutEachStep(t, fresh(t), how) })
		}
	}
}

func cutEachStep(t *testing.T, service *ownerline.Carrier, how string) {
	f, attach := withFiles(t)
	photo, notes := attach("plan.png", picture), attach("notes.txt", []byte("Notes from home"))
	image := func(file string) object {
		return object{"images": []any{object{"src": "colab-attachment:" + file, "alt": "Plan"}}}
	}
	f.command(t, object{"op": "insert", "id": id(12), "type": "image", "props": image(photo)})
	f.command(t, object{"op": "insert", "id": id(13), "type": "image", "props": fileProps(notes)})
	line := &cutLine{t: t, service: service}
	between := httptest.NewServer(line)
	t.Cleanup(between.Close)
	_, err := shares.Change(t.Context(), f.root, func(w *shares.Workspaces) error {
		err := w.Add(shares.Workspace{Name: "home", Address: between.URL, Key: service.Key})
		// Add takes a hosted one at https only.
		w.List[0].Hosted, w.List[0].Access, w.List[0].Registration = service.Hosted, service.Access, service.Registration
		return err
	})
	must(t, err)

	remote := func() string {
		list, err := shares.Read(f.root)
		must(t, err)
		if p, err := list.Page(id(1)); err == nil {
			return p.Remote
		}
		return ""
	}
	// Whatever was cut, people never write in both places.
	last := ""
	oneHome := func() {
		t.Helper()
		if now := remote(); now != "" {
			last = now
		}
		if last != "" && !f.owner.Away.Has(id(1)) {
			if s := ownerline.StateOf(t, service.Workspace, last); s.State == ownerline.Live {
				t.Fatalf("%s at %q: the page is open here and there", how, line.was())
			}
		}
	}

	said, steps := []string{}, 0
	for n, startsCut, stopsCut := 1, true, true; startsCut || stopsCut; n++ {
		if n == 40 {
			t.Fatal("no end of the steps")
		}
		service.Workspace = service.Restart() // on a new day of a hosted one
		line.arm(how, n)
		started := f.asks(t, line, "share.start", `{"workspace":"home"}`, oneHome)
		if started["share"].(object)["shared"] == nil {
			t.Fatalf("%s at %q: it says that it began, and the page is not shared", how, line.was())
		}
		if startsCut = line.was() != ""; startsCut {
			steps++
		}
		oneHome()
		list, err := shares.Read(f.root)
		must(t, err)
		p, err := list.Page(id(1))
		must(t, err)
		agent := ownerline.OpenAgent(t, service.Workspace, p)

		file, bytesOfIt := colabmodel.NewGeneratedID(), fmt.Appendf(nil, "Picture number %d", n)
		if code, raw := ownerline.Upload(t, service.Workspace, p, p.Addresses[0], file, "new.png", bytesOfIt); code != 200 {
			t.Fatal(code, raw)
		}
		new, line1 := id(1000+n), fmt.Sprintf("Written there %d.", n)
		for tool, arguments := range map[string]object{
			"edit_blocks": {"ops": []any{object{"op": "insert", "id": id(2000 + n), "type": "paragraph", "text": line1}, object{"op": "insert", "id": new, "type": "image", "props": image(file)}}},
			"comment":     {"block": id(typedBlock), "body": fmt.Sprintf("Comment %d", n)},
		} {
			if ok, raw := ownerline.Tool(t, service.Workspace, p, agent, tool, arguments); !ok {
				t.Fatal(tool, raw)
			}
		}
		said = append(said, line1)

		line.arm(how, n)
		stopped := f.asks(t, line, "share.stop", `{}`, oneHome)
		cut := line.was()
		if stopsCut = cut != ""; stopsCut {
			steps++
		}
		if stopped["saved"] != nil || stopped["share"].(object)["shared"] != nil {
			t.Fatalf("%s at %q: %v", how, cut, stopped)
		}
		if stopped["undeleted"] == true {
			// All is home and open. The copy there is closed, until it is asked for again.
			if s := ownerline.StateOf(t, service.Workspace, p.Remote); s.State != ownerline.Frozen && s.State != ownerline.Retired {
				t.Fatalf("%s at %q: open here, and there it is %+v", how, cut, s)
			}
			if again := f.asks(t, line, "share.stop", `{}`, oneHome); again["undeleted"] != nil {
				t.Fatal(again)
			}
		}
		if s := ownerline.StateOf(t, service.Workspace, p.Remote); s.State != ownerline.Retired {
			t.Fatalf("%s at %q: home, and there it is %+v", how, cut, s)
		}
		blocks, texts := f.blocks(t), map[string]int{}
		for _, b := range blocks {
			texts[text(b)]++
		}
		for i, want := range said {
			if texts[want] != 1 {
				t.Fatalf("%s at %q: %q is here %d times", how, cut, want, texts[want])
			}
			comments := 0
			for has, times := range texts {
				if strings.HasSuffix(has, fmt.Sprintf(": Comment %d", i+1)) {
					comments += times
				}
			}
			if comments != 1 {
				t.Fatalf("%s at %q: comment %d is here %d times", how, cut, i+1, comments)
			}
		}
		if !bytes.Equal(f.pictureIn(t, id(1), id(12)), picture) || !bytes.Equal(f.pictureIn(t, id(1), new), bytesOfIt) {
			t.Fatalf("%s at %q: a picture is another one", how, cut)
		}
		raw, err := json.Marshal(blocks[id(13)])
		must(t, err)
		if !bytes.Contains(raw, []byte(notes)) {
			t.Fatalf("%s at %q: the file is gone: %s", how, cut, raw)
		}
		must(t, f.try(t, object{"op": "insert", "id": id(3000 + n), "type": "paragraph", "text": "Mine again."}))
		// It would go out next time, as one more request of a hosted service.
		must(t, f.try(t, object{"op": "delete", "id": new}))
	}
	pages, err := service.Has(t.Context(), shares.Page{Remote: last})
	must(t, err)
	if pages || steps < 4 || !slices.Contains(said, "Written there 1.") {
		t.Fatal("cuts:", steps, "still listed:", pages)
	}
	t.Log("cuts:", steps)
}

// A start was cut off before the page was there. The next one fails here, and the
// line is cut while the service is told never to take the page.
func TestAStartThatFailsAgainKeepsThePageOnTheList(t *testing.T) {
	for name, fresh := range map[string]func(*testing.T) *ownerline.Carrier{"Native": native, "Hosted": ownerline.Hosted} {
		for _, how := range []string{unsent, unheard, restarts} {
			t.Run(name+"/"+strings.ReplaceAll(how, " ", "-"), func(t *testing.T) { failsAgain(t, fresh(t), how, false) })
		}
		t.Run(name+"/cancelled", func(t *testing.T) { failsAgain(t, fresh(t), unheard, true) })
	}
}

func failsAgain(t *testing.T, service *ownerline.Carrier, how string, cancelled bool) {
	f, _ := withFiles(t)
	f.manage(t, "page.archive", object{"pageId": id(1)}) // so it cannot go out again
	line := &cutLine{t: t, service: service}
	between := httptest.NewServer(line)
	t.Cleanup(between.Close)
	_, err := shares.Change(t.Context(), f.root, func(w *shares.Workspaces) error {
		err := w.Add(shares.Workspace{Name: "home", Address: between.URL, Key: service.Key})
		w.List[0].Hosted, w.List[0].Access, w.List[0].Registration = service.Hosted, service.Access, service.Registration
		return err
	})
	must(t, err)
	cuts := 0
	for n := 1; ; n++ {
		if n == 20 {
			t.Fatal("no end of the steps")
		}
		first, err := service.FirstAddress()
		must(t, err)
		p := shares.Page{ID: id(1), Workspace: "home", Remote: colabmodel.NewGeneratedID(), State: shares.Starting, Addresses: []shares.Address{first}, By: first.Name}
		must(t, f.keep(t.Context(), p))
		f.owner.Away.Set(id(1), true)

		ctx, cancel := context.WithCancel(t.Context())
		var stopped atomic.Bool
		if cancelled {
			line.arm("", 0)
			line.Lock()
			line.after, line.heard = n, func() { stopped.Store(true); cancel() }
			line.Unlock()
		} else {
			line.arm(how, n)
		}
		_, err = f.applySharing(ctx, "share.start", id(1), []byte(`{"workspace":"home"}`))
		cancel()
		if err == nil {
			t.Fatal("it started")
		}
		cut := line.was() != "" || stopped.Load()
		line.Lock()
		line.after = 0
		line.Unlock()
		list, err := shares.Read(f.root)
		must(t, err)
		at := ownerline.StateOf(t, service.Workspace, p.Remote)
		switch now, gone := list.Page(id(1)); {
		case gone != nil && at.State != ownerline.Retired:
			t.Fatalf("%s, request %d: off the list, and there it is %+v", how, n, at)
		case gone == nil && (now.Remote != p.Remote || !f.owner.Away.Has(id(1))):
			t.Fatalf("%s, request %d: %+v", how, n, now)
		case gone == nil:
			if _, err := f.applySharing(t.Context(), "share.stop", id(1), []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			if at = ownerline.StateOf(t, service.Workspace, p.Remote); at.State != ownerline.Retired {
				t.Fatalf("%s, request %d: stopped, and there it is %+v", how, n, at)
			}
		}
		if f.owner.Away.Has(id(1)) {
			t.Fatal("the page stays closed")
		}
		if !cut {
			break
		}
		cuts++
	}
	if cuts < 4 { // reach, state, state, delete
		t.Fatal("cuts:", cuts)
	}
}

// A page came through, and this computer did not hear of it. People can write in
// it already, so it comes home whole, whatever is asked next and wherever that is
// cut.
func TestAPageThatWasStillBeingSharedComesHomeWithItsChanges(t *testing.T) {
	for name, fresh := range map[string]func(*testing.T) *ownerline.Carrier{"Native": native, "Hosted": ownerline.Hosted} {
		for next, asked := range map[string][]string{"retry": {"share.start", "share.stop"}, "stop": {"share.stop"}} {
			t.Run(name+"/"+next, func(t *testing.T) { stillStarting(t, fresh(t), asked) })
		}
	}
}

func stillStarting(t *testing.T, service *ownerline.Carrier, asked []string) {
	f, _ := withFiles(t)
	line := &cutLine{t: t, service: service}
	between := httptest.NewServer(line)
	t.Cleanup(between.Close)
	_, err := shares.Change(t.Context(), f.root, func(w *shares.Workspaces) error {
		err := w.Add(shares.Workspace{Name: "home", Address: between.URL, Key: service.Key})
		w.List[0].Hosted, w.List[0].Access, w.List[0].Registration = service.Hosted, service.Access, service.Registration
		return err
	})
	must(t, err)
	payload := map[string]string{"share.start": `{"workspace":"home"}`, "share.stop": `{}`}
	steps := 0
	for n := 1; ; n++ {
		if n == 20 {
			t.Fatal("no end of the steps")
		}
		service.Workspace = service.Restart()
		first, err := service.FirstAddress()
		must(t, err)
		p := shares.Page{ID: id(1), Workspace: "home", Remote: colabmodel.NewGeneratedID(), State: shares.Starting, Addresses: []shares.Address{first}, By: first.Name}
		must(t, f.keep(t.Context(), p))
		f.owner.Away.Set(id(1), true)
		must(t, service.Publish(t.Context(), p, shares.Text{Title: "Plan", Blocks: f.blocks(t)}, nil))
		agent := ownerline.OpenAgent(t, service.Workspace, p)
		written, said := fmt.Sprintf("Written there %d.", n), fmt.Sprintf("Comment %d", n)
		for tool, arguments := range map[string]object{
			"edit_blocks": {"ops": []any{object{"op": "insert", "id": id(2000 + n), "type": "paragraph", "text": written}}},
			"comment":     {"block": id(typedBlock), "body": said},
		} {
			if ok, raw := ownerline.Tool(t, service.Workspace, p, agent, tool, arguments); !ok {
				t.Fatal(tool, raw)
			}
		}
		line.arm(unheard, n)
		for _, operation := range asked {
			f.asks(t, line, operation, payload[operation], func() {
				if at := ownerline.StateOf(t, service.Workspace, p.Remote); at.State == ownerline.Live && !f.owner.Away.Has(id(1)) {
					t.Fatalf("at %q: the page is open here and there", line.was())
				}
			})
		}
		cut := line.was()
		texts := []string{}
		for _, b := range f.blocks(t) {
			texts = append(texts, text(b))
		}
		if !slices.Contains(texts, written) || !slices.ContainsFunc(texts, func(s string) bool { return strings.HasSuffix(s, ": "+said) }) {
			t.Fatalf("at %q: not all came home: %q", cut, texts)
		}
		if f.owner.Away.Has(id(1)) {
			t.Fatalf("at %q: the page stays closed", cut)
		}
		if cut == "" {
			break
		}
		steps++
		if _, err := f.applySharing(t.Context(), "share.stop", id(1), []byte(`{}`)); err != nil && !errors.Is(err, shares.ErrNotShared) {
			t.Fatal(err) // the copy of a deletion that was cut
		}
	}
	if steps < 5 { // state, freeze, end, fetch, delete
		t.Fatal("cuts:", steps)
	}
}

// The page arrives after the service said that it is not there, and before it is
// told never to take it. It may be on its way home by then.
func TestAPageThatArrivesLateIsNotDeletedUnread(t *testing.T) {
	for name, fresh := range map[string]func(*testing.T) *ownerline.Carrier{"Native": native, "Hosted": ownerline.Hosted} {
		for _, frozen := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/frozen=%t", name, frozen), func(t *testing.T) { arrivesLate(t, fresh(t), frozen) })
		}
	}
}

func arrivesLate(t *testing.T, service *ownerline.Carrier, frozen bool) {
	f, _ := withFiles(t)
	line := &cutLine{t: t, service: service}
	between := httptest.NewServer(line)
	t.Cleanup(between.Close)
	_, err := shares.Change(t.Context(), f.root, func(w *shares.Workspaces) error {
		err := w.Add(shares.Workspace{Name: "home", Address: between.URL, Key: service.Key})
		w.List[0].Hosted, w.List[0].Access, w.List[0].Registration = service.Hosted, service.Access, service.Registration
		return err
	})
	must(t, err)
	first, err := service.FirstAddress()
	must(t, err)
	p := shares.Page{ID: id(1), Workspace: "home", Remote: colabmodel.NewGeneratedID(), State: shares.Starting, Addresses: []shares.Address{first}, By: first.Name}
	must(t, f.keep(t.Context(), p))
	f.owner.Away.Set(id(1), true)
	sent := shares.Text{Title: "Plan", Blocks: f.blocks(t)}
	line.after, line.heard = 1, func() {
		must(t, service.Publish(t.Context(), p, sent, nil))
		agent := ownerline.OpenAgent(t, service.Workspace, p)
		edit := object{"ops": []any{object{"op": "insert", "id": id(2000), "type": "paragraph", "text": "Written there."}}}
		if ok, raw := ownerline.Tool(t, service.Workspace, p, agent, "edit_blocks", edit); !ok {
			t.Error(raw)
		}
		if ok, raw := ownerline.Tool(t, service.Workspace, p, agent, "comment", object{"block": id(typedBlock), "body": "Said there."}); !ok {
			t.Error(raw)
		}
		if frozen {
			_, err := service.Freeze(t.Context(), p)
			must(t, err)
		}
	}
	if _, err := f.applySharing(t.Context(), "share.stop", id(1), []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	texts := []string{}
	for _, b := range f.blocks(t) {
		texts = append(texts, text(b))
	}
	if !slices.Contains(texts, "Written there.") || !slices.ContainsFunc(texts, func(s string) bool { return strings.HasSuffix(s, ": Said there.") }) {
		t.Fatalf("not all came home: %q", texts)
	}
}
