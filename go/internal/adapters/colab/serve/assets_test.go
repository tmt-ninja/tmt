package serve

import (
	"net/http/httptest"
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
