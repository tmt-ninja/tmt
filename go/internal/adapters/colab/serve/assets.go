package serve

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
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
)

const policy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; font-src 'self'; connect-src 'self'; worker-src 'self'; frame-src 'self'; base-uri 'none'; form-action 'none'; object-src 'none'; frame-ancestors 'none'"
const rendererPolicy = "default-src 'none'; script-src 'unsafe-inline' 'wasm-unsafe-eval'; style-src 'unsafe-inline'; img-src data:; connect-src 'none'; form-action 'none'; base-uri 'none'; object-src 'none'; frame-src 'none'; font-src 'none'; media-src 'none'; worker-src 'none'; manifest-src 'none'; sandbox allow-scripts"

var (
	assetName   = regexp.MustCompile(`^assets/[a-zA-Z0-9_-][a-zA-Z0-9._-]{0,127}$`)
	mountPath   = regexp.MustCompile(`^/r/[a-z2-7]{16}/x/colab/$`)
	publicLink  = regexp.MustCompile(`^/(p|read)/[a-zA-Z0-9_-]{4,64}$`)
	versioned   = regexp.MustCompile(`^/assets/([a-f0-9]{64})/([^/]+)$`)
	runtimeFile = regexp.MustCompile(`^/assets/colab-runtime-(base|react|dates|ui|browser|blocks|rich-input|docs|terminal)-([a-f0-9]{16})\.(js|wasm)$`)
	errAssets   = errors.New("invalid Colab app inventory")
)

const wasmHash = "a6c09de9acd9bdddcffd67fa677339d0189bf4b901dcd7028983b7123c7cc353"

var types = map[string]string{
	".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".txt": "text/plain; charset=utf-8", ".json": "application/json; charset=utf-8", ".css": "text/css; charset=utf-8",
	".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf", ".otf": "font/otf", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".svg": "image/svg+xml", ".webp": "image/webp", ".ico": "image/x-icon", ".wasm": "application/wasm",
}

// App holds an immutable snapshot. Requests can never name a filesystem path.
type App struct {
	files   map[string][]byte
	version string
}

func LoadApp(dir string) (*App, error) {
	if !filepath.IsAbs(dir) {
		return nil, errAssets
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return nil, errAssets
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return ReadApp(root.FS())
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
		case "index.html", "renderer.html", "reader.html", "THIRD-PARTY-NOTICES.txt":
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
		if ext == ".wasm" {
			sum := sha256.Sum256(data)
			if name != "assets/colab-runtime-terminal-"+wasmHash[:16]+".wasm" || hex.EncodeToString(sum[:]) != wasmHash {
				return errAssets
			}
		}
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
	for _, name := range []string{"/index.html", "/renderer.html", "/reader.html"} {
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
		if strings.HasPrefix(route, "/assets/") || route == "/renderer.html" {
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
	case "/renderer.html", "/assets/reader.js", "/assets/reader.css", "/assets/reader-fold.js", "/assets/recovery.js", "/assets/colab-runtime.css", "/assets/chrome.css":
		return true
	}
	if m := runtimeFile.FindStringSubmatch(name); m != nil {
		sum := sha256.Sum256(body)
		return hex.EncodeToString(sum[:8]) == m[2]
	}
	return false
}
func (a *App) serve(w http.ResponseWriter, r *http.Request, owner bool) {
	name := r.URL.Path
	mount := r.Header.Get("Tmt-Mount")
	meta := ""
	if mountPath.MatchString(mount) {
		meta = `<meta name="tmt-colab-mount" content="` + mount + `">`
	}
	if publicLink.MatchString(name) {
		if meta == "" {
			deny(w, 400)
			return
		}
		if strings.HasPrefix(name, "/p/") {
			html := `<!doctype html><html><head><meta charset="utf-8">` + meta + `<title>Work</title></head><body>`
			if a != nil && a.files["/assets/recovery.js"] != nil {
				html += `<script type="module" src="` + mount + `assets/recovery.js"></script>`
			} else {
				html += "Could not reconnect"
			}
			reply(w, 200, types[".html"], []byte(html+"</body></html>"))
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
		if m[2] == "renderer.html" {
			name = "/renderer.html"
		} else if m[1] == a.version && owner {
			name = "/assets/" + m[2]
		} else {
			deny(w, 404)
			return
		}
		if m[1] == a.version && (name == "/renderer.html" || path.Ext(name) == ".js") {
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
		deny(w, 404)
		return
	}
	body := a.files[name]
	if body == nil {
		deny(w, 404)
		return
	}
	if name == "/renderer.html" {
		w.Header().Set("Content-Security-Policy", rendererPolicy)
	}
	if name == "/index.html" {
		text := strings.ReplaceAll(string(body), "\"./assets/", "\"./assets/"+a.version+"/")
		body = []byte(strings.ReplaceAll(text, "</head>", meta+"</head>"))
	}
	reply(w, 200, types[path.Ext(name)], body)
}
