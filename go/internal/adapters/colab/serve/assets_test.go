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
		js, css := "base\n", utilitiesOnly+"theme"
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
		if doc, _ := app.Standalone([]byte("hello")); doc != nil {
			t.Fatal("unsafe runtime inlined")
		}
	}
}
