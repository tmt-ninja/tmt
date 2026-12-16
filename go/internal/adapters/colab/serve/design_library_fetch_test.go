package serve

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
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
