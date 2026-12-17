package serve

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// One library's bytes (#8033), design/systems/compiler.mjs USER_LIBRARY_BYTES:
// the one Go place for it. A release's total (USER_LIBRARY_TOTAL_BYTES) is
// enforced where libraries are lowered and released, not on a single fetch.
const userLibraryBytes = 1 << 20

const (
	libraryDeadline    = 4 * time.Second
	libraryStubBytes   = 4 << 10
	librarySourceBytes = userLibraryBytes
)

const libraryIntakePath = "/api/design-libraries/intake"

// The hosts library work may reach, the one list (#7826): esm.sh serves the
// code the intake pins by sha256; the npm registry only answers the dialog's
// lookups, whose names and versions then go through the same exact intake.
const (
	libraryCodeHost     = "esm.sh"
	libraryRegistryHost = "registry.npmjs.org"
)

var libraryHosts = []string{libraryCodeHost, libraryRegistryHost}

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
	return f.fetch(ctx, endpoint, limit, "application/javascript", "application/javascript", "text/javascript")
}

// fetch reads one bounded response of an allowed media type, counting the
// bytes received whatever Content-Length says.
func (f libraryFetcher) fetch(ctx context.Context, endpoint url.URL, limit int64, accept string, types ...string) ([]byte, error) {
	if endpoint.Scheme != "https" || !slices.Contains(libraryHosts, endpoint.Host) {
		return nil, libraryUnavailable
	}
	if ctx.Err() != nil {
		return nil, libraryFetchError(ctx, libraryUnavailable)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, libraryUnavailable
	}
	req.Header.Set("User-Agent", "TMT Colab")
	req.Header.Set("Accept", accept)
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
	if err != nil || !slices.Contains(types, contentType) {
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

// The peer modules a library may import from esm.sh (#8033): one instance each,
// taken through this same intake. Nothing else may be fetched as a peer.
var libraryPeers = map[string]bool{"@emotion/react": true, "@emotion/styled": true}

var libraryCaretRange = regexp.MustCompile(`^\^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[[:alnum:]-]+(\.[[:alnum:]-]+)*)?$`)

// libraryRelease is a version's major, minor and patch, or false for a
// prerelease: a peer always resolves to a release.
func libraryRelease(version string) ([3]int, bool) {
	var out [3]int
	core, pre, _ := strings.Cut(version, "-")
	if pre != "" && !strings.HasPrefix(version, "^") {
		return out, false
	}
	for i, part := range strings.SplitN(strings.TrimPrefix(core, "^"), ".", 3) {
		n := 0
		for _, c := range part {
			n = n*10 + int(c-'0')
			if n > 1<<30 {
				return out, false
			}
		}
		out[i] = n
	}
	return out, true
}

// librarySatisfies reports whether a release is in a caret range, as npm reads
// one: at least the range's version, below its next breaking version.
func librarySatisfies(version, caret string) bool {
	v, okV := libraryRelease(version)
	base, okB := libraryRelease(caret)
	if !okV || !okB {
		return false
	}
	for i := range 3 {
		if v[i] != base[i] {
			if v[i] < base[i] {
				return false
			}
			break
		}
	}
	switch {
	case base[0] > 0:
		return v[0] == base[0]
	case base[1] > 0:
		return v[0] == 0 && v[1] == base[1]
	default:
		return v == base
	}
}

// resolvePeer reads, once, the exact release esm.sh serves for an allowlisted
// peer's caret range: the range stub's own path names it. The caller records it.
func (f libraryFetcher) resolvePeer(ctx context.Context, name, caret string) (string, error) {
	if !libraryPeers[name] || len(caret) > 64 || !libraryCaretRange.MatchString(caret) {
		return "", libraryInvalid
	}
	stub := url.URL{
		Scheme:   "https",
		Host:     libraryCodeHost,
		Path:     "/" + name + "@" + caret,
		RawQuery: "bundle&external=react,react-dom&target=es2022",
	}
	entry, err := f.get(ctx, stub, libraryStubBytes)
	if err != nil {
		return "", err
	}
	_, rest, found := strings.Cut(string(entry), `export * from "/`+name+"@")
	version, _, slash := strings.Cut(rest, "/")
	if !found || !slash || !validLibraryVersion(version) || !librarySatisfies(version, caret) {
		return "", libraryBadEntry
	}
	if _, err := libraryStubPath(string(entry), name+"@"+version); err != nil {
		return "", err
	}
	return version, nil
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
		// A peer's caret range (#8033) in place of an exact version.
		Range *string `json:"range"`
	}
	if strict(body, &req) != nil || req.Package == nil || (req.Version == nil) == (req.Range == nil) {
		return libraryIntakeSource{}, codedError{status: 400, code: "invalid-intake"}
	}
	ctx, cancel := context.WithTimeout(ctx, libraryDeadline)
	defer cancel()
	version := ""
	if req.Range != nil {
		resolved, err := f.resolvePeer(ctx, *req.Package, *req.Range)
		if err != nil {
			return libraryIntakeSource{}, err
		}
		version = resolved
	} else {
		version = *req.Version
	}
	return f.intake(ctx, libraryIntakeRequest{*req.Package, version})
}

func (f libraryFetcher) intake(ctx context.Context, request libraryIntakeRequest) (libraryIntakeSource, error) {
	if !validLibraryPackageName(request.Package) || !validLibraryVersion(request.Version) {
		return libraryIntakeSource{}, libraryInvalid
	}
	exact := request.Package + "@" + request.Version
	esm := url.URL{
		Scheme:   "https",
		Host:     libraryCodeHost,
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

// ValidLibraryPackage is the intake's rule for a package name and exact
// version, shared by the CLI's proposals (#8034).
func ValidLibraryPackage(name, version string) bool {
	return validLibraryPackageName(name) && validLibraryVersion(version)
}
