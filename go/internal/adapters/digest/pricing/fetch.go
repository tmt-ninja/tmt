package pricing

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const publicPricingURL = "https://raw.githubusercontent.com/tmt-ninja/tmt/main/extensions/tmt-digest/pricing/pricing-v2.json"
const refreshSpacing = 30_000

func pricingTarget(value string, present bool) (*url.URL, bool) {
	if !present {
		value = publicPricingURL
	}
	if len(value) > 512 || strings.IndexFunc(value, func(ch rune) bool { return ch < 0x21 || ch > 0x7e }) >= 0 {
		return nil, false
	}
	address, err := url.ParseRequestURI(value)
	if err != nil || address.Hostname() == "" || address.User != nil {
		return nil, false
	}
	if strings.HasPrefix(value, "https://") {
		return address, false
	}
	if strings.HasPrefix(value, "http://") {
		switch address.Hostname() {
		case "localhost", "127.0.0.1", "::1":
			return address, true
		}
	}
	return nil, false
}

// Refresh is used only by status. Other reports resolve the existing prices
// without network access or cache writes.
func Refresh(ctx context.Context, dataRoot, version string, now uint64) Resolved {
	state := readCache(dataRoot)
	fallback := state.resolve()
	if !filepath.IsAbs(dataRoot) || !core.ValidJSSafeInteger(now) ||
		(state.Attempted != nil && now >= *state.Attempted && now-*state.Attempted < refreshSpacing) {
		return fallback
	}
	address, local := pricingTarget(os.LookupEnv("TMT_DIGEST_PRICING_URL"))
	if address == nil {
		return fallback
	}
	data := fetchPricing(ctx, address, local, version)
	table := Parse(data)
	next := cacheState{Version: 2, Attempted: &now}
	if fallback.origin == "cached" {
		next.Fetched, next.File = state.Fetched, state.File
	}
	if table != nil && table.follows(BuiltIn()) && (state.table == nil || table.follows(state.table)) {
		next.Fetched, next.File = &now, data
		fallback = Resolved{Table: table, origin: "fetched", fetchedAtMs: &now}
	}
	_ = writeCache(dataRoot, next)
	return fallback
}

func fetchPricing(ctx context.Context, address *url.URL, local bool, version string) []byte {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	transport := &http.Transport{DisableKeepAlives: true}
	if !local {
		transport.Proxy = http.ProxyFromEnvironment
	}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
	if err != nil {
		return nil
	}
	request.Header.Set("User-Agent", "tmt-digest/"+version)
	response, err := client.Do(request)
	if err != nil {
		return nil
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxPriceFile+1))
	if err != nil || len(body) > maxPriceFile {
		return nil
	}
	return body
}

func writeCache(root string, state cacheState) error {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	digest := filepath.Join(root, "digest")
	directory := filepath.Join(digest, "pricing")
	for _, path := range []string{digest, directory} {
		if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return errors.New("the price cache directory is not private")
		}
	}
	want, err := os.Lstat(directory)
	if err != nil {
		return err
	}
	dir, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer dir.Close()
	fd, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer fd.Close()
	actual, err := fd.Stat()
	if err != nil || !os.SameFile(want, actual) || actual.Mode().Perm()&0077 != 0 {
		return errors.New("the price cache directory changed")
	}
	data, err := output.Marshal(state)
	if err != nil {
		return err
	}
	removeStalePricingFiles(dir, fd)
	temporary := fmt.Sprintf(".%s.%d", cachePath, os.Getpid())
	file, err := sys.OpenEntryNoFollow(fd, temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer dir.Remove(temporary)
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := dir.Rename(temporary, cachePath); err != nil {
		return err
	}
	return fd.Sync()
}

func removeStalePricingFiles(dir *os.Root, fd *os.File) {
	prefix := "." + cachePath + "."
	cutoff := time.Now().Add(-time.Minute)
	for {
		names, err := fd.Readdirnames(32)
		for _, name := range names {
			pid, matches := strings.CutPrefix(name, prefix)
			if !matches || pid == "" || strings.IndexFunc(pid, func(ch rune) bool { return ch < '0' || ch > '9' }) >= 0 {
				continue
			}
			info, err := dir.Lstat(name)
			if err == nil && info.Mode().IsRegular() && info.ModTime().Before(cutoff) {
				_ = dir.Remove(name)
			}
		}
		if err != nil {
			return
		}
	}
}
