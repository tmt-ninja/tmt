package serve

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// #7826: the lookup is owner-only like the intake and refuses other shapes
// before any request.
func TestMountedLibraryLookupAdmission(t *testing.T) {
	f := start(t)
	check := func(header http.Header, body string, status int, code string) {
		t.Helper()
		raw := f.request(t, "POST", libraryLookupPath, []byte(body), header, status)
		if string(raw) != string(wire(t, object{"code": code})) {
			t.Fatalf("unexpected lookup result %s", raw)
		}
	}
	check(nil, `{"search":"mui"}`, 403, "owner-required")
	check(device(t, 2), `{"search":"mui"}`, 403, "owner-required")
	f.register(t, 2)
	for _, body := range []string{`{"search":"MUI"}`, `{"search":"a&b"}`, `{"search":" mui"}`, `{"search":"mui","package":"clsx"}`, `{"package":"../x"}`, `{"all":true}`, `{}`} {
		check(device(t, 2), body, 400, "invalid-package")
	}
	check(device(t, 2), `{"search":"mui","url":"x"}`, 400, "invalid-intake")
	check(device(t, 2), strings.Repeat("x", 1025), 413, "package-too-large")
	// At most one lookup is in flight per serve.
	f.lookupSlot <- struct{}{}
	check(device(t, 2), `{"search":"mui"}`, 503, "lookup-busy")
	<-f.lookupSlot
}

// sized serves exactly n bytes with no Content-Length.
type sized struct{ left int }

func (b *sized) Read(p []byte) (int, error) {
	if b.left == 0 {
		return 0, io.EOF
	}
	n := min(len(p), b.left)
	for i := range n {
		p[i] = ' '
	}
	b.left -= n
	return n, nil
}
func (*sized) Close() error { return nil }

// Each lookup cap holds on the bytes received: a body at the cap is read (and
// here refused only as JSON), one byte more is too large.
func TestLibraryLookupCapsAtLimit(t *testing.T) {
	for _, c := range []struct {
		body, contentType string
		limit             int
	}{
		{`{"search":"mui"}`, "application/json", librarySearchBytes},
		{`{"package":"clsx"}`, "application/json", libraryTagsBytes},
		{`{"package":"clsx","all":true}`, "application/vnd.npm.install-v1+json", libraryListBytes},
	} {
		for _, extra := range []int{0, 1} {
			fetcher := libraryFetcher{libraryHTTP(libraryTestTransport(func(*http.Request) (*http.Response, error) {
				r := fakeLibraryResponse(200, c.contentType, "")
				r.Body, r.ContentLength = &sized{c.limit + extra}, -1
				return r, nil
			}))}
			_, err := fetcher.lookupBody(context.Background(), []byte(c.body))
			if (err == libraryTooLarge) != (extra == 1) {
				t.Fatal(c.body, extra, err)
			}
		}
	}
}

// Library work reaches only the listed hosts, over https.
func TestLibraryFetchStaysOnTheListedHosts(t *testing.T) {
	fetcher := libraryFetcher{libraryHTTP(libraryTestTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("no request leaves for another host")
		return nil, nil
	}))}
	for _, u := range []url.URL{{Scheme: "https", Host: "example.test", Path: "/x"}, {Scheme: "http", Host: libraryRegistryHost, Path: "/x"}} {
		if _, err := fetcher.fetch(context.Background(), u, 10, "application/json", "application/json"); err != libraryUnavailable {
			t.Fatal(u.String(), err)
		}
	}
	if !slices.Equal(libraryHosts, []string{"esm.sh", "registry.npmjs.org"}) {
		t.Fatal(libraryHosts)
	}
}

func lookupFetcher(t *testing.T, want string, contentType, body string) (libraryFetcher, *int) {
	calls := 0
	return libraryFetcher{libraryHTTP(libraryTestTransport(func(request *http.Request) (*http.Response, error) {
		calls++
		assertLibraryUpstream(t, request, want)
		if _, ok := request.Context().Deadline(); !ok {
			t.Fatal("a lookup runs under the intake deadline")
		}
		return fakeLibraryResponse(200, contentType, body), nil
	}))}, &calls
}

func TestLibraryLookupSearchesTheRegistryOnly(t *testing.T) {
	body := `{"objects":[` +
		`{"package":{"name":"mui-x","version":"1.0.0","description":"  other\n thing "}},` +
		`{"package":{"name":"<b>bad</b>","version":"1.0.0"}},` +
		`{"package":{"name":"mui","version":"latest"}},` +
		`{"package":{"name":"mui","version":"0.0.1","links":{"npm":"https://x"},"dist":{"integrity":"sha512-x","tarball":"https://x"},"description":"` + strings.Repeat("d", 300) + `"}}]}`
	fetcher, calls := lookupFetcher(t, "https://registry.npmjs.org/-/v1/search?size=10&text=mui", "application/json", body)
	got, err := fetcher.lookupBody(context.Background(), []byte(`{"search":"mui"}`))
	if raw, _ := json.Marshal(got); strings.Contains(string(raw), "http") || strings.Contains(string(raw), "integrity") {
		t.Fatal("a lookup answers no URL or integrity value", string(raw))
	}
	if err != nil || *calls != 1 || len(got.Packages) != 2 || got.Packages[0].Name != "mui" || got.Packages[1].Description != "other thing" ||
		len([]rune(got.Packages[0].Description)) != libraryDescription {
		t.Fatal(err, *calls, got)
	}
}

func TestLibraryLookupTagsAndVersions(t *testing.T) {
	fetcher, _ := lookupFetcher(t, "https://registry.npmjs.org/-/package/@mui/material/dist-tags", "application/json",
		`{"latest":"7.3.4","next":"8.0.0-beta.1","bad tag":"1.0.0","old":"^1.0.0"}`)
	got, err := fetcher.lookupBody(context.Background(), []byte(`{"package":"@mui/material"}`))
	if err != nil || len(got.Tags) != 2 || got.Tags["latest"] != "7.3.4" || got.Tags["next"] != "8.0.0-beta.1" {
		t.Fatal(err, got)
	}
	doc := `{"name":"clsx","dist-tags":{"latest":"2.1.1"},"versions":{"1.0.0":{"dist":{}},"2.1.1":{"x":[1,{"y":2}]},"2.1.1-rc.1":{},"2.0.0":{},"bad":{},"10.0.0":{}},"modified":"x"}`
	fetcher, _ = lookupFetcher(t, "https://registry.npmjs.org/clsx", "application/vnd.npm.install-v1+json", doc)
	got, err = fetcher.lookupBody(context.Background(), []byte(`{"package":"clsx","all":true}`))
	if err != nil || !slices.Equal(got.Versions, []string{"10.0.0", "2.1.1", "2.1.1-rc.1", "2.0.0", "1.0.0"}) {
		t.Fatal(err, got)
	}
	// The full list is capped like a library body: on the bytes received.
	fetcher, _ = lookupFetcher(t, "https://registry.npmjs.org/clsx", "application/json", strings.Repeat(" ", libraryListBytes+1))
	if _, err := fetcher.lookupBody(context.Background(), []byte(`{"package":"clsx","all":true}`)); err != libraryTooLarge {
		t.Fatal(err)
	}
	// Another media type or a redirect is refused.
	fetcher, _ = lookupFetcher(t, "https://registry.npmjs.org/-/package/clsx/dist-tags", "text/html", `{}`)
	if _, err := fetcher.lookupBody(context.Background(), []byte(`{"package":"clsx"}`)); err != libraryBadBody {
		t.Fatal(err)
	}
	redirect := libraryFetcher{libraryHTTP(libraryTestTransport(func(*http.Request) (*http.Response, error) {
		r := fakeLibraryResponse(302, "application/json", "")
		r.Header.Set("Location", "https://example.test/")
		return r, nil
	}))}
	if _, err := redirect.lookupBody(context.Background(), []byte(`{"package":"clsx"}`)); err != libraryRedirect {
		t.Fatal(err)
	}
	var many strings.Builder
	many.WriteString(`{"versions":{`)
	for i := range 250 {
		if i > 0 {
			many.WriteString(",")
		}
		many.WriteString(`"1.` + strings.Repeat("0", 0) + itoa(i) + `.0":{}`)
	}
	many.WriteString(`}}`)
	fetcher, _ = lookupFetcher(t, "https://registry.npmjs.org/clsx", "application/json", many.String())
	got, err = fetcher.lookupBody(context.Background(), []byte(`{"package":"clsx","all":true}`))
	if err != nil || len(got.Versions) != libraryVersionCount || got.Versions[0] != "1.249.0" {
		t.Fatal(err, len(got.Versions))
	}
	raw, _ := json.Marshal(got)
	if len(raw) > 8<<10 {
		t.Fatal("the reply stays small", len(raw))
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}
