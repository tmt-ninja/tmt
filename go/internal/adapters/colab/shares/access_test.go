package shares

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

// behindAccess is the empty Worker with a stand-in for Cloudflare Access before
// it. open lets everybody through, and still stops every live connection.
type behindAccess struct {
	open, still bool
	says        string // whom the Worker takes this computer for
}

func (b *behindAccess) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	live := r.Header.Get("Upgrade") == "websocket"
	if r.UserAgent() != "tmt-colab" {
		http.Error(w, "error code: 1010", http.StatusForbidden)
		return
	}
	in := r.Header.Get("CF-Access-Client-Id") == "id.access" && r.Header.Get("CF-Access-Client-Secret") == "the-secret"
	switch {
	case !in && !b.open:
		w.Header().Set("Location", "https://team.cloudflareaccess.com/cdn-cgi/access/login/x")
		w.WriteHeader(http.StatusFound)
	case live && b.still:
		w.WriteHeader(http.StatusForbidden)
	case !in:
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"code":"SIGN_IN"}`)
	case live:
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		_ = c.Write(r.Context(), websocket.MessageText, []byte(b.says+" proof"))
		_ = c.Close(websocket.StatusNormalClosure, "")
	default:
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"code":"SHARE_DOOR"}`)
	}
}

func TestAnAddressCountsAsClosedOnlyWhenAccessAnswersStrangers(t *testing.T) {
	for name, c := range map[string]struct {
		behindAccess
		secret         string
		fenced, enters error
	}{
		"closed":                        {behindAccess{says: "owner"}, "the-secret", nil, nil},
		"open to everybody":             {behindAccess{says: "owner", open: true}, "the-secret", ErrOpen, nil},
		"no live connection":            {behindAccess{says: "owner", still: true}, "the-secret", nil, ErrNoSocket},
		"a wrong token":                 {behindAccess{says: "owner"}, "another", nil, ErrAccess},
		"a wrong token, and it is open": {behindAccess{says: "owner", open: true}, "another", ErrOpen, ErrAccess},
		"the agents' token":             {behindAccess{says: "agent"}, "the-secret", nil, ErrAccess},
	} {
		w := served(t, c.ServeHTTP)
		w.Access = &Access{Team: "team.cloudflareaccess.com", Client: "id.access", Secret: c.secret}
		if err := w.Fenced(t.Context()); !errors.Is(err, c.fenced) || c.fenced == nil && err != nil {
			t.Errorf("%s: fenced: %v", name, err)
		}
		if err := w.Enters(t.Context(), "proof"); !errors.Is(err, c.enters) || c.enters == nil && err != nil {
			t.Errorf("%s: enters: %v", name, err)
		}
	}
	elsewhere := served(t, (&behindAccess{says: "owner"}).ServeHTTP)
	elsewhere.Access = &Access{Team: "team.cloudflareaccess.com", Client: "id.access", Secret: "the-secret"}
	for _, proof := range []string{"", "another"} {
		if err := elsewhere.Enters(t.Context(), proof); !errors.Is(err, ErrAnother) {
			t.Errorf("%q: %v", proof, err)
		}
	}
	// A plain no, or another team's sign-in, is not proof of this Access.
	for _, to := range []string{"", "https://other.cloudflareaccess.com/login"} {
		w := served(t, func(w http.ResponseWriter, _ *http.Request) {
			if w.Header().Set("Location", to); to == "" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.WriteHeader(http.StatusFound)
		})
		w.Access = &Access{Team: "team.cloudflareaccess.com"}
		if err := w.Fenced(t.Context()); !errors.Is(err, ErrUnreachable) {
			t.Errorf("%q: %v", to, err)
		}
	}
	// Something else, or nothing, proves neither.
	w := served(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	w.Access = &Access{Team: "team.cloudflareaccess.com"}
	if err := errors.Join(w.Fenced(t.Context())); !errors.Is(err, ErrUnreachable) {
		t.Error(err)
	}
	if err := w.Enters(t.Context(), "proof"); !errors.Is(err, ErrUnreachable) {
		t.Error(err)
	}
}

func TestTheServiceTokenGoesBesideTheKeyAndARefusalLeavesTheEndOpen(t *testing.T) {
	in := true
	w := served(t, func(w http.ResponseWriter, r *http.Request) {
		h := r.Header
		if h.Get("Authorization") != "Bearer "+key || h.Get("CF-Access-Client-Id") != "id.access" || h.Get("CF-Access-Client-Secret") != "the-secret" || strings.Contains(r.URL.String(), "secret") {
			t.Errorf("%s %v", r.URL, h)
		}
		if !in {
			w.Header().Set("Location", "https://team.cloudflareaccess.com/login")
			w.WriteHeader(http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	w.Access = &Access{Team: "team.cloudflareaccess.com", Client: "id.access", Secret: "the-secret"}
	p := Page{Remote: remotePage}
	if err := w.EndAll(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	in = false
	if err := w.EndAll(t.Context(), p); !errors.Is(err, ErrUnreachable) || !errors.Is(err, ErrAccess) {
		t.Fatal(err)
	}
}
