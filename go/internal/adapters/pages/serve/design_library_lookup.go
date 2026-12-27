package serve

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// The Libraries dialog's autocomplete (#7826): owner-only lookups on the npm
// registry (libraryHosts). The caller sends only checked text; replies are
// plain names, exact versions and descriptions the dialog shows as text. A
// picked version is only ever a string the exact intake checks again
// (validLibraryVersion) and fetches from esm.sh, pinning its own sha256:
// nothing here is a download URL or an integrity value, and nothing is stored.
const (
	libraryLookupPath   = "/api/design-libraries/lookup"
	librarySearchBytes  = 128 << 10 // ten search results with their descriptions
	libraryTagsBytes    = 8 << 10   // one package's dist-tags
	libraryListBytes    = 4 << 20   // abbreviated metadata, for the full version list
	librarySearchSize   = 10
	libraryTagCount     = 16
	libraryVersionCount = 200
	libraryDescription  = 200
)

var librarySearchText = regexp.MustCompile(`^[a-z0-9@/._-][a-z0-9@/._ -]{0,63}$`)

// libraryLookupRequest asks for exactly one of a search, a package's tags, or
// (with all) its full version list.
type libraryLookupRequest struct {
	Search  string `json:"search,omitempty"`
	Package string `json:"package,omitempty"`
	All     bool   `json:"all,omitempty"`
}

type librarySuggestion struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
}

type libraryLookupResult struct {
	Packages []librarySuggestion `json:"packages,omitempty"`
	Tags     map[string]string   `json:"tags,omitempty"`
	Versions []string            `json:"versions,omitempty"`
}

func registryURL(path, query string) url.URL {
	return url.URL{Scheme: "https", Host: libraryRegistryHost, Path: path, RawQuery: query}
}

func (f libraryFetcher) lookupBody(ctx context.Context, body []byte) (libraryLookupResult, error) {
	var request libraryLookupRequest
	if strict(body, &request) != nil {
		return libraryLookupResult{}, codedError{status: 400, code: "invalid-intake"}
	}
	ctx, cancel := context.WithTimeout(ctx, libraryDeadline)
	defer cancel()
	return f.lookup(ctx, request)
}

func (f libraryFetcher) lookup(ctx context.Context, request libraryLookupRequest) (libraryLookupResult, error) {
	switch {
	case request.Search != "" && request.Package == "" && !request.All:
		if !librarySearchText.MatchString(request.Search) {
			return libraryLookupResult{}, libraryInvalid
		}
		return f.search(ctx, request.Search)
	case request.Search == "" && validLibraryPackageName(request.Package):
		if request.All {
			return f.versions(ctx, request.Package)
		}
		return f.tags(ctx, request.Package)
	}
	return libraryLookupResult{}, libraryInvalid
}

func (f libraryFetcher) search(ctx context.Context, text string) (libraryLookupResult, error) {
	query := url.Values{"text": {text}, "size": {"10"}}.Encode()
	raw, err := f.fetch(ctx, registryURL("/-/v1/search", query), librarySearchBytes, "application/json", "application/json")
	if err != nil {
		return libraryLookupResult{}, err
	}
	var reply struct {
		Objects []struct {
			Package struct {
				Name        string `json:"name"`
				Version     string `json:"version"`
				Description string `json:"description"`
			} `json:"package"`
		} `json:"objects"`
	}
	if json.Unmarshal(raw, &reply) != nil {
		return libraryLookupResult{}, libraryBadBody
	}
	var out libraryLookupResult
	for _, o := range reply.Objects {
		p := o.Package
		if len(out.Packages) == librarySearchSize || !validLibraryPackageName(p.Name) || !validLibraryVersion(p.Version) {
			continue
		}
		out.Packages = append(out.Packages, librarySuggestion{Name: p.Name, Version: p.Version, Description: clip(p.Description, libraryDescription)})
	}
	// The package named exactly comes first.
	slices.SortStableFunc(out.Packages, func(a, b librarySuggestion) int {
		switch {
		case a.Name == text && b.Name != text:
			return -1
		case b.Name == text && a.Name != text:
			return 1
		}
		return 0
	})
	return out, nil
}

func (f libraryFetcher) tags(ctx context.Context, name string) (libraryLookupResult, error) {
	raw, err := f.fetch(ctx, registryURL("/-/package/"+name+"/dist-tags", ""), libraryTagsBytes, "application/json", "application/json")
	if err != nil {
		return libraryLookupResult{}, err
	}
	var tags map[string]string
	if json.Unmarshal(raw, &tags) != nil {
		return libraryLookupResult{}, libraryBadBody
	}
	out := libraryLookupResult{Tags: map[string]string{}}
	names := make([]string, 0, len(tags))
	for tag := range tags {
		names = append(names, tag)
	}
	slices.Sort(names)
	for _, tag := range names {
		if len(out.Tags) < libraryTagCount && libraryNamePart.MatchString(tag) && validLibraryVersion(tags[tag]) {
			out.Tags[tag] = tags[tag]
		}
	}
	return out, nil
}

// versions reads the keys of the abbreviated metadata's versions object and
// returns the newest releases first; nothing else of the document is kept.
func (f libraryFetcher) versions(ctx context.Context, name string) (libraryLookupResult, error) {
	raw, err := f.fetch(ctx, registryURL("/"+name, ""), libraryListBytes, "application/vnd.npm.install-v1+json", "application/vnd.npm.install-v1+json", "application/json")
	if err != nil {
		return libraryLookupResult{}, err
	}
	dec := jsontext.NewDecoder(bytes.NewReader(raw))
	var versions []string
	if tok, err := dec.ReadToken(); err != nil || tok.Kind() != '{' {
		return libraryLookupResult{}, libraryBadBody
	}
	for dec.PeekKind() != '}' {
		key, err := dec.ReadToken()
		if err != nil {
			return libraryLookupResult{}, libraryBadBody
		}
		if key.String() != "versions" || dec.PeekKind() != '{' {
			if dec.SkipValue() != nil {
				return libraryLookupResult{}, libraryBadBody
			}
			continue
		}
		if _, err := dec.ReadToken(); err != nil {
			return libraryLookupResult{}, libraryBadBody
		}
		for dec.PeekKind() != '}' {
			token, err := dec.ReadToken()
			if err != nil {
				return libraryLookupResult{}, libraryBadBody
			}
			v := token.String() // read before the decoder moves on
			if dec.SkipValue() != nil {
				return libraryLookupResult{}, libraryBadBody
			}
			if validLibraryVersion(v) {
				versions = append(versions, v)
			}
		}
		if _, err := dec.ReadToken(); err != nil {
			return libraryLookupResult{}, libraryBadBody
		}
	}
	slices.SortFunc(versions, compareLibraryVersions)
	slices.Reverse(versions)
	if len(versions) > libraryVersionCount {
		versions = versions[:libraryVersionCount]
	}
	return libraryLookupResult{Versions: versions}, nil
}

// compareLibraryVersions orders exact versions by release, a prerelease
// before its release, and prereleases by their text.
func compareLibraryVersions(a, b string) int {
	coreA, pa, preA := strings.Cut(a, "-")
	coreB, pb, preB := strings.Cut(b, "-")
	ra, _ := libraryRelease(coreA)
	rb, _ := libraryRelease(coreB)
	for i := range ra {
		if ra[i] != rb[i] {
			if ra[i] < rb[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case preA == preB:
		return strings.Compare(pa, pb)
	case preA:
		return -1
	}
	return 1
}

func clip(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > limit {
		return string(r[:limit-1]) + "…"
	}
	return text
}
