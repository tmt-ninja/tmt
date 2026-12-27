package serve

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

type libraryTestTransport func(*http.Request) (*http.Response, error)

func (transport libraryTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}

func fakeLibraryResponse(status int, contentType, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {contentType}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func assertLibraryUpstream(t *testing.T, request *http.Request, wantURL string) {
	t.Helper()
	if request.Method != http.MethodGet || request.URL.String() != wantURL ||
		len(request.Header) != 2 || request.Header.Get("User-Agent") != "TMT Colab" ||
		request.URL.User != nil || request.Header.Get("Accept") == "" {
		t.Fatalf("wrong outbound method, target or headers: %s %s", request.Method, request.URL)
	}
}

func libraryTestRequest(body string, fetcher libraryFetcher) *httptest.ResponseRecorder {
	out := httptest.NewRecorder()
	value, err := fetcher.intakeBody(context.Background(), []byte(body))
	result(out, value, err)
	return out
}

func TestMountedLibraryIntakeAdmission(t *testing.T) {
	f := start(t)
	invalid := []byte(`{"package":"clsx","version":"latest"}`)
	check := func(header http.Header, body []byte, status int, code string) {
		t.Helper()
		raw := f.request(t, "POST", libraryIntakePath, body, header, status)
		if string(raw) != string(wire(t, object{"code": code})) {
			t.Fatalf("unexpected intake result %s", raw)
		}
	}
	check(nil, invalid, 403, "owner-required")
	check(device(t, 2), invalid, 403, "owner-required")
	f.register(t, 2)
	check(device(t, 2), invalid, 400, "invalid-package")
	check(device(t, 2), []byte(`{"package":"clsx","version":"2.1.1","url":"x"}`), 400, "invalid-intake")
	check(device(t, 2), []byte(`{"package":"clsx"}`), 400, "invalid-intake")
	check(device(t, 2), []byte(strings.Repeat("x", 1025)), 413, "package-too-large")
}

func TestLibraryIntakeMatchesFrozenCLSX(t *testing.T) {
	read := func(file string) string {
		t.Helper()
		raw, err := os.ReadFile("../../../../../extensions/tmt-colab/contracts/vectors/design-library-intake/" + file)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	entry, bundle := read("clsx.entry.mjs"), read("clsx.module.mjs")
	const source = "https://esm.sh/clsx@2.1.1?bundle&external=react,react-dom&target=es2022"
	targets := []string{source, "https://esm.sh/clsx@2.1.1/X-ZXJlYWN0LHJlYWN0LWRvbQ/es2022/clsx.bundle.mjs"}
	calls := 0
	var firstDeadline time.Time
	fetcher := libraryFetcher{libraryHTTP(libraryTestTransport(func(request *http.Request) (*http.Response, error) {
		if calls >= len(targets) {
			t.Fatal("unexpected extra fetch")
		}
		assertLibraryUpstream(t, request, targets[calls])
		deadline, ok := request.Context().Deadline()
		if !ok || time.Until(deadline) > libraryDeadline || calls > 0 && deadline != firstDeadline {
			t.Fatal("the stub and terminal bundle must share one deadline")
		}
		firstDeadline = deadline
		body := []string{entry, bundle}[calls]
		calls++
		return fakeLibraryResponse(200, "application/javascript; charset=utf-8", body), nil
	}))}
	response := libraryTestRequest(`{"package":"clsx","version":"2.1.1"}`, fetcher)
	var got libraryIntakeSource
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &got) != nil ||
		got != (libraryIntakeSource{"clsx", "2.1.1", source, bundle}) || calls != 2 {
		t.Fatalf("intake differs from the frozen fixture: status %d, calls %d", response.Code, calls)
	}
}

func TestLibraryIntakeRefusesRedirectAndUnboundStub(t *testing.T) {
	for _, tc := range []struct {
		name, body, code string
		status           int
	}{
		{"redirect", "", "intake-redirect", 302},
		{"oversize", strings.Repeat("x", libraryStubBytes+1), "package-too-large", 200},
		{"cross-origin stub", `export * from "//example.test/clsx@2.1.1/X-Q/es2022/clsx.bundle.mjs";`, "unsupported-package-entry", 200},
		{"wrong version", `export * from "/clsx@2.1.0/X-Q/es2022/clsx.bundle.mjs";`, "unsupported-package-entry", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			fetcher := libraryFetcher{libraryHTTP(libraryTestTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls != 1 {
					t.Fatal("redirect, invalid stub, or oversized input reached a second request")
				}
				response := fakeLibraryResponse(tc.status, "application/javascript", tc.body)
				response.Header.Set("Location", "https://example.test/never")
				return response, nil
			}))}
			response := libraryTestRequest(`{"package":"clsx","version":"2.1.1"}`, fetcher)
			if calls != 1 || !strings.Contains(response.Body.String(), tc.code) {
				t.Fatalf("wanted %s, got %d %s", tc.code, response.Code, response.Body)
			}
		})
	}
}

func TestLibraryExpiredDeadlineMakesNoUpstreamCall(t *testing.T) {
	fetcher := libraryFetcher{libraryHTTP(libraryTestTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("expired request made an outbound call")
		return nil, nil
	}))}
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if _, err := fetcher.intake(ctx, libraryIntakeRequest{"clsx", "2.1.1"}); err != libraryTimeout {
		t.Fatalf("got %v, want deadline", err)
	}
}

func TestLibraryPeerCaretRanges(t *testing.T) {
	for _, tc := range []struct {
		version, caret string
		want           bool
	}{
		{"11.14.0", "^11.5.0", true},
		{"11.5.0", "^11.5.0", true},
		{"11.4.9", "^11.5.0", false},
		{"12.0.0", "^11.5.0", false},
		{"11.14.0", "^11.0.0-rc.0", true},
		{"11.14.0-beta.1", "^11.5.0", false},
		{"0.4.2", "^0.4.0", true},
		{"0.5.0", "^0.4.0", false},
		{"0.0.3", "^0.0.3", true},
		{"0.0.4", "^0.0.3", false},
	} {
		if got := librarySatisfies(tc.version, tc.caret); got != tc.want {
			t.Errorf("%s in %s: got %v", tc.version, tc.caret, got)
		}
	}
}

// A peer's range (#8033) resolves once from the range stub's own path, then
// takes the exact intake; all four requests share one deadline and stay on esm.sh.
func TestLibraryPeerRangeResolvesToOneExactRelease(t *testing.T) {
	const exact = "/@emotion/react@11.14.0/X-ZXJlYWN0LHJlYWN0LWRvbQ/es2022/react.bundle.mjs"
	stub := "/* esm.sh - @emotion/react@11.14.0 */\nexport * from \"" + exact + "\";\n"
	targets := []string{
		"https://esm.sh/@emotion/react@%5E11.5.0?bundle&external=react,react-dom&target=es2022",
		"https://esm.sh/@emotion/react@11.14.0?bundle&external=react,react-dom&target=es2022",
		"https://esm.sh" + exact,
	}
	bodies := []string{stub, stub, "export{a as b};var a=1;"}
	calls := 0
	var first time.Time
	fetcher := libraryFetcher{libraryHTTP(libraryTestTransport(func(request *http.Request) (*http.Response, error) {
		if calls >= len(targets) {
			t.Fatal("unexpected extra fetch")
		}
		assertLibraryUpstream(t, request, targets[calls])
		deadline, _ := request.Context().Deadline()
		if calls > 0 && deadline != first {
			t.Fatal("the range stub and the exact intake must share one deadline")
		}
		first = deadline
		body := bodies[calls]
		calls++
		return fakeLibraryResponse(200, "application/javascript", body), nil
	}))}
	response := libraryTestRequest(`{"package":"@emotion/react","range":"^11.5.0"}`, fetcher)
	var got libraryIntakeSource
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &got) != nil || calls != 3 ||
		got.Version != "11.14.0" || got.SourceURL != targets[1] {
		t.Fatalf("peer intake: status %d, calls %d, %+v", response.Code, calls, got)
	}
}

func TestLibraryPeerRangeRefusals(t *testing.T) {
	for _, tc := range []struct{ name, body, stub, code string }{
		{"not a peer", `{"package":"clsx","range":"^2.1.0"}`, "", "invalid-package"},
		{"not a caret range", `{"package":"@emotion/react","range":">=11"}`, "", "invalid-package"},
		{"version and range", `{"package":"@emotion/react","version":"11.14.0","range":"^11.5.0"}`, "", "invalid-intake"},
		{"outside the range", `{"package":"@emotion/react","range":"^11.5.0"}`, "export * from \"/@emotion/react@12.0.0/X-Q/es2022/react.bundle.mjs\";", "unsupported-package-entry"},
		{"another package", `{"package":"@emotion/react","range":"^11.5.0"}`, "export * from \"/@emotion/styled@11.14.0/X-Q/es2022/styled.bundle.mjs\";", "unsupported-package-entry"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			fetcher := libraryFetcher{libraryHTTP(libraryTestTransport(func(*http.Request) (*http.Response, error) {
				calls++
				if tc.stub == "" || calls > 1 {
					t.Fatal("a refused peer request reached esm.sh, or went past the range stub")
				}
				return fakeLibraryResponse(200, "application/javascript", tc.stub), nil
			}))}
			response := libraryTestRequest(tc.body, fetcher)
			if !strings.Contains(response.Body.String(), tc.code) {
				t.Fatalf("wanted %s, got %d %s", tc.code, response.Code, response.Body)
			}
		})
	}
}

// countingBody serves an endless body and counts what the intake read.
type countingBody struct{ read int64 }

func (b *countingBody) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	b.read += int64(len(p))
	return len(p), nil
}
func (*countingBody) Close() error { return nil }

// The library cap (#8033) holds on the bytes received, whatever Content-Length
// claims: a short or absent claim never lets more than the cap in.
func TestLibraryCapCountsReceivedBytes(t *testing.T) {
	for _, length := range []string{"", "10"} {
		body := &countingBody{}
		fetcher := libraryFetcher{libraryHTTP(libraryTestTransport(func(*http.Request) (*http.Response, error) {
			response := fakeLibraryResponse(200, "application/javascript", "")
			response.Body = body
			if length != "" {
				response.Header.Set("Content-Length", length)
				response.ContentLength = 10
			}
			return response, nil
		}))}
		esm := url.URL{Scheme: "https", Host: "esm.sh", Path: "/clsx@2.1.1/X-Q/es2022/clsx.bundle.mjs"}
		_, err := fetcher.get(context.Background(), esm, librarySourceBytes)
		if err != libraryTooLarge || body.read < librarySourceBytes || body.read > librarySourceBytes+64<<10 {
			t.Fatalf("Content-Length %q: err %v after reading %d bytes", length, err, body.read)
		}
	}
	if librarySourceBytes != 1<<20 {
		t.Fatal("the fetch cap is the per-library cap, 1 MiB")
	}
}
