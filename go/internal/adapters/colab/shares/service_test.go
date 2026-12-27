package shares

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	localPage  = "10000000-0000-4000-8000-000000000001"
	remotePage = "10000000-0000-4000-8000-000000000002"
	fileID     = "30000000-0000-4000-8000-000000000001"
)

func served(t *testing.T, answer http.HandlerFunc) Workspace {
	t.Helper()
	s := httptest.NewServer(answer)
	t.Cleanup(s.Close)
	return Workspace{Name: "home", Address: s.URL, Key: key}
}

func TestAPageGoesOutWithItsFilesAndHashesOnly(t *testing.T) {
	p := Page{ID: localPage, Workspace: "home", Remote: remotePage, Addresses: []Address{NewAddress(Browser, true, ""), NewAddress(MCP, false, "Robin")}}
	var sent, noted string
	w := served(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/owner/pages/"+remotePage+"/stage" {
			raw, _ := io.ReadAll(r.Body)
			noted = string(raw)
			_, _ = io.WriteString(w, `{"state":"staged"}`)
			return
		}
		if r.Method != "POST" || r.URL.Path != "/owner/pages/"+remotePage || r.Header.Get("Authorization") != "Bearer "+key {
			t.Error(r.Method, r.URL, r.Header)
		}
		form, err := r.MultipartReader()
		if err != nil {
			t.Error(err)
			return
		}
		part, _ := form.NextPart()
		raw, _ := io.ReadAll(part)
		sent = string(raw)
		if part.FormName() != "page" {
			t.Error(part.FormName())
		}
		part, err = form.NextPart()
		if err != nil {
			t.Error(err)
			return
		}
		raw, _ = io.ReadAll(part)
		if part.FormName() != fileID || part.FileName() != `a "b" 圖.png` || string(raw) != "bytes" {
			t.Error(part.FormName(), part.FileName(), string(raw))
		}
		w.WriteHeader(http.StatusNoContent)
	})
	if err := w.Publish(t.Context(), p, Text{Title: "Plan", Blocks: map[string]any{}}, []File{{ID: fileID, Name: `a "b" 圖.png`, Data: []byte("bytes")}}); err != nil {
		t.Fatal(err)
	}
	var page struct {
		Title     string
		Addresses []struct {
			Hash, Kind, Name string
			Edit             bool
		}
	}
	if err := json.Unmarshal([]byte(sent), &page); err != nil || page.Title != "Plan" || len(page.Addresses) != 2 || page.Addresses[1].Name != "Robin" || !page.Addresses[0].Edit || page.Addresses[1].Edit {
		t.Fatal(sent, err)
	}
	if noted != `{"receipt":"`+HashOf([]byte(sent))+`"}` { // before anything of the page
		t.Fatal(noted)
	}
	for i, a := range p.Addresses {
		secret, _ := base64.RawURLEncoding.DecodeString(a.Secret)
		sum := sha256.Sum256(secret)
		if len(secret) != 32 || strings.Contains(sent, a.Secret) || page.Addresses[i].Hash != base64.RawURLEncoding.EncodeToString(sum[:]) {
			t.Fatal(sent)
		}
	}
	if u := p.URL(w, p.Addresses[0]); u != w.Address+"/"+remotePage+"#"+p.Addresses[0].Secret {
		t.Fatal(u)
	}
	if u := p.URL(w, p.Addresses[1]); u != w.Address+"/mcp/"+remotePage+"/"+p.Addresses[1].Secret {
		t.Fatal(u)
	}
}

func TestARefusalIsNotASilence(t *testing.T) {
	status, body := http.StatusConflict, `{"code":"SHARE_EXISTS"}`
	w := served(t, func(w http.ResponseWriter, r *http.Request) {
		if status == http.StatusFound {
			w.Header().Set("Location", "http://192.0.2.1/")
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	})
	p := Page{Remote: remotePage}
	var refused *Refused
	if err := w.EndAll(t.Context(), p); !errors.As(err, &refused) || refused.Code != "SHARE_EXISTS" || errors.Is(err, ErrUnreachable) {
		t.Fatal(err)
	}
	// Another program on the port, or one that sends the key elsewhere.
	for _, status = range []int{http.StatusNotFound, http.StatusFound} {
		body = "<html>"
		if err := w.EndAll(t.Context(), p); !errors.Is(err, ErrUnreachable) || errors.As(err, &refused) && refused.Status == status {
			t.Fatal(status, err)
		}
	}
	if err := (Workspace{Name: "home", Address: "http://127.0.0.1:1", Key: key}).Reach(t.Context()); !errors.Is(err, ErrUnreachable) || strings.Contains(err.Error(), key) {
		t.Fatal(err)
	}
}

func TestAPageAndItsFilesComeHomeWhole(t *testing.T) {
	data := "bytes"
	w := served(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/owner/pages/"+remotePage {
			_, _ = io.WriteString(w, `{"meta":{"title":"Plan"},"blocks":{"b":{"pos":1}},"threads":[],"replies":[],"files":[{"id":"`+fileID+`","name":"a.png","bytes":5,"sha256":"277089d91c0bdf4f2e6862ba7e4a07605119431f5d13f726dd352b06f1b206a9"}]}`)
			return
		}
		_, _ = io.WriteString(w, data)
	})
	home, err := w.Fetch(t.Context(), Page{Remote: remotePage})
	if err != nil || home.Meta.Title != "Plan" || len(home.Files) != 1 || home.Blocks["b"].(map[string]any)["pos"] != json.Number("1") {
		t.Fatal(home, err)
	}
	if got, err := w.Download(t.Context(), Page{Remote: remotePage}, home.Files[0]); err != nil || string(got) != data {
		t.Fatal(string(got), err)
	}
	data = "byt"
	if _, err = w.Download(t.Context(), Page{Remote: remotePage}, home.Files[0]); !errors.Is(err, ErrUnreachable) {
		t.Fatal(err)
	}
}

func TestAWorkspaceStaysWhileAPageIsThere(t *testing.T) {
	w := Workspaces{List: []Workspace{{Name: "home", Address: "http://127.0.0.1:1", Key: key}}, Default: "home"}
	w.Put(Page{ID: localPage, Workspace: "home", State: Starting})
	w.Put(Page{ID: localPage, Workspace: "home", State: Shared})
	if p, err := w.Page(localPage); err != nil || p.State != Shared || len(w.Pages) != 1 {
		t.Fatal(w.Pages, err)
	}
	if err := w.Remove("home"); !errors.Is(err, ErrInUse) {
		t.Fatal(err)
	}
	for _, state := range []string{Shared, AtHome} { // the service may still have a copy
		p := Page{ID: localPage, Workspace: "home", Remote: remotePage, State: state}
		w.Leave(p)
		if _, err := w.Page(localPage); !errors.Is(err, ErrNotShared) {
			t.Fatal(err)
		}
		if err := w.Remove("home"); !errors.Is(err, ErrInUse) || len(w.List) != 1 || len(w.Earlier(localPage)) != 1 {
			t.Fatal(state, w, err)
		}
		w.Confirm(p)
	}
	// A person leaves one copy there. Another one, of which nobody told them, keeps it.
	w.Leave(Page{ID: localPage, Workspace: "home", Remote: remotePage})
	w.Leave(Page{ID: localPage, Workspace: "home", Remote: "another"})
	left := Left{Page: localPage, Workspace: "home", Remote: remotePage}
	if err := w.Remove("home", left); !errors.Is(err, ErrInUse) || len(w.Left) != 0 {
		t.Fatal(w, err)
	}
	w.Confirm(Page{Remote: "another"})
	gone := w
	if err := gone.Remove("home", left, Left{Page: localPage, Remote: "another"}); err != nil || len(gone.LeftOf(localPage)) != 1 || len(gone.Unconfirmed) != 0 {
		t.Fatal(gone, err)
	}
	gone.Clear(localPage)
	if len(gone.Left) != 0 {
		t.Fatal(gone.Left)
	}
	w = Workspaces{List: []Workspace{{Name: "home", Address: "http://127.0.0.1:1", Key: key}}, Default: "home"}
	if err := w.Remove("home"); err != nil {
		t.Fatal(w, err)
	}
}

func TestAServiceIsOpenOrShutOnlyByItsOwnWord(t *testing.T) {
	for _, one := range []struct {
		status       int
		body         string
		known, shuts bool
	}{
		{503, `{"code":"SHARE_CLOSED"}`, true, true},
		{403, `{"code":"SIGN_IN"}`, true, false},
		{403, `{"code":"SHARE_CLOSED"}`, false, false},
		{503, `{"code":"UNAVAILABLE"}`, false, false},
		{429, `{"code":"BUSY"}`, false, false},
		{403, `{"code":"SHARE_DOOR"}`, false, false},
		{200, `{"code":"SIGN_IN"}`, false, false},
		{403, `not a refusal of the service`, false, false},
	} {
		w := served(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(one.status)
			_, _ = io.WriteString(w, one.body)
		})
		w.Hosted, w.Access = true, &Access{}
		if shut, err := w.GuestsRefused(t.Context()); (err == nil) != one.known || shut != one.shuts {
			t.Errorf("%d %s: %v %v", one.status, one.body, shut, err)
		}
	}
	for publishing, want := range map[string]error{"open": nil, "daily": nil, "closed": ErrClosed, "": ErrUnreachable, "soon": ErrUnreachable} {
		w := served(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+key || r.URL.Path != "/owner/pages" {
				t.Error(r.URL, r.Header)
			}
			_, _ = io.WriteString(w, `{"version":1,"pages":[],"publishing":"`+publishing+`"}`)
		})
		w.Hosted, w.Access = true, &Access{}
		if err := w.Opened(t.Context()); !errors.Is(err, want) || (want == nil) != (err == nil) {
			t.Errorf("%q: %v", publishing, err)
		}
	}
}
