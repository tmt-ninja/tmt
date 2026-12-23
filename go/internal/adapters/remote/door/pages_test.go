package door

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/v2"
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/pairing"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func TestEmbeddedAssetsMatchSources(t *testing.T) {
	entries, err := assets.ReadDir("assets")
	if err != nil || len(entries) != 13 {
		t.Fatal(entries, err)
	}
	for _, e := range entries {
		name := e.Name()
		path := "extensions/tmt-remote/assets/" + name
		switch name {
		case "static.css":
			path = "design/browser-ui/generated/static.css"
		case "shell-current-menu.css":
			path = "design/browser-ui/src/shell-current-menu.css"
		}
		b, err := os.ReadFile("../../../../../" + path)
		if err != nil || !bytes.Equal(b, []byte(asset(name))) {
			t.Errorf("refresh %s from %s: %v", name, path, err)
		}
	}
}
func split(t *testing.T, raw string) (string, string) {
	t.Helper()
	head, body, ok := strings.Cut(raw, "\r\n\r\n")
	if !ok {
		t.Fatal("no header terminator")
	}
	for _, field := range []string{"cache-control: no-store", "x-content-type-options: nosniff"} {
		if !strings.Contains(head, field) {
			t.Error(head)
		}
	}
	return head, body
}
func TestServedBytesTypesPolicyAndSharedPresentation(t *testing.T) {
	d, s := fixture(t)
	start(t, d, s)
	for path, want := range map[string]string{"/sdk/pages.css": style, "/sdk/settings.css": settingsStyle, "/sdk/remote-v1.js": sdk, "/sdk/shell.js": shellEntry, "/sdk/pair.js": bootstrap, "/sdk/landing.js": landing, "/sdk/settings-v1.js": settingsScript} {
		h, b := split(t, exchange(t, d, request(d, "GET", path, "", ""), 200))
		mime := "text/javascript"
		if strings.HasSuffix(path, "css") {
			mime = "text/css"
		}
		if !strings.Contains(h, "content-type: "+mime+"; charset=utf-8") || b != want {
			t.Error(path, h)
		}
	}
	for _, path := range []string{"/", "/settings", "/settings/", "/remote", "/remote/", "/remote/overview", "/remote/members", "/remote/my-devices", "/remote/settings", "/digest", "/digest/", "/colab/p/abcd?open=1", "/colab/pages/abcd?read=%26tmt-session%3Dopaque", "/colab/pages/abcd?project=%5B%22Q4+plan*%28a%29%21%7E%22%5D", "/colab/p/W-116", "/remote/pair", "/read/abcd", "/p/abc", "/p/a-0", "/p/1-1", "/pair/join"} {
		status, want, policy := 200, shellPage, ShellPolicy
		switch path {
		case "/remote/pair":
			want = pairDocument
			_, rest, _ := strings.Cut(want, "<script>")
			inline, _, _ := strings.Cut(rest, "</script>")
			if !strings.Contains(inline, bootstrap) || strings.Contains(want, "__TMT_PAIR_BOOTSTRAP__") {
				t.Error("missing bootstrap")
			}
			hash := sha256.Sum256([]byte(inline))
			policy = strings.Replace(PagePolicy, "script-src 'self';", "script-src 'self' 'sha256-"+base64.StdEncoding.EncodeToString(hash[:])+"';", 1)
		case "/read/abcd", "/p/abc", "/p/a-0", "/p/1-1", "/pair/join":
			status, want, policy = 404, errorPage, PagePolicy
		}
		h, b := split(t, exchange(t, d, request(d, "GET", path, "Cookie: private=yes\r\n", ""), status))
		if !strings.Contains(h, "content-type: text/html; charset=utf-8") || !strings.Contains(h, "content-security-policy: "+policy+"\r\n") || b != want || strings.Contains(h, "set-cookie") || strings.Count(b, `rel="icon"`) != 1 || !strings.Contains(b, "data:image/svg+xml;base64,") || strings.Index(b, "<meta charset") < 0 || strings.Index(b, "<meta charset") >= 1024 {
			t.Errorf("%s %.500s", path, h)
		}
	}
	if strings.Contains(shellPage, "<h1") || !strings.Contains(pairPage, "tmt-ui-header") || !strings.Contains(errorPage, "tmt-ui-header") || !strings.Contains(style, "--") || !strings.Contains(settingsScript, "tmt-ui-") {
		t.Error("shared shell/header/styles")
	}
}
func TestRedirectsAndRetiredRoutes(t *testing.T) {
	d, s := fixture(t)
	start(t, d, s)
	// Work numbers are syntax only: an issued and a never-issued number get
	// the same 308, since the door has no page catalog to look them up in.
	for path, location := range map[string]string{"/pair?code=secret": "/remote/pair", "/p/abcd?open=%2F": "/colab/p/abcd?open=%2F", "/p/W-7": "/colab/p/W-7", "/p/w-7": "/colab/p/w-7", "/p/ZZZZZZ-999999": "/colab/p/ZZZZZZ-999999"} {
		for _, method := range []string{"HEAD", "GET"} {
			h, b := split(t, exchange(t, d, request(d, method, path, "", ""), 308))
			if b != "" || !strings.Contains(h, "location: "+location+"\r\n") || strings.Contains(h, "secret") {
				t.Error(h)
			}
		}
	}
	for _, p := range []string{"machine", "devices", "connect", "create", "join", "invites", "service", "no-such-tab", "overview/extra"} {
		h, b := split(t, exchange(t, d, request(d, "GET", "/remote/"+p, "", ""), 404))
		if b != "{}" || strings.Contains(h, "location:") {
			t.Error(h, b)
		}
	}
}
func TestMountLookupAndPublicOfferLifetime(t *testing.T) {
	d, s := fixture(t)
	service := pairing.New(remoteprotocol.NewID(), remoteprotocol.NewID(), [32]byte{}, d.Origin, nil)
	s.Pages.WithPairing(service)
	start(t, d, s)
	fields := "Origin: " + d.Origin + "\r\n"
	for _, path := range []string{"/colab", "/colab/pages/abcd?x=y", prefix + "/x/colab/", "/design", "/unknown", "/settings"} {
		_, b := split(t, exchange(t, d, request(d, "POST", "/sdk/mount", fields+jsonType, `{"path":"`+path+`"}`), 200))
		var v map[string]any
		if json.Unmarshal([]byte(b), &v) != nil || v["machineId"] != "machine" || v["windowId"] != "window" || v["address"] != d.Origin+prefix || len(v) != 5 {
			t.Fatal(b)
		}
		if strings.Contains(path, "colab") {
			if v["extension"] != "colab" || v["mount"] != prefix+"/x/colab/" {
				t.Error(b)
			}
		} else if v["extension"] != nil || v["mount"] != nil {
			t.Error(b)
		}
	}
	offer := request(d, "GET", "/sdk/pair-offer", fields, "")
	exchange(t, d, offer, 404)
	o, err := service.Open(nil)
	if err != nil {
		t.Fatal(err)
	}
	_, b := split(t, exchange(t, d, offer, 200))
	if !strings.Contains(b, o.ID) || strings.Contains(b, remoteprotocol.PairingCodeText(o.Code)) || strings.Contains(b, "code") {
		t.Fatal("unsafe descriptor")
	}
	var manual map[string]string
	if json.Unmarshal([]byte(b), &manual) != nil || len(manual) != 7 || manual["offerId"] != o.ID {
		t.Fatal("manual descriptor must contain exactly the seven SDK string fields")
	}
	service.Cancel(o.ID)
	exchange(t, d, offer, 404)
}

// The words for someone who was sent a link replace every word about pairing,
// and the script that the policy names stays as it is.
func TestTheJoinPageOfAHubSpeaksToAGuest(t *testing.T) {
	plain, hub := joinDocument(false), joinDocument(true)
	for _, body := range []string{plain, hub} {
		if !strings.Contains(body, bootstrap) || strings.Contains(body, "/sdk/shell.js") {
			t.Fatal("the bootstrap changed, or the page loads an app")
		}
	}
	if strings.Contains(plain, "data-tmt-hub") || !strings.Contains(hub, `data-tmt-hub="true"`) {
		t.Fatal("only a hub's page goes on to Colab")
	}
	_, words, _ := strings.Cut(hub, "</script>")
	for _, word := range []string{"Pair ", ">Pair<", "Pairing", "tmt remote"} {
		if strings.Contains(words, word) {
			t.Errorf("the join page still says %q", word)
		}
	}
}
