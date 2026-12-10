package release

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The isolated tmt-go build follows its own prerelease channel: published
// (not draft) GitHub prereleases of goRepository tagged go-v<core>-alpha.<n>,
// each carrying tmt-go-<target>.tar.gz and its .sha256 (go.yml
// go-prerelease-publish). The installed layout is tmt-go-install.sh's.
const (
	goRepository         = "tmt-ninja/tmt"
	goReleaseListLimit   = 4 << 20
	goReleaseListPages   = 5
	goChecksumLimit      = 4 << 10
	goArchiveDownloadCap = nativeArchiveLimit
)

// GoArchiveFiles is the exact inventory of a tmt-go archive below its
// top directory, as the installer checks it.
var GoArchiveFiles = []string{"LICENSE", "tmt-go", "TMT-GO-INSTALL.md", "THIRD-PARTY-NOTICES.txt"}

var goTagPattern = regexp.MustCompile(`^go-v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)-alpha\.(0|[1-9][0-9]*)$`)

// GoVersion is a tmt-go prerelease version: <core>-alpha.<n>.
type GoVersion struct {
	core [3]uint64
	n    uint64
}

// ParseGoVersion reads "1.2.3-alpha.4" or its tag "go-v1.2.3-alpha.4".
func ParseGoVersion(text string) (GoVersion, bool) {
	if !strings.HasPrefix(text, "go-v") {
		text = "go-v" + text
	}
	match := goTagPattern.FindStringSubmatch(text)
	if match == nil {
		return GoVersion{}, false
	}
	var version GoVersion
	for i, part := range match[1:] {
		value, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return GoVersion{}, false
		}
		if i < 3 {
			version.core[i] = value
		} else {
			version.n = value
		}
	}
	return version, true
}

func (v GoVersion) String() string {
	return fmt.Sprintf("%d.%d.%d-alpha.%d", v.core[0], v.core[1], v.core[2], v.n)
}

func (v GoVersion) Tag() string { return "go-v" + v.String() }

// Compare orders by core, then by the alpha number.
func (v GoVersion) Compare(other GoVersion) int {
	for i := range v.core {
		if v.core[i] != other.core[i] {
			if v.core[i] < other.core[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case v.n < other.n:
		return -1
	case v.n > other.n:
		return 1
	}
	return 0
}

// GoRelease is one published tmt-go prerelease and its assets for one target.
type GoRelease struct {
	Version  GoVersion
	archive  goAsset
	checksum goAsset
	found    bool
}

type goAsset struct {
	name string
	size int64
}

type githubRelease struct {
	TagName    string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Assets     []struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	} `json:"assets"`
}

// GoSource reads tmt-go prereleases over HTTPS from approved GitHub hosts.
type GoSource struct {
	get nativeReleaseGet
}

// NewGoSource reads anonymously, or with GH_TOKEN or GITHUB_TOKEN when one
// is set: the token goes only to api.github.com (nativeHTTPSRequest), which
// lifts the anonymous rate limit on shared hosts such as CI runners.
func NewGoSource(lookup func(string) (string, bool)) *GoSource {
	return NewGoSourceWithClient(newNativeHTTPSClient(), lookup)
}

// NewGoSourceWithClient is NewGoSource over another HTTPS client and
// environment; tests point one at a loopback release server.
func NewGoSourceWithClient(client *http.Client, lookup func(string) (string, bool)) *GoSource {
	token, _ := nativeActionsToken(lookup)
	return &GoSource{get: func(ctx context.Context, raw, accept string, limit int, observe nativeDownloadObserver) ([]byte, error) {
		response, err := nativeHTTPSRequest(ctx, client, raw, accept, limit, observe, token, false)
		return response.body, err
	}}
}

var errGoReleaseUnavailable = errors.New("Could not read the tmt-go prereleases from GitHub. Nothing was changed.")

// Newest returns the highest published go-v prerelease that has an archive
// for target.
func (s *GoSource) Newest(ctx context.Context, target string) (GoRelease, error) {
	var newest GoRelease
	for page := 1; page <= goReleaseListPages; page++ {
		url := fmt.Sprintf("https://api.github.com/repos/%s/releases?per_page=100&page=%d", goRepository, page)
		body, err := s.get(ctx, url, "application/vnd.github+json", goReleaseListLimit, nil)
		if err != nil {
			if ctx.Err() != nil {
				return GoRelease{}, ctx.Err()
			}
			return GoRelease{}, errGoReleaseUnavailable
		}
		var releases []githubRelease
		if err := json.Unmarshal(body, &releases); err != nil {
			return GoRelease{}, errGoReleaseUnavailable
		}
		for _, candidate := range releases {
			release, ok := goCandidate(candidate, target)
			if ok && release.found && (!newest.found || release.Version.Compare(newest.Version) > 0) {
				newest = release
			}
		}
		if len(releases) < 100 {
			break
		}
	}
	if !newest.found {
		return GoRelease{}, fmt.Errorf("No published tmt-go prerelease has an archive for %s. Nothing was changed.", target)
	}
	return newest, nil
}

// Exact returns the published prerelease of version and its target assets.
func (s *GoSource) Exact(ctx context.Context, version GoVersion, target string) (GoRelease, error) {
	url := fmt.Sprintf("https://api.github.com/repos/%s/releases/tags/%s", goRepository, version.Tag())
	body, err := s.get(ctx, url, "application/vnd.github+json", goReleaseListLimit, nil)
	if errors.Is(err, errNativeReleaseNotFound) {
		return GoRelease{}, fmt.Errorf("No published tmt-go prerelease %s. Nothing was changed.", version.Tag())
	}
	if err != nil {
		if ctx.Err() != nil {
			return GoRelease{}, ctx.Err()
		}
		return GoRelease{}, errGoReleaseUnavailable
	}
	var candidate githubRelease
	if err := json.Unmarshal(body, &candidate); err != nil {
		return GoRelease{}, errGoReleaseUnavailable
	}
	release, ok := goCandidate(candidate, target)
	if !ok || release.Version != version {
		return GoRelease{}, fmt.Errorf("No published tmt-go prerelease %s. Nothing was changed.", version.Tag())
	}
	if !release.found {
		return GoRelease{}, fmt.Errorf("tmt-go %s has no archive for %s. Nothing was changed.", version, target)
	}
	return release, nil
}

// goCandidate keeps a published prerelease with a go-v tag; found reports
// whether it carries both of target's assets.
func goCandidate(candidate githubRelease, target string) (GoRelease, bool) {
	if candidate.Draft || !candidate.Prerelease {
		return GoRelease{}, false
	}
	version, ok := ParseGoVersion(candidate.TagName)
	if !ok || !strings.HasPrefix(candidate.TagName, "go-v") {
		return GoRelease{}, false
	}
	release := GoRelease{Version: version}
	archive := "tmt-go-" + target + ".tar.gz"
	var archiveFound, checksumFound bool
	for _, asset := range candidate.Assets {
		switch asset.Name {
		case archive:
			release.archive, archiveFound = goAsset{name: asset.Name, size: asset.Size}, true
		case archive + ".sha256":
			release.checksum, checksumFound = goAsset{name: asset.Name, size: asset.Size}, true
		}
	}
	release.found = archiveFound && checksumFound && release.archive.size > 0 &&
		release.archive.size <= goArchiveDownloadCap && release.checksum.size > 0 && release.checksum.size <= goChecksumLimit
	return release, true
}

// Acquire downloads the release's archive for its target, checks its size
// against the release's asset record and its SHA-256 against the published
// checksum asset, then returns the archive's files by name. Nothing is
// written anywhere.
func (s *GoSource) Acquire(ctx context.Context, release GoRelease) (map[string][]byte, error) {
	if !release.found {
		return nil, errors.New("The tmt-go release has no archive for this platform. Nothing was changed.")
	}
	base := "https://github.com/" + goRepository + "/releases/download/" + release.Version.Tag() + "/"
	sum, err := s.get(ctx, base+release.checksum.name, "application/octet-stream", goChecksumLimit, nil)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("Could not download the tmt-go checksum. Nothing was changed.")
	}
	digest, err := goChecksum(sum, release.archive.name)
	if err != nil {
		return nil, err
	}
	archive, err := s.get(ctx, base+release.archive.name, "application/octet-stream", int(release.archive.size), nil)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("Could not download the tmt-go archive, or it exceeds its published size. Nothing was changed.")
	}
	if int64(len(archive)) != release.archive.size {
		return nil, errors.New("The downloaded tmt-go archive has the wrong size. Nothing was changed.")
	}
	actual := sha256.Sum256(archive)
	if hex.EncodeToString(actual[:]) != digest {
		return nil, errors.New("The downloaded tmt-go archive has the wrong SHA-256. Nothing was changed.")
	}
	return goArchiveFiles(archive, strings.TrimSuffix(release.archive.name, ".tar.gz"))
}

// goChecksum reads "<sha256> *<name>" (go-native-artifact.sh), one line.
func goChecksum(body []byte, name string) (string, error) {
	invalid := errors.New("The published tmt-go checksum is not valid. Nothing was changed.")
	lines := strings.Split(strings.TrimRight(string(body), "\n"), "\n")
	if len(lines) != 1 {
		return "", invalid
	}
	fields := strings.Fields(lines[0])
	if len(fields) != 2 || strings.TrimPrefix(fields[1], "*") != name {
		return "", invalid
	}
	digest := fields[0]
	if decoded, err := hex.DecodeString(digest); err != nil || len(decoded) != sha256.Size || strings.ToLower(digest) != digest {
		return "", invalid
	}
	return digest, nil
}

// goArchiveFiles requires exactly <top>/ and GoArchiveFiles inside it, each a
// regular file, as tmt-go-install.sh does.
func goArchiveFiles(compressed []byte, top string) (map[string][]byte, error) {
	files := make(map[string][]byte, len(GoArchiveFiles))
	seenTop := false
	err := WalkNativeArchive(compressed, func(header *tar.Header, body io.Reader) error {
		unexpected := fmt.Errorf("The tmt-go archive has unexpected contents (%q). Nothing was changed.", header.Name)
		if header.Name == top+"/" {
			if header.Typeflag != tar.TypeDir || seenTop {
				return unexpected
			}
			seenTop = true
			return nil
		}
		name, ok := strings.CutPrefix(header.Name, top+"/")
		if _, seen := files[name]; !ok || seen || header.Typeflag != tar.TypeReg || !slices.Contains(GoArchiveFiles, name) {
			return unexpected
		}
		var data bytes.Buffer
		if _, err := io.Copy(&data, body); err != nil {
			return err
		}
		files[name] = data.Bytes()
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !seenTop || len(files) != len(GoArchiveFiles) {
		return nil, errors.New("The tmt-go archive holds no complete tmt-go install. Nothing was changed.")
	}
	return files, nil
}
