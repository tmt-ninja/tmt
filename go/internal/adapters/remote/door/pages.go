package door

import (
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/pairing"
)

// assets are the served browser files. Each is a byte copy of its source
// (see assetSources in the tests), so a remote-client or design rebuild
// cannot drift from what the door serves.
//
//go:embed assets
var assets embed.FS

func asset(name string) string {
	data, err := assets.ReadFile("assets/" + name)
	if err != nil {
		panic(err)
	}
	return string(data)
}

var (
	sdk            = asset("remote-v1.js")
	bootstrap      = asset("pair.js")
	pairPage       = asset("pair.html")
	landing        = asset("landing.js")
	shellEntry     = asset("shell.js")
	shellPage      = asset("shell.html")
	errorPage      = asset("error.html")
	settingsScript = asset("settings-v1.js")
	settingsStyle  = asset("settings.css")
	// style is the checked shared presentation plus Remote-owned layout.
	style = asset("static.css") + "\n" + asset("shell-current-menu.css") + "\n" + asset("pages.css") + "\n" + asset("tmt-settings.css")
	// pairDocument inlines the bootstrap, whose exact bytes erase the
	// fragment before any subresource is parsed; its hash joins the policy.
	pairDocument, pairPolicy = func() (string, string) {
		body := strings.Replace(pairPage, "__TMT_PAIR_BOOTSTRAP__", bootstrap, 1)
		_, after, ok := strings.Cut(body, "<script>")
		inline, _, closed := strings.Cut(after, "</script>")
		if !ok || !closed {
			panic("pair bootstrap")
		}
		hash := sha256.Sum256([]byte(inline))
		return body, strings.Replace(PagePolicy, "script-src 'self';", "script-src 'self' 'sha256-"+base64.StdEncoding.EncodeToString(hash[:])+"';", 1)
	}()
)

// joinDocument is the pairing page of a network entry, which has no app to go
// to. On a hub it speaks to someone who was sent a link, and leads to Colab.
func joinDocument(hub bool) string {
	body := strings.Replace(pairDocument, `<script type="module" src="/sdk/shell.js"></script>`, "", 1)
	if !hub {
		return body
	}
	return strings.NewReplacer(
		`data-tmt-page="pair"`, `data-tmt-page="pair" data-tmt-hub="true"`,
		"Pair this browser · TMT", "Join · TMT",
		"Remote · Pair a browser", "Join with this browser",
		">Pair a browser<", ">tmt<",
		"Browser pairing", "Invitation",
		"Pair this browser with tmt remote", "Join with this browser",
		`tmt-ui-action-label">Pair<`, `tmt-ui-action-label">Join<`,
		"Pairing is unavailable until a pairing link is ready.", "Checking your invitation…",
	).Replace(body)
}

const (
	// PagePolicy runs only the same-origin SDK module and talks only to
	// this door.
	PagePolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src data:; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	// ShellPolicy is the page policy plus only what the Colab route needs in
	// the same document: same-origin images, its fold worker and its
	// renderer frame. It loads no fonts.
	ShellPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; connect-src 'self'; worker-src 'self'; frame-src 'self'; base-uri 'none'; form-action 'none'; object-src 'none'; frame-ancestors 'none'"
	// mountBodyBytes bounds a /sdk/mount body: one page path.
	mountBodyBytes = 2048
)

// Pages serves the one TMT web app document at every app route, the pairing
// page, page refusals and their assets, outside the route prefix. None of
// them carries authority.
type Pages struct {
	pairing                     *pairing.Service
	origin, machineID, windowID string
	// address is the door origin plus the route prefix.
	address string
}

// NewPages serves pages for this door origin and run identity.
func NewPages(origin, machineID, windowID, prefix string) *Pages {
	return &Pages{origin: origin, machineID: machineID, windowID: windowID, address: origin + prefix}
}

// WithPairing lets /sdk/pair-offer describe the open offer.
func (p *Pages) WithPairing(s *pairing.Service) *Pages { p.pairing = s; return p }

func legacyPair(path string) bool { return path == "/pair" || strings.HasPrefix(path, "/pair?") }

// PageServes reports the paths Pages answers, served or refused.
func PageServes(path string) bool {
	path, _, _ = strings.Cut(path, "?")
	return AppRoute(path) || path == "/remote/pair" || path == "/p" || strings.HasPrefix(path, "/p/") || legacyPair(path) ||
		strings.HasPrefix(path, "/remote/pair/") || strings.HasPrefix(path, "/pair/") || ShortRoute(path) || strings.HasPrefix(path, "/sdk/")
}

func foreign(r *http.Request, origin string) bool {
	o := Origin(r)
	return o != nil && *o != origin
}

// admitExtra admits a declared root app route.
func (p *Pages) admitExtra(r *http.Request) (int, *Reply) {
	if Upgrade(r) || r.Method != "GET" && r.Method != "HEAD" {
		return 0, Empty(404)
	}
	if foreign(r, p.origin) {
		reply := page("text/html; charset=utf-8", errorPage, PagePolicy)
		reply.Status = 403
		return 0, reply
	}
	return 0, nil
}

func (p *Pages) admit(r *http.Request) (int, *Reply) {
	path := r.RequestURI
	if Upgrade(r) {
		// Page paths get the HTML refusal; everything else stays JSON.
		return 0, PageRefusal(path, 404)
	}
	if legacyPair(path) {
		if r.Method != "GET" && r.Method != "HEAD" {
			return 0, Empty(404)
		}
		if foreign(r, p.origin) {
			return 0, PageRefusal(path, 403)
		}
		return 0, nil
	}
	bare, _, _ := strings.Cut(path, "?")
	_, short := ShortPage(bare)
	switch {
	case (r.Method == "GET" || r.Method == "HEAD") && (AppRoute(bare) || short):
		// Navigation omits Origin; a cross-origin load is refused.
		if foreign(r, p.origin) {
			return 0, PageRefusal(path, 403)
		}
		return 0, nil
	case r.Method == "GET" && (sdkAsset(path) || strings.HasPrefix(path, "/pair/") || strings.HasPrefix(path, "/remote/pair/") || ShortRoute(path)):
		if foreign(r, p.origin) {
			return 0, PageRefusal(path, 403)
		}
		if strings.HasPrefix(path, "/pair/") || strings.HasPrefix(path, "/remote/pair/") || ShortRoute(path) && !validShortRoute(path) {
			return 0, PageRefusal(path, 404)
		}
		return 0, nil
	case r.Method == "POST" && path == "/sdk/mount":
		if o := Origin(r); o == nil || *o != p.origin {
			return 0, Empty(403)
		}
		if r.Header.Get("Content-Type") != "application/json" {
			return 0, Empty(400)
		}
		return mountBodyBytes, nil
	case ShortRoute(path) || bare == "/p" || strings.HasPrefix(bare, "/p/"):
		return 0, PageRefusal(path, 404)
	}
	return 0, Empty(404)
}

func sdkAsset(path string) bool {
	switch path {
	case "/remote/pair", "/sdk/pair.js", "/sdk/landing.js", "/sdk/shell.js", "/sdk/pair-offer", "/sdk/remote-v1.js",
		"/sdk/pages.css", "/sdk/settings-v1.js", "/sdk/settings.css":
		return true
	}
	return false
}

// serve answers an admitted page request. extension maps a page path to its
// mounted extension and mount.
func (p *Pages) serve(r *http.Request, body []byte, extension func(string) (string, string, bool)) *Reply {
	if legacyPair(r.RequestURI) {
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			return PageRefusal(r.RequestURI, 403)
		}
		reply := page("text/html; charset=utf-8", "", PagePolicy)
		reply.Status = 308
		reply.Header = append(reply.Header, [2]string{"location", "/remote/pair"})
		return reply
	}
	path, query, _ := strings.Cut(r.RequestURI, "?")
	if AppRoute(path) {
		return page("text/html; charset=utf-8", shellPage, ShellPolicy)
	}
	if id, ok := ShortPage(path); ok {
		// The fragment (a reading, anchor or thread) is the browser's and
		// follows the redirect.
		reply := page("text/html; charset=utf-8", "", PagePolicy)
		reply.Status = 308
		location := "/colab/p/" + id
		if query != "" {
			location += "?" + query
		}
		reply.Header = append(reply.Header, [2]string{"location", location})
		return reply
	}
	switch r.RequestURI {
	case "/sdk/remote-v1.js":
		// The path names the SDK interface version, not a build, so it is
		// not cached across upgrades.
		return page("text/javascript; charset=utf-8", sdk, "")
	case "/sdk/settings-v1.js":
		return page("text/javascript; charset=utf-8", settingsScript, "")
	case "/sdk/settings.css":
		return page("text/css; charset=utf-8", settingsStyle, "")
	case "/sdk/pair.js":
		return page("text/javascript; charset=utf-8", bootstrap, "")
	case "/sdk/landing.js":
		return page("text/javascript; charset=utf-8", landing, "")
	case "/sdk/shell.js":
		return page("text/javascript; charset=utf-8", shellEntry, "")
	case "/sdk/pair-offer":
		if p.pairing == nil {
			return Empty(404)
		}
		descriptor := p.pairing.Descriptor(p.address)
		if descriptor == nil {
			return Empty(404)
		}
		encoded, err := json.Marshal(descriptor)
		if err != nil {
			return Empty(404)
		}
		return page("application/json", string(encoded), "")
	case "/sdk/pages.css":
		return page("text/css; charset=utf-8", style, "")
	case "/sdk/mount":
		return p.mount(body, extension)
	}
	return page("text/html; charset=utf-8", pairDocument, pairPolicy)
}

// mount answers {path} with this run and the page's own mount, from the
// door's mapping. It scopes honest use only: mounted extensions share one
// trust domain.
func (p *Pages) mount(body []byte, extension func(string) (string, string, bool)) *Reply {
	var members map[string]jsontext.Value
	var path string
	if json.Unmarshal(body, &members) != nil || len(members) != 1 || members["path"].Kind() != '"' || json.Unmarshal(members["path"], &path) != nil {
		return Empty(400)
	}
	answer := struct {
		MachineID string  `json:"machineId"`
		WindowID  string  `json:"windowId"`
		Address   string  `json:"address"`
		Extension *string `json:"extension"`
		Mount     *string `json:"mount"`
	}{MachineID: p.machineID, WindowID: p.windowID, Address: p.address}
	if name, mount, ok := extension(path); ok {
		answer.Extension, answer.Mount = &name, &mount
	}
	encoded, err := json.Marshal(answer)
	if err != nil {
		return Empty(400)
	}
	reply := Empty(200)
	reply.Body = encoded
	return reply
}

func page(contentType, body, policy string) *Reply {
	reply := &Reply{Status: 200, Header: [][2]string{{"content-type", contentType}}, Body: []byte(body)}
	if policy != "" {
		reply.Header = append(reply.Header, [2]string{"content-security-policy", policy})
	}
	return reply
}

// PageRefusal answers browser page routes with the generic HTML page; SDK
// and protocol refusals stay JSON.
func PageRefusal(path string, status int) *Reply {
	bare, _, _ := strings.Cut(path, "?")
	if !AppRoute(bare) && path != "/remote/pair" && bare != "/p" && !strings.HasPrefix(path, "/p/") && !strings.HasPrefix(path, "/remote/pair/") &&
		!legacyPair(path) && !strings.HasPrefix(path, "/pair/") && !ShortRoute(path) {
		return Empty(status)
	}
	reply := page("text/html; charset=utf-8", errorPage, PagePolicy)
	reply.Status = status
	return reply
}
