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
	return parsed, slices.Contains(hosts, host)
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

func nativeHTTPSGet(client *http.Client) nativeReleaseGet {
	return func(ctx context.Context, raw, accept string, limit int, observe nativeDownloadObserver) ([]byte, error) {
		origin, ok := approvedNativeReleaseURL(raw)
		if !ok {
			return nil, errors.New("release URL is not approved")
		}
		for redirects := 0; ; redirects++ {
			request, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
			if err != nil {
				return nil, errors.New("invalid native release request")
			}
			request.Header.Set("User-Agent", "tmt")
			request.Header.Set("Accept", accept)
			response, err := client.Do(request)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, errors.New("HTTPS release request failed")
			}
			status := response.StatusCode
			if status >= 300 && status < 400 {
				location := response.Header.Get("Location")
				response.Body.Close()
				if redirects == 3 {
					return nil, errors.New("too many HTTPS redirects")
				}
				if location == "" {
					return nil, errors.New("redirect has no location")
				}
				next, ok := approvedNativeReleaseURL(location)
				if !ok {
					return nil, errors.New("redirect location is not approved")
				}
				if !strings.EqualFold(origin.Hostname(), "api.github.com") && strings.EqualFold(next.Hostname(), "api.github.com") {
					return nil, errors.New("release download cannot redirect to api.github.com")
				}
				raw = next.String()
				continue
			}
			defer response.Body.Close()
			if status == http.StatusNotFound {
				return nil, errNativeReleaseNotFound
			}
			if status < 200 || status >= 300 {
				return nil, fmt.Errorf("HTTPS release request returned %d", status)
			}
			if response.ContentLength > int64(limit) {
				return nil, errors.New("release response exceeds its byte bound")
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
					return nil, ctx.Err()
				}
				return nil, errors.New("could not read release response")
			}
			if len(body) > limit {
				return nil, errors.New("release response exceeds its byte bound")
			}
			return body, nil
		}
	}
}
