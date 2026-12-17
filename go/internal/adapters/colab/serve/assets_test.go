package serve

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

// The packaging proof reads the first index asset without a device context,
// at its versioned route and at its raw route: both stay owner-only.
func TestAppAssetsRefuseNonOwnersAtVersionedAndRawRoutes(t *testing.T) {
	app, err := ReadApp(fstest.MapFS{
		"index.html":    {Data: []byte(`<head></head><script src="./assets/owner.js"></script>`)},
		"renderer.html": {Data: []byte("opaque")}, "reader.html": {Data: []byte("<head></head>")},
		"assets/owner.js": {Data: []byte("owner")}, "assets/app.css": {Data: []byte("body{}")},
	})
	must(t, err)
	s := &Server{app: app}
	get := func(route string, owner bool) int {
		t.Helper()
		r := httptest.NewRequest("GET", route, nil)
		if owner {
			r.Header.Set("Tmt-Device-Context", `{"owner":true,"deviceId":"d","name":"n"}`)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w.Code
	}
	versioned := "/assets/" + app.version + "/owner.js"
	cases := []struct {
		route string
		owner bool
		want  int
	}{
		{versioned, true, 200},
		{versioned, false, 403},
		{"/assets/" + app.version + "/app.css", false, 403},
		{"/assets/owner.js", true, 200},
		{"/assets/owner.js", false, 403},
		{"/assets/app.css", false, 403},
		// Absence is reported only to the owner.
		{"/assets/missing-packaging-proof.js", true, 404},
		{"/assets/" + app.version + "/missing.js", true, 404},
	}
	for _, c := range cases {
		if got := get(c.route, c.owner); got != c.want {
			t.Errorf("%s owner=%v: %d, want %d", c.route, c.owner, got, c.want)
		}
	}
}

func TestStandaloneRuntime(t *testing.T) {
	read := func(name string, v any) {
		raw, err := os.ReadFile("../../../../../extensions/tmt-colab/contracts/vectors/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(raw, v); err != nil {
			t.Fatal(err)
		}
	}
	var inventory struct{ Chunks []struct{ Name string } }
	read("page-runtime-chunks-v1", &inventory)
	app := App{files: map[string][]byte{"/assets/colab-runtime.css": []byte("theme")}}
	add := func(name, raw string) {
		sum := sha256.Sum256([]byte(raw))
		app.files[fmt.Sprintf("/assets/colab-runtime-%s-%x.js", name, sum[:8])] = []byte(raw)
	}
	var full string
	for _, chunk := range inventory.Chunks {
		add(chunk.Name, chunk.Name)
		full += chunk.Name + "\n"
	}
	var markers struct {
		Cases []struct {
			Name, Source string
			WantsReact   bool
		}
	}
	read("runtime-marker-v1", &markers)
	policy, _, _ := strings.Cut(rendererPolicy, "; sandbox")
	for _, c := range markers.Cases {
		js, css := "base\ntailwind\n", utilitiesOnly+"theme"
		if c.WantsReact {
			js, css = full, "theme"
		}
		want := `<!doctype html><html><head><meta http-equiv="Content-Security-Policy" content="` + policy + `"><meta charset="utf-8"><style type="text/tailwindcss">` + css + `</style><script>` + themeSwitch + `</script><script>` + js + `window.__colabRuntimeSeal?.();</script></head><body>` + c.Source + `</body></html>`
		doc, err := app.Standalone([]byte(c.Source))
		if err != nil || string(doc) != want {
			t.Errorf("%s: standalone bytes differ (%v)", c.Name, err)
		}
	}
	app.files["/assets/colab-page-ui.json"] = []byte(`{"script":"init","style":"css"}`)
	doc, _ := app.Standalone([]byte("<tmt-icon></tmt-icon>"))
	for _, part := range []string{"<html data-colab-design>", "<style>css</style><style", "<script>init</script><script>base"} {
		if !strings.Contains(string(doc), part) {
			t.Errorf("missing %q", part)
		}
	}
	for _, script := range []string{"<!--", "</ScRiPt>"} {
		app.files = map[string][]byte{"/assets/colab-runtime.css": []byte("theme")}
		add("base", script)
		add("tailwind", "tailwind")
		if doc, _ := app.Standalone([]byte("hello")); doc != nil {
			t.Fatal("unsafe base runtime inlined")
		}
		app.files = map[string][]byte{"/assets/colab-runtime.css": []byte("theme")}
		add("base", "base")
		add("tailwind", script)
		if doc, _ := app.Standalone([]byte("hello")); doc != nil {
			t.Fatal("unsafe tailwind runtime inlined")
		}
	}
}

func TestTailwindRuntimeAsset(t *testing.T) {
	baseBody := []byte("window.__base=1;")
	baseSum := sha256.Sum256(baseBody)
	baseName := fmt.Sprintf("assets/colab-runtime-base-%x.js", baseSum[:8])

	twBody := []byte("window.__tw=1;")
	twSum := sha256.Sum256(twBody)
	twName := fmt.Sprintf("assets/colab-runtime-tailwind-%x.js", twSum[:8])
	wrongHashName := "assets/colab-runtime-tailwind-0000000000000000.js"
	unpinnedName := "assets/colab-runtime-tailwind.js"

	app, err := ReadApp(fstest.MapFS{
		"index.html":               {Data: []byte(`<head></head>`)},
		"renderer.html":            {Data: []byte("opaque")},
		"reader.html":              {Data: []byte("<head></head>")},
		"assets/app.css":           {Data: []byte("body{}")},
		"assets/colab-runtime.css": {Data: []byte("@theme{}")},
		baseName:                   {Data: baseBody},
		twName:                     {Data: twBody},
		wrongHashName:              {Data: []byte("tampered")},
		unpinnedName:               {Data: []byte("unpinned")},
	})
	must(t, err)
	s := &Server{app: app}
	get := func(route string, owner bool) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", route, nil)
		if owner {
			r.Header.Set("Tmt-Device-Context", `{"owner":true,"deviceId":"d","name":"n"}`)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}

	// Pinned tailwind chunk with matching hash is public and immutable, just like base.
	w := get("/"+twName, false)
	if w.Code != 200 || w.Body.String() != string(twBody) {
		t.Fatalf("pinned tailwind non-owner: code=%d body=%q", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("pinned tailwind Cache-Control=%q", got)
	}

	// Wrong-hash, unpinned, and missing tailwind routes are never public; missing returns 404 to owner.
	cases := []struct {
		route string
		owner bool
		want  int
	}{
		{"/" + wrongHashName, false, 403},
		{"/" + unpinnedName, false, 403},
		{"/assets/colab-runtime-tailwind-ffffffffffffffff.js", false, 403},
		{"/assets/colab-runtime-tailwind-ffffffffffffffff.js", true, 404},
	}
	for _, c := range cases {
		if got := get(c.route, c.owner).Code; got != c.want {
			t.Errorf("%s owner=%v: %d, want %d", c.route, c.owner, got, c.want)
		}
	}

	// Standalone export of a Tailwind page fails closed when a wrong-hash duplicate exists,
	// and succeeds with base + tailwind inlined when only pinned chunks are present.
	if doc, err := app.Standalone([]byte(`<div class="p-4">hi</div>`)); err != nil || doc != nil {
		t.Fatalf("ambiguous/wrong-hash tailwind should omit standalone, got len=%d err=%v", len(doc), err)
	}
	delete(app.files, "/"+wrongHashName)
	doc, err := app.Standalone([]byte(`<div class="p-4">hi</div>`))
	if err != nil || doc == nil {
		t.Fatalf("standalone tailwind page failed: err=%v doc=%v", err, doc)
	}
	html := string(doc)
	for _, part := range []string{
		`<style type="text/tailwindcss">` + utilitiesOnly + `@theme{}</style>`,
		string(baseBody) + "\n" + string(twBody) + "\nwindow.__colabRuntimeSeal?.();",
		`<div class="p-4">hi</div>`,
	} {
		if !strings.Contains(html, part) {
			t.Errorf("standalone tailwind HTML missing %q", part)
		}
	}
}
