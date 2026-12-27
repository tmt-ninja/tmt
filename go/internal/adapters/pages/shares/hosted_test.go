package shares

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// hosted is a service as far as a publication goes: it keeps files, and the
// page once they are all there.
type hosted struct {
	Workspace
	sync.Mutex // held while a request is handled
	asked      []string
	publishing string
	pageBytes  int
	files      map[string]string // hash by ID
	page       string
	silent     string // does what this request asks, and does not answer it
}

func hostedService(t *testing.T) *hosted {
	h := &hosted{publishing: `"publishing":"open"`, pageBytes: 4 << 20, files: map[string]string{}}
	h.Workspace = served(t, func(w http.ResponseWriter, r *http.Request) {
		h.Lock()
		defer h.Unlock()
		body, _ := io.ReadAll(r.Body)
		asked := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/owner/")
		h.asked = append(h.asked, asked)
		if r.Header.Get("Authorization") != "Bearer "+key || r.Header.Get("X-Colab-Registration") != "3" {
			t.Error(r.Header)
		}
		status, code := 204, ""
		switch file, isFile := strings.CutPrefix(asked, "PUT pages/"+remotePage+"/files/"); {
		case asked == "GET pages":
			limits, _ := json.Marshal(map[string]int{"pageBytes": h.pageBytes, "files": 2, "fileBytes": 8})
			_, _ = io.WriteString(w, `{"version":1,"pages":[],"limits":`+string(limits)+`,`+h.publishing+`}`)
			return
		case strings.HasPrefix(asked, "POST pages/"+remotePage+"/stage"), asked == "GET pages/"+remotePage+"/state":
			at := Standing{State: "staged"}
			if h.page != "" {
				at = Standing{State: "live", Receipt: HashOf([]byte(h.page)), Revision: 7}
			}
			if r.Method == "POST" && h.page != "" && !strings.Contains(string(body), at.Receipt) {
				status, code = 409, "SHARE_EXISTS"
				break
			}
			_ = json.NewEncoder(w).Encode(at)
			return
		case isFile && h.page != "":
			status, code = 409, "SHARE_EXISTS"
		case isFile:
			sum := sha256.Sum256(body)
			if h.files[file] = r.Header.Get("X-Content-SHA256"); h.files[file] != hex.EncodeToString(sum[:]) {
				t.Error("the hash is of something else")
			}
		case asked == "POST pages/"+remotePage && (h.page == "" || h.page == string(body)):
			h.page = string(body)
		default:
			status, code = 409, "SHARE_EXISTS"
		}
		if h.silent == asked {
			h.silent = ""
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(status)
		if code != "" {
			_, _ = io.WriteString(w, `{"code":"`+code+`"}`)
		}
	})
	h.Hosted, h.Registration = true, 3
	return h
}

// publish returns once the handler is done with what it notes, also where it gave
// no answer: a connection that just ends orders nothing for the race detector.
func (h *hosted) publish(t *testing.T, p Page, text Text, files []File) error {
	t.Helper()
	err := h.Publish(t.Context(), p, text, files)
	h.Lock()
	defer h.Unlock()
	return err
}

var (
	plan  = Text{Title: "Plan", Blocks: map[string]any{fileID: map[string]any{"text": "a < b"}}}
	other = strings.Replace(fileID, "3", "4", 1)
)

func TestAHostedPageGoesOutInPieces(t *testing.T) {
	p := Page{Remote: remotePage, Addresses: []Address{{ID: other, Edit: true, Kind: Person, Name: "Robin", Person: key}}}
	files := []File{{ID: fileID, Name: "a.png", Data: []byte("bytes")}, {ID: other, Name: "b.png", Data: []byte("more")}}
	state := "GET pages/" + remotePage + "/state"
	stage := "POST pages/" + remotePage + "/stage"
	whole := []string{"GET pages", stage, "PUT pages/" + remotePage + "/files/" + fileID, "PUT pages/" + remotePage + "/files/" + other, "POST pages/" + remotePage}
	for _, silent := range append([]string{""}, whole[2:]...) {
		h := hostedService(t)
		h.silent = silent
		err := h.publish(t, p, plan, files)
		if silent == whole[len(whole)-1] { // the page is there, and says so
			if err != nil || !slices.Equal(h.asked, append(slices.Clone(whole), state)) {
				t.Fatal(silent, err, h.asked)
			}
			h.asked = nil
			if err = h.publish(t, p, plan, files); err != nil || !slices.Equal(h.asked, whole[:2]) {
				t.Fatal("again:", err, h.asked)
			}
			h.asked = whole
		} else if silent != "" {
			if !errors.Is(err, ErrUnreachable) || h.asked[len(h.asked)-1] != silent {
				t.Fatal(silent, err, h.asked)
			}
			h.asked = nil
			err = h.publish(t, p, plan, files) // nothing is known, so all of it again
		}
		if err != nil || !slices.Equal(h.asked, whole) {
			t.Fatal(silent, err, h.asked)
		}
		var sent struct {
			Files []struct {
				ID, Name, SHA256 string
				Bytes            int
			}
		}
		if err = json.Unmarshal([]byte(h.page), &sent); err != nil || len(sent.Files) != 2 || !strings.Contains(h.page, "a < b") {
			t.Fatal(h.page, err)
		}
		for i, f := range sent.Files {
			if f.ID != files[i].ID || f.Name != files[i].Name || f.Bytes != len(files[i].Data) || f.SHA256 != h.files[f.ID] {
				t.Fatal(f)
			}
		}
		if !strings.Contains(h.page, `"hash":"`+key+`","id":"`+other+`","kind":"person","name":"Robin"`) {
			t.Fatal("the page is not for the person: " + h.page)
		}
		// Something else is under this ID.
		var refused *Refused
		if err = h.publish(t, p, Text{Title: "Other", Blocks: plan.Blocks}, files); !errors.As(err, &refused) || refused.Code != "SHARE_EXISTS" {
			t.Fatal(err)
		}
	}
}

func TestAHostedServiceIsAskedBeforeAnythingIsSent(t *testing.T) {
	small := []File{{ID: fileID, Data: []byte("bytes")}}
	until := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		publishing string
		pageBytes  int
		files      []File
		right      func(error) bool
	}{
		"daily":  {`"publishing":"daily","until":"2026-12-26T00:00:00Z"`, 4 << 20, small, func(err error) bool { d := (*Daily)(nil); return errors.As(err, &d) && d.Until.Equal(until) }},
		"closed": {`"publishing":"closed"`, 4 << 20, small, func(err error) bool { return errors.Is(err, ErrClosed) }},
		"local":  {`"replies":[]`, 4 << 20, small, func(err error) bool { return errors.Is(err, ErrUnreachable) }},
		"text": {`"publishing":"open"`, 100, small, func(err error) bool {
			l := (*TooLarge)(nil)
			return errors.As(err, &l) && l.What == TextBytes && l.Most == 100 && l.Has > 100
		}},
		"files": {`"publishing":"open"`, 4 << 20, slices.Repeat(small, 3), func(err error) bool {
			l := (*TooLarge)(nil)
			return errors.As(err, &l) && *l == TooLarge{FileCount, 3, 2}
		}},
		"file": {`"publishing":"open"`, 4 << 20, []File{{ID: fileID, Data: []byte("123456789")}}, func(err error) bool {
			l := (*TooLarge)(nil)
			return errors.As(err, &l) && *l == TooLarge{FileBytes, 9, 8}
		}},
	} {
		h := hostedService(t)
		h.publishing, h.pageBytes = c.publishing, c.pageBytes
		if err := h.publish(t, Page{Remote: remotePage}, plan, c.files); !c.right(err) || !slices.Equal(h.asked, []string{"GET pages"}) {
			t.Error(name, err, h.asked)
		}
	}
}

func TestAHostedFileComesHomeAsItWas(t *testing.T) {
	w := served(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "bytes") })
	w.Hosted = true
	sum := sha256.Sum256([]byte("bytes"))
	for hash, right := range map[string]bool{hex.EncodeToString(sum[:]): true, strings.Repeat("0", 64): false, "": false} {
		if _, err := w.Download(t.Context(), Page{Remote: remotePage}, File{ID: fileID, Bytes: 5, SHA256: hash}); (err == nil) != right {
			t.Error(hash, err)
		}
	}
}

func TestAHostedWorkspaceIsOneHTTPSHost(t *testing.T) {
	for address, want := range map[string]string{
		"https://Pages.example.workers.dev/": "https://pages.example.workers.dev", "http://pages.example.dev": "", "https://a:b@pages.example.dev": "",
		"https://pages.example.dev/x": "", "https://pages.example.dev?x": "", "https://pages.example.dev:8443": "", "https://": "", "http://127.0.0.1:7444": "",
	} {
		var w Workspaces
		err := w.Add(Workspace{Name: "home", Address: address, Key: key, Hosted: true})
		if want == "" && !errors.Is(err, ErrAddress) || want != "" && (err != nil || w.List[0].Address != want) {
			t.Error(address, err)
		}
	}
	if err := new(Workspaces).Add(Workspace{Name: "home", Address: "https://pages.example.dev", Key: key}); !errors.Is(err, ErrAddress) {
		t.Error(err)
	}
}

func TestAHostedPageIsForWhoSignsIn(t *testing.T) {
	w := Workspace{Address: "https://pages.example.dev", Hosted: true}
	for _, access := range []*Access{nil, {}, {Name: "Robin"}, {Person: key}} {
		w.Access = access
		if _, err := w.FirstAddress(); !errors.Is(err, ErrNoPerson) {
			t.Error(access, err)
		}
	}
	w.Access = &Access{Person: key, Name: "Robin"}
	a, err := w.FirstAddress()
	if err != nil || a.Kind != Person || a.Secret != "" || a.Name != "Robin" || !a.Edit || a.hash() != key {
		t.Fatal(a, err)
	}
	if u := (Page{Remote: remotePage}).URL(w, a); u != "https://pages.example.dev/"+remotePage {
		t.Error(u)
	}
}

func TestARefusalSaysWhenToAskAgain(t *testing.T) {
	w := served(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"code":"SHARE_DAILY_LIMIT"}`)
	})
	var refused *Refused
	p := Page{Remote: remotePage}
	if err := w.Open(t.Context(), p, NewAddress(Browser, true, "")); !errors.As(err, &refused) || time.Until(refused.Until).Round(time.Minute) != time.Hour {
		t.Fatal(err)
	}
	// What ends or comes home is not refused for good: nobody knows what was done.
	for name, ask := range map[string]func() error{
		"end":      func() error { return w.End(t.Context(), p, remotePage) },
		"end all":  func() error { return w.EndAll(t.Context(), p) },
		"fetch":    func() error { _, err := w.Fetch(t.Context(), p); return err },
		"download": func() error { _, err := w.Download(t.Context(), p, File{ID: remotePage}); return err },
		"drop":     func() error { return w.Drop(t.Context(), p) },
		"retire":   func() error { return w.Retire(t.Context(), p) },
	} {
		if err := ask(); !errors.Is(err, ErrUnreachable) || errors.Is(err, ErrDaily) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestEverySecretIsItsOwn(t *testing.T) {
	seen := map[string]bool{}
	for range 200 {
		for _, text := range []string{NewKey(), NewAddress(Browser, true, "").Secret, NewAddress(MCP, true, "Robin").Secret} {
			raw, err := base64.RawURLEncoding.DecodeString(text)
			if err != nil || len(raw) != 32 || seen[text] {
				t.Fatalf("not 256 bits of its own: %d bytes, %v", len(raw), err)
			}
			seen[text] = true
		}
	}
}

// A hosted service lists a page that did not answer it by its ID alone. That says
// nothing about its addresses, and least of all that they have ended.
func TestAPageThatDoesNotAnswerIsNotTakenForAnEndedOne(t *testing.T) {
	addresses := ``
	w := served(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"version":1,"pages":[{"page":"`+remotePage+`"`+addresses+`}]}`)
	})
	w.Hosted = true
	p := Page{Remote: remotePage}
	if open, err := w.Addresses(t.Context(), p); !errors.Is(err, ErrUnreachable) {
		t.Fatal(open, err)
	}
	if there, err := w.Has(t.Context(), p); err != nil || !there {
		t.Fatal(there, err)
	}
	addresses = `,"addresses":[]`
	if open, err := w.Addresses(t.Context(), p); err != nil || len(open) != 0 {
		t.Fatal(open, err)
	}
}
