package release

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"
)

var errNativeReleaseNotFound = errors.New("release not found")

var newNativeHTTPSClient = func() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                  http.ProxyFromEnvironment,
			MaxResponseHeaderBytes: 64 << 10,
			DisableCompression:     true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func approvedNativeReleaseURL(raw string) (*url.URL, bool) {
	return approvedNativeDownloadURL(raw, false)
}

func approvedNativeDownloadURL(raw string, actionsZIPRedirect bool) (*url.URL, bool) {
	if strings.Contains(raw, "#") {
		return nil, false
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Opaque != "" ||
		parsed.Port() != "" && parsed.Port() != "443" {
		return nil, false
	}
	hosts := []string{"api.github.com", "raw.githubusercontent.com", "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com"}
	host := strings.ToLower(parsed.Hostname())
	if slices.Contains(hosts, host) {
		return parsed, true
	}
	account, found := strings.CutSuffix(parsed.Hostname(), ".blob.core.windows.net")
	return parsed, actionsZIPRedirect && found && len(account) >= 3 && len(account) <= 24 &&
		strings.IndexFunc(account, func(ch rune) bool {
			return !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9')
		}) < 0
}

type nativeDownloadObserver func(received uint64, total *uint64)

type nativeObservedReader struct {
	input    io.Reader
	observe  nativeDownloadObserver
	received uint64
	total    *uint64
}

func (r *nativeObservedReader) Read(buffer []byte) (int, error) {
	n, err := r.input.Read(buffer)
	if n > 0 {
		r.received += uint64(n)
		r.observe(r.received, r.total)
	}
	return n, err
}

type nativeHTTPResponse struct {
	body []byte
	link string
}

func nativeHTTPSGet(client *http.Client) nativeReleaseGet {
	return func(ctx context.Context, raw, accept string, limit int, observe nativeDownloadObserver) ([]byte, error) {
		response, err := nativeHTTPSRequest(ctx, client, raw, accept, limit, observe, "", false)
		return response.body, err
	}
}

// ErrNativePRAuthRequired is native release_http.rs MissingAuth (NATIVE_PR_AUTH_REQUIRED).
var ErrNativePRAuthRequired = errors.New("PR channels require GitHub Actions read authentication: supply GH_TOKEN or GITHUB_TOKEN for this invocation.")

func nativeActionsToken(lookup func(string) (string, bool)) (string, error) {
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		token, ok := lookup(key)
		// Rust's std::env::var ignores an environment value that is not UTF-8.
		if !ok || token == "" || !utf8.ValidString(token) {
			continue
		}
		if len(token) > 16<<10 || strings.IndexFunc(token, func(ch rune) bool { return ch < '!' || ch > '~' }) >= 0 {
			return "", ErrNativePRAuthRequired
		}
		return token, nil
	}
	return "", ErrNativePRAuthRequired
}

type nativeActionsHTTPS struct {
	client *http.Client
	token  string
}

func newNativeActionsHTTPS(client *http.Client, lookup func(string) (string, bool)) (nativeActionsHTTPS, error) {
	token, err := nativeActionsToken(lookup)
	if err != nil {
		return nativeActionsHTTPS{}, err
	}
	// Redirects must go through the per-hop host and credential checks.
	copy := *client
	copy.Jar = nil
	copy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return nativeActionsHTTPS{client: &copy, token: token}, nil
}

// NewNativeHTTPSClient is the release transport, without a credential.
func NewNativeHTTPSClient() *http.Client { return newNativeHTTPSClient() }

// NativeActionsSource is the invocation-scoped transport for PR acquisition.
type NativeActionsSource struct {
	https nativeActionsHTTPS
}

func NewNativeActionsSource(client *http.Client, lookup func(string) (string, bool)) (*NativeActionsSource, error) {
	https, err := newNativeActionsHTTPS(client, lookup)
	if err != nil {
		return nil, err
	}
	return &NativeActionsSource{https: https}, nil
}

func (s *NativeActionsSource) ReadMetadata(ctx context.Context, raw, accept string, limit int) ([]byte, string, error) {
	if !strings.HasPrefix(raw, "https://api.github.com/repos/"+repository+"/") {
		return nil, "", errors.New("release URL is not approved")
	}
	response, err := s.https.get(ctx, raw, accept, limit)
	return response.body, response.link, err
}

func (s *NativeActionsSource) ReadArtifactZIP(ctx context.Context, raw string, limit int) ([]byte, error) {
	response, err := s.https.zip(ctx, raw, limit, nil)
	return response.body, err
}

func (s *NativeActionsSource) ReadLatestAlphaManifest(ctx context.Context, target string) (NativeAlphaManifest, error) {
	// The current alpha index, record and manifest are public assets.
	// Pointer sequences are kept by the published-release source only.
	source := NativeSource{get: nativeHTTPSGet(s.https.client)}
	return source.ReadLatestAlphaManifest(ctx, target)
}

func (c nativeActionsHTTPS) get(ctx context.Context, raw, accept string, limit int) (nativeHTTPResponse, error) {
	if c.token == "" {
		return nativeHTTPResponse{}, ErrNativePRAuthRequired
	}
	return nativeHTTPSRequest(ctx, c.client, raw, accept, limit, nil, c.token, false)
}

func (c nativeActionsHTTPS) zip(ctx context.Context, raw string, limit int, observe nativeDownloadObserver) (nativeHTTPResponse, error) {
	if c.token == "" {
		return nativeHTTPResponse{}, ErrNativePRAuthRequired
	}
	initial, ok := approvedNativeReleaseURL(raw)
	if !ok || !strings.EqualFold(initial.Hostname(), "api.github.com") || initial.ForceQuery || initial.RawQuery != "" {
		return nativeHTTPResponse{}, errors.New("release URL is not approved")
	}
	path := initial.EscapedPath()
	if !strings.HasSuffix(path, "/zip") ||
		(!strings.HasPrefix(path, "/repos/"+repository+"/actions/artifacts/") &&
			!strings.HasPrefix(path, "/repos/"+previousNativeRepository+"/actions/artifacts/")) {
		return nativeHTTPResponse{}, errors.New("release URL is not approved")
	}
	return nativeHTTPSRequest(ctx, c.client, raw, "application/vnd.github+json", limit, observe, c.token, true)
}

func nativeHTTPSRequest(ctx context.Context, client *http.Client, raw, accept string,
	limit int, observe nativeDownloadObserver, token string, actionsZIP bool,
) (nativeHTTPResponse, error) {
	origin, ok := approvedNativeReleaseURL(raw)
	if !ok {
		return nativeHTTPResponse{}, errors.New("release URL is not approved")
	}
	for redirects := 0; ; redirects++ {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
		if err != nil {
			return nativeHTTPResponse{}, errors.New("invalid native release request")
		}
		request.Header.Set("User-Agent", "tmt")
		request.Header.Set("Accept", accept)
		if token != "" && strings.EqualFold(request.URL.Hostname(), "api.github.com") {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		response, err := client.Do(request)
		if err != nil {
			if ctx.Err() != nil {
				return nativeHTTPResponse{}, ctx.Err()
			}
			return nativeHTTPResponse{}, errors.New("HTTPS release request failed")
		}
		status := response.StatusCode
		if status >= 300 && status < 400 {
			location := response.Header.Get("Location")
			response.Body.Close()
			if redirects == 3 {
				return nativeHTTPResponse{}, errors.New("too many HTTPS redirects")
			}
			if location == "" {
				return nativeHTTPResponse{}, errors.New("redirect has no location")
			}
			next, ok := approvedNativeDownloadURL(location, actionsZIP)
			if !ok {
				return nativeHTTPResponse{}, errors.New("redirect location is not approved")
			}
			if !strings.EqualFold(origin.Hostname(), "api.github.com") && strings.EqualFold(next.Hostname(), "api.github.com") {
				return nativeHTTPResponse{}, errors.New("release download cannot redirect to api.github.com")
			}
			raw = next.String()
			continue
		}
		defer response.Body.Close()
		if status == http.StatusNotFound {
			return nativeHTTPResponse{}, errNativeReleaseNotFound
		}
		if status < 200 || status >= 300 {
			return nativeHTTPResponse{}, fmt.Errorf("HTTPS release request returned %d", status)
		}
		if response.ContentLength > int64(limit) {
			return nativeHTTPResponse{}, errors.New("release response exceeds its byte bound")
		}
		var input io.Reader = response.Body
		if observe != nil {
			observed := &nativeObservedReader{input: input, observe: observe}
			if response.ContentLength >= 0 {
				total := uint64(response.ContentLength)
				observed.total = &total
			}
			input = observed
		}
		body, err := io.ReadAll(io.LimitReader(input, int64(limit)+1))
		if err != nil {
			if ctx.Err() != nil {
				return nativeHTTPResponse{}, ctx.Err()
			}
			return nativeHTTPResponse{}, errors.New("could not read release response")
		}
		if len(body) > limit {
			return nativeHTTPResponse{}, errors.New("release response exceeds its byte bound")
		}
		return nativeHTTPResponse{body: body, link: response.Header.Get("Link")}, nil
	}
}
