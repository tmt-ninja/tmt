package serve

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pagecheck"
)

const policy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; font-src 'self'; connect-src 'self'; worker-src 'self'; frame-src 'self'; base-uri 'none'; form-action 'none'; object-src 'none'; frame-ancestors 'none'"
const rendererPolicy = "default-src 'none'; script-src 'unsafe-inline' 'wasm-unsafe-eval'; style-src 'unsafe-inline'; img-src data:; connect-src 'none'; form-action 'none'; base-uri 'none'; object-src 'none'; frame-src 'none'; font-src 'none'; media-src 'none'; worker-src 'none'; manifest-src 'none'; sandbox allow-scripts"

var (
	assetName   = regexp.MustCompile(`^assets/[a-zA-Z0-9_-][a-zA-Z0-9._-]{0,127}$`)
	mountPath   = regexp.MustCompile(`^/r/[a-z2-7]{16}/x/colab/$`)
	publicLink  = regexp.MustCompile(`^/(p|read)/[a-zA-Z0-9_-]{4,64}$`)
	versioned   = regexp.MustCompile(`^/assets/([a-f0-9]{64})/([^/]+)$`)
	runtimeFile = regexp.MustCompile(`^/assets/colab-runtime-(base|tailwind|react|dates|ui|browser|blocks|rich-input|docs)-([a-f0-9]{16})\.js$`)
	errAssets   = errors.New("Colab did not start: its browser app is not complete. If you used --app-dir, build that app again; otherwise run tmt upgrade.")
)

var types = map[string]string{
	".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".txt": "text/plain; charset=utf-8", ".json": "application/json; charset=utf-8", ".css": "text/css; charset=utf-8",
	".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf", ".otf": "font/otf", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".svg": "image/svg+xml", ".webp": "image/webp", ".ico": "image/x-icon",
}

// App holds an immutable snapshot. Requests can never name a filesystem path.
type App struct {
	embedded fs.FS
	files    map[string][]byte
	version  string
	brand    string
}

// SelectApp always uses the build's shared guidance chrome. The app can
// come from that same binary or from an explicit, validated directory.
func SelectApp(dir string, embedded fs.FS) (*App, error) {
	var a *App
	var err error
	if dir != "" {
		a, err = LoadApp(dir)
	} else if embedded != nil {
		tree, e := fs.Sub(embedded, "app")
		if e != nil {
			return nil, e
		}
		a, err = ReadApp(tree)
	}
	if err != nil || embedded == nil {
		return a, err
	}
	css, err := fs.ReadFile(embedded, "chrome.css")
	if err != nil {
		return nil, err
	}
	brand, err := fs.ReadFile(embedded, "brand.svg")
	if err != nil {
		return nil, err
	}
	a.files["/assets/chrome.css"] = css
	a.embedded = embedded
	a.brand = strings.TrimSpace(string(brand))
	return a, nil
}

func LoadApp(dir string) (*App, error) {
	if !filepath.IsAbs(dir) {
		return nil, errAssets
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("Colab did not start: %s is not a folder. Give --app-dir the folder of a built browser app, or leave it out.", dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return ReadApp(root.FS())
}

// Files are the app's files by their path, for a service that serves them elsewhere.
func (a *App) Files() map[string][]byte {
	files := make(map[string][]byte, len(a.files))
	for name, raw := range a.files {
		files[strings.TrimPrefix(name, "/")] = raw
	}
	return files
}

func ReadApp(tree fs.FS) (*App, error) {
	a := &App{files: map[string][]byte{}}
	remaining := int64(24 << 20)
	js, css := false, false
	err := fs.WalkDir(tree, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (name == "." || name == "assets") {
			return nil
		}
		ext := path.Ext(name)
		if len(a.files) >= 160 || !d.Type().IsRegular() || types[ext] == "" {
			return errAssets
		}
		switch name {
		case "index.html", "renderer.html", "mockup-renderer.html", "reader.html", "THIRD-PARTY-NOTICES.txt":
		default:
			if !assetName.MatchString(name) {
				return errAssets
			}
		}
		f, err := tree.Open(name)
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() > remaining {
			return errAssets
		}
		data, err := io.ReadAll(io.LimitReader(f, remaining+1))
		if err != nil || len(data) == 0 || int64(len(data)) != info.Size() {
			return errAssets
		}
		remaining -= int64(len(data))
		a.files["/"+name] = data
		js = js || ext == ".js"
		css = css || ext == ".css"
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !js || !css {
		return nil, errAssets
	}
	for _, name := range []string{"/index.html", "/renderer.html", "/mockup-renderer.html", "/reader.html"} {
		data := a.files[name]
		if len(data) == 0 || !utf8.Valid(data) {
			return nil, errAssets
		}
		for _, ref := range strings.Split(string(data), "\"./assets/")[1:] {
			file, _, ok := strings.Cut(ref, "\"")
			if !ok || a.files["/assets/"+file] == nil {
				return nil, errAssets
			}
		}
	}
	h := sha256.New()
	for _, route := range slices.Sorted(maps.Keys(a.files)) {
		if strings.HasPrefix(route, "/assets/") || route == "/renderer.html" || route == "/mockup-renderer.html" {
			for _, part := range [][]byte{[]byte(route), a.files[route]} {
				h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(part))))
				h.Write(part)
			}
		}
	}
	a.version = hex.EncodeToString(h.Sum(nil))
	return a, nil
}

func publicAsset(name string, body []byte) bool {
	switch name {
	case "/renderer.html", "/mockup-renderer.html", "/assets/reader.js", "/assets/reader.css", "/assets/reader-fold.js", "/assets/recovery.js", "/assets/colab-runtime.css", "/assets/chrome.css":
		return true
	}
	if m := runtimeFile.FindStringSubmatch(name); m != nil {
		sum := sha256.Sum256(body)
		return hex.EncodeToString(sum[:8]) == m[2]
	}
	return false
}

// serveGuest gives a hub's guest the app, which opens as their view of the one
// page. It is the same for everyone and holds nothing of the space.
func (a *App) serveGuest(w http.ResponseWriter, r *http.Request) {
	a.serveTo(w, r, true, `<meta name="tmt-colab-guest" content="">`)
}
func (a *App) serve(w http.ResponseWriter, r *http.Request, owner bool) {
	a.serveTo(w, r, owner, "")
}
func (a *App) serveTo(w http.ResponseWriter, r *http.Request, owner bool, mark string) {
	name := r.URL.Path
	mount := r.Header.Get("Tmt-Mount")
	meta := ""
	if mountPath.MatchString(mount) {
		meta = `<meta name="tmt-colab-mount" content="` + mount + `">`
	}
	if name == "/" && !owner {
		if meta == "" {
			mount = "./"
		}
		a.guidance(w, mount, meta)
		return
	}
	if publicLink.MatchString(name) {
		if meta == "" {
			deny(w, 400)
			return
		}
		if strings.HasPrefix(name, "/p/") {
			a.guidance(w, mount, meta)
			return
		}
		if a == nil {
			deny(w, 503)
			return
		}
		text := strings.ReplaceAll(string(a.files["/reader.html"]), "./assets/", mount+"assets/")
		reply(w, 200, types[".html"], []byte(strings.ReplaceAll(text, "</head>", meta+"</head>")))
		return
	}
	if a == nil {
		deny(w, 404)
		return
	}
	if name == "/" {
		name = "/index.html"
	}
	if m := versioned.FindStringSubmatch(name); m != nil {
		if m[2] == "renderer.html" || m[2] == "mockup-renderer.html" {
			name = "/" + m[2]
		} else if !owner {
			// Like the raw route, a versioned app file is owner-only.
			deny(w, 403)
			return
		} else if m[1] == a.version {
			name = "/assets/" + m[2]
		} else {
			deny(w, 404)
			return
		}
		if m[1] == a.version && (name == "/renderer.html" || name == "/mockup-renderer.html" || path.Ext(name) == ".js") {
			w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		}
	} else if name == "/assets/colab-module.js" && owner && a.files[name] != nil {
		w.Header().Set("Location", "./"+a.version+"/colab-module.js")
		reply(w, 307, types[".txt"], nil)
		return
	}
	if name == "/read" {
		name = "/reader.html"
	} else if !owner && !publicAsset(name, a.files[name]) {
		deny(w, 403)
		return
	}
	body := a.files[name]
	if body == nil {
		deny(w, 404)
		return
	}
	if runtimeFile.MatchString(name) && publicAsset(name, body) && r.URL.Path == name {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	if name == "/renderer.html" || name == "/mockup-renderer.html" {
		w.Header().Set("Content-Security-Policy", rendererPolicy)
	}
	if name == "/index.html" {
		text := strings.ReplaceAll(string(body), "\"./assets/", "\"./assets/"+a.version+"/")
		body = []byte(strings.ReplaceAll(text, "</head>", meta+mark+"</head>"))
	}
	reply(w, 200, types[path.Ext(name)], body)
}

// guidance is the public, inventory-free recovery shell. Only a validated
// mount (or "./") and the build's shared static mark enter the document.
func (a *App) guidance(w http.ResponseWriter, mount, meta string) {
	brand, heading, status, hidden, script := "", "Could not reconnect", "", "", ""
	if a != nil {
		brand = a.brand
		if len(a.files["/assets/recovery.js"]) > 0 {
			heading = "Opening Work"
			status = `<p id="colab-recovery-status" class="guidance-status" role="status">Opening your paired browser…</p>`
			hidden = " hidden"
			script = `<script type="module" src="` + mount + `assets/recovery.js"></script>`
		}
	}
	html := `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Work</title>` + meta +
		`<link rel="stylesheet" href="` + mount + `assets/chrome.css"></head><body class="guidance"><div id="root"><header class="tmt-ui-header"><span class="tmt-ui-brand">` + brand +
		`<span class="tmt-ui-wordmark">Work</span></span><h1 class="tmt-ui-title">Open Work</h1><div class="tmt-ui-actions"></div></header><main class="guidance-main"><section class="guidance-card tmt-ui-notice" data-tone="muted"><div class="tmt-ui-notice-eyebrow">Private space</div><div class="tmt-ui-notice-mark"><span aria-hidden="true"><svg class="guidance-mark lucide" aria-hidden="true" xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor"><circle cx="12" cy="12" r="10"/></svg></span><span>not connected</span></div><h2 class="tmt-ui-notice-heading">` + heading +
		`</h2><div class="tmt-ui-notice-body">` + status + `<div id="colab-guidance" class="guidance-detail"` + hidden + `><p>Reopen the page to try again.</p></div></div></section></main></div>` + script + `</body></html>`
	reply(w, 200, types[".html"], []byte(html))
}

const utilitiesOnly = "@layer theme, base, components, utilities;@import \"tailwindcss/theme.css\" layer(theme);@import \"tailwindcss/utilities.css\" layer(utilities);@layer base{:root{background-color:revert-layer}}\n"

const themeSwitch = "(()=>{const q=matchMedia('(prefers-color-scheme: dark)'),r=document.documentElement,s=()=>{r.dataset.theme=q.matches?'dark':'light'};s();q.addEventListener('change',s)})()"

// Standalone embeds the same verified runtime bytes as the browser. Omit the
// derived copy if a required asset is missing, ambiguous or unsafe to inline.
func (a *App) Standalone(source []byte) ([]byte, error) {
	html := string(source)
	react, pinned, ok := pagecheck.RuntimeMarkers(html)
	if !ok || pinned {
		return nil, nil
	}
	var attribute, style, bootstrap string
	if pagecheck.UsesDesign(html) {
		var ui struct{ Style, Script *string }
		if json.Unmarshal(a.files["/assets/colab-page-ui.json"], &ui) != nil || ui.Style == nil || ui.Script == nil || !inlineSafe(*ui.Style, "</style") || !inlineSafe(*ui.Script, "</script") {
			return nil, nil
		}
		attribute = " data-colab-design"
		style = "<style>" + *ui.Style + "</style>"
		bootstrap = "<script>" + *ui.Script + "</script>"
	}
	theme := string(a.files["/assets/colab-runtime.css"])
	if theme == "" || !inlineSafe(theme, "</style") {
		return nil, nil
	}
	names := []string{"base", "tailwind", "react", "dates", "ui", "browser", "blocks", "rich-input", "docs"}
	if !react {
		names = names[:2]
		theme = utilitiesOnly + theme
	}
	chunks := map[string][]byte{}
	for path, data := range a.files {
		m := runtimeFile.FindStringSubmatch(path)
		if m == nil || !slices.Contains(names, m[1]) {
			continue
		}
		if _, exists := chunks[m[1]]; exists || !publicAsset(path, data) {
			return nil, nil
		}
		chunks[m[1]] = data
	}
	var script strings.Builder
	for _, name := range names {
		text := string(chunks[name])
		if text == "" || !inlineSafe(text, "</script") {
			return nil, nil
		}
		script.WriteString(text)
		script.WriteByte('\n')
	}
	script.WriteString("window.__colabRuntimeSeal?.();")
	policy, _, _ := strings.Cut(rendererPolicy, "; sandbox")
	return []byte(`<!doctype html><html` + attribute + `><head><meta http-equiv="Content-Security-Policy" content="` + policy +
		`"><meta charset="utf-8">` + style + `<style type="text/tailwindcss">` + theme + `</style><script>` + themeSwitch +
		`</script>` + bootstrap + `<script>` + script.String() + `</script></head><body>` + html + `</body></html>`), nil
}

func inlineSafe(text, closing string) bool {
	return utf8.ValidString(text) && !strings.Contains(text, "<!--") && !strings.Contains(strings.ToLower(text), closing)
}
