package serve

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	libraryDeadline    = 4 * time.Second
	libraryStubBytes   = 4 << 10
	librarySourceBytes = 256 << 10
)

const libraryIntakePath = "/api/design-libraries/intake"

var (
	libraryInvalid     = codedError{status: 400, code: "invalid-package"}
	libraryTimeout     = codedError{status: 504, code: "intake-deadline"}
	libraryUnavailable = codedError{status: 502, code: "package-unavailable"}
	libraryRedirect    = codedError{status: 502, code: "intake-redirect"}
	libraryBadEntry    = codedError{status: 502, code: "unsupported-package-entry"}
	libraryBadBody     = codedError{status: 502, code: "invalid-package-body"}
	libraryTooLarge    = codedError{status: 413, code: "package-too-large"}
)

// No environment proxy, cookie jar or reusable connection. A GET is never
// replayed on a stale pooled connection and redirects never reach a transport.
var designLibraryHTTP = libraryHTTP(libraryTransport())

func libraryTransport() *http.Transport {
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	return &http.Transport{
		Protocols:              protocols,
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: 32 << 10,
	}
}

func libraryHTTP(transport http.RoundTripper) *http.Client {
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

type libraryFetcher struct{ client *http.Client }

// Only the validated package and version come from the caller. Both URLs stay on esm.sh.
func (f libraryFetcher) get(ctx context.Context, endpoint url.URL, limit int64) ([]byte, error) {
	if ctx.Err() != nil {
		return nil, libraryFetchError(ctx, libraryUnavailable)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, libraryUnavailable
	}
	req.Header.Set("User-Agent", "TMT Colab")
	req.Header.Set("Accept", "application/javascript")
	res, err := f.client.Do(req)
	if err != nil {
		return nil, libraryFetchError(ctx, libraryUnavailable)
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode >= 300 && res.StatusCode <= 399:
		return nil, libraryRedirect
	case res.StatusCode != http.StatusOK:
		return nil, libraryUnavailable
	}
	contentType, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || contentType != "application/javascript" && contentType != "text/javascript" {
		return nil, libraryBadBody
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, libraryFetchError(ctx, libraryBadBody)
	}
	if int64(len(raw)) > limit {
		return nil, libraryTooLarge
	}
	if len(raw) == 0 || !utf8.Valid(raw) {
		return nil, libraryBadBody
	}
	if err := ctx.Err(); err != nil {
		return nil, libraryFetchError(ctx, libraryUnavailable)
	}
	return raw, nil
}

func libraryFetchError(ctx context.Context, fallback error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return libraryTimeout
	}
	return fallback
}

var libraryNamePart = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
var libraryVersionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[[:alnum:]-]+(\.[[:alnum:]-]+)*)?$`)
var libraryStubSelector = regexp.MustCompile(`^X-[A-Za-z0-9_-]{1,128}$`)

func validLibraryPackageName(name string) bool {
	if len(name) > 214 {
		return false
	}
	if scoped, ok := strings.CutPrefix(name, "@"); ok {
		scope, packageName, found := strings.Cut(scoped, "/")
		return found && libraryNamePart.MatchString(scope) && libraryNamePart.MatchString(packageName)
	}
	return libraryNamePart.MatchString(name)
}

func validLibraryVersion(version string) bool {
	if len(version) > 64 || !libraryVersionPattern.MatchString(version) {
		return false
	}
	_, suffix, _ := strings.Cut(version, "-")
	for part := range strings.SplitSeq(suffix, ".") {
		if len(part) > 1 && part[0] == '0' && strings.Trim(part, "0123456789") == "" {
			return false
		}
	}
	return true
}

type libraryIntakeRequest struct {
	Package string `json:"package"`
	Version string `json:"version"`
}

type libraryIntakeSource struct {
	Package   string `json:"package"`
	Version   string `json:"version"`
	SourceURL string `json:"sourceUrl"`
	Source    string `json:"source"`
}

func (f libraryFetcher) intakeBody(ctx context.Context, body []byte) (libraryIntakeSource, error) {
	var req struct {
		Package *string `json:"package"`
		Version *string `json:"version"`
	}
	if strict(body, &req) != nil || req.Package == nil || req.Version == nil {
		return libraryIntakeSource{}, codedError{status: 400, code: "invalid-intake"}
	}
	ctx, cancel := context.WithTimeout(ctx, libraryDeadline)
	defer cancel()
	return f.intake(ctx, libraryIntakeRequest{*req.Package, *req.Version})
}

func (f libraryFetcher) intake(ctx context.Context, request libraryIntakeRequest) (libraryIntakeSource, error) {
	if !validLibraryPackageName(request.Package) || !validLibraryVersion(request.Version) {
		return libraryIntakeSource{}, libraryInvalid
	}
	exact := request.Package + "@" + request.Version
	esm := url.URL{
		Scheme:   "https",
		Host:     "esm.sh",
		Path:     "/" + exact,
		RawQuery: "bundle&external=react,react-dom&target=es2022",
	}
	entry, err := f.get(ctx, esm, libraryStubBytes)
	if err != nil {
		return libraryIntakeSource{}, err
	}
	path, err := libraryStubPath(string(entry), exact)
	if err != nil {
		return libraryIntakeSource{}, err
	}
	bundle := esm
	bundle.Path, bundle.RawQuery = path, ""
	source, err := f.get(ctx, bundle, librarySourceBytes)
	if err != nil {
		return libraryIntakeSource{}, err
	}
	return libraryIntakeSource{request.Package, request.Version, esm.String(), string(source)}, nil
}

// An entry may repeat the same terminal file as a default re-export.
func libraryStubPath(entry, exact string) (string, error) {
	var lines []string
	for raw := range strings.SplitSeq(entry, "\n") {
		if line := strings.TrimSpace(raw); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) != 0 && strings.HasPrefix(lines[0], "/* esm.sh - ") && strings.HasSuffix(lines[0], " */") {
		lines = lines[1:]
	}
	if len(lines) < 1 || len(lines) > 2 {
		return "", libraryBadEntry
	}
	path, prefix := strings.CutPrefix(lines[0], `export * from "`)
	path, suffix := strings.CutSuffix(path, `";`)
	if !prefix || !suffix || len(lines) == 2 && lines[1] != `export { default } from "`+path+`";` {
		return "", libraryBadEntry
	}
	tail, local := strings.CutPrefix(path, "/"+exact+"/")
	selector, file, split := strings.Cut(tail, "/")
	stem, target := strings.CutPrefix(file, "es2022/")
	stem, bundled := strings.CutSuffix(stem, ".bundle.mjs")
	if !local || !split || !libraryStubSelector.MatchString(selector) ||
		!target || !bundled || !libraryNamePart.MatchString(stem) || strings.Contains(stem, "..") {
		return "", libraryBadEntry
	}
	return path, nil
}
