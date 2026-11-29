package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"io"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

const nativeExpandedLimit = 128 << 20
const nativeEntryLimit = 2048

var nativeCLIInventory = []string{"LICENSE", "NATIVE-INSTALL.md", "THIRD-PARTY-NOTICES.txt", "tmt"}

type NativeProgress struct {
	Kind          string
	Version       string
	ArchiveBytes  uint64
	ReceivedBytes uint64
	TotalBytes    *uint64
}

type NativeCandidate struct {
	metadata NativeUpgradeMetadata
	files    map[string][]byte
}

type NativeReleaseEvidence struct {
	Channel        NativeChannel
	Version        string
	ArchiveName    string
	ArchiveSHA256  string
	ManifestSHA256 string
	ReleaseID      uint64
	Target         string
}

// VerifiedPayload returns authenticated release provenance and an independent
// copy of the verified files. The zero candidate has no publishable payload.
func (c NativeCandidate) VerifiedPayload() (NativeReleaseEvidence, map[string][]byte) {
	m := c.metadata
	files := make(map[string][]byte, len(c.files))
	for name, body := range c.files {
		files[name] = slices.Clone(body)
	}
	return NativeReleaseEvidence{
		Channel: m.Channel, Version: m.version, ArchiveName: m.archive.Name,
		ArchiveSHA256: m.archive.SHA256, ManifestSHA256: m.manifestSHA,
		ReleaseID: m.releaseID, Target: m.target,
	}, files
}

func (c NativeCandidate) Executable() []byte { return slices.Clone(c.files["tmt"]) }

func NativeTarget(goos, goarch string) (string, bool) {
	var cpu, platform string
	switch goarch {
	case "arm64":
		cpu = "aarch64"
	case "amd64":
		cpu = "x86_64"
	default:
		return "", false
	}
	switch goos {
	case "darwin":
		platform = "apple-darwin"
	case "linux":
		platform = "unknown-linux-musl"
	default:
		return "", false
	}
	return cpu + "-" + platform, true
}

// Acquire verifies an exact previewed native archive and never executes it.
// Go build identity and flavor are checked before the executable is exposed.
func (s *NativeSource) Acquire(ctx context.Context, metadata NativeUpgradeMetadata, observe func(NativeProgress)) (NativeCandidate, error) {
	version, versionErr := parseNativeVersion(metadata.version)
	if versionErr != nil || version.channel() != metadata.Channel || metadata.archive.Name == "" || metadata.ArchiveName != metadata.archive.Name ||
		metadata.ArchiveBytes != uint64(metadata.archive.Size) || metadata.Version != metadata.version ||
		metadata.releaseID == 0 || !lowerHex(metadata.manifestSHA, 64) ||
		!slices.Contains(nativeTargets[:], metadata.target) {
		return NativeCandidate{}, errors.New("Native upgrade requires verified release metadata.")
	}
	if observe == nil {
		observe = func(NativeProgress) {}
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	observe(NativeProgress{Kind: "selected", Version: metadata.Version, ArchiveBytes: metadata.ArchiveBytes})
	body, err := s.fetchAsset(ctx, metadata.archive, func(received uint64, total *uint64) {
		observe(NativeProgress{Kind: "download", ReceivedBytes: received, TotalBytes: total})
	})
	if err != nil {
		return NativeCandidate{}, err
	}
	observe(NativeProgress{Kind: "downloaded"})
	observe(NativeProgress{Kind: "verifying"})
	files, err := decodeNativeCLIArchive(metadata, body)
	if err != nil {
		return NativeCandidate{}, err
	}
	if err := CheckNativeGoExecutable(bytes.NewReader(files["tmt"])); err != nil {
		return NativeCandidate{}, err
	}
	observe(NativeProgress{Kind: "verified"})
	return NativeCandidate{metadata: metadata, files: files}, nil
}

// CheckNativeGoExecutable identifies the TMT Go command and this binary's
// target and flavor without launching candidate code.
func CheckNativeGoExecutable(binary io.ReaderAt) error {
	info, err := buildinfo.Read(binary)
	if err != nil || info.Path != "github.com/tmt-ninja/tmt/go/cmd/tmt-go" ||
		info.Main.Path != "github.com/tmt-ninja/tmt/go" {
		return errors.New("Native archive does not contain the TMT Go executable. Nothing was changed.")
	}
	var osName, architecture, tags string
	for _, setting := range info.Settings {
		switch setting.Key {
		case "GOOS":
			osName = setting.Value
		case "GOARCH":
			architecture = setting.Value
		case "-tags":
			tags = setting.Value
		}
	}
	native := slices.Contains(strings.FieldsFunc(tags, func(r rune) bool { return unicode.IsSpace(r) || r == ',' }), "nativecompat")
	if osName != runtime.GOOS || architecture != runtime.GOARCH || native != flavor.NativeCompatible {
		return errors.New("Native archive contains a Go executable for a different target or flavor. Nothing was changed.")
	}
	return nil
}

func nativeArchiveInventory(manifest []byte, name string) ([]string, error) {
	var document struct {
		Artifacts map[string]struct {
			Assets []struct{ Path string } `json:"assets"`
		} `json:"artifacts"`
	}
	if json.Unmarshal(manifest, &document) != nil || document.Artifacts[name].Assets == nil {
		return nil, errors.New("Native archive asset inventory is missing.")
	}
	expected := slices.Clone(nativeCLIInventory)
	var found []string
	for _, item := range document.Artifacts[name].Assets {
		if item.Path == "skills" {
			return nil, errors.New("The TMT CLI release carries no agent skills.")
		}
		found = append(found, item.Path)
	}
	if slices.Contains(found, "tmt-driver-herdr") {
		expected = append(expected, "tmt-driver-herdr")
	}
	slices.Sort(found)
	slices.Sort(expected)
	if !slices.Equal(found, expected) {
		return nil, errors.New("Unexpected native archive asset inventory.")
	}
	return expected, nil
}

func decodeNativeCLIArchive(metadata NativeUpgradeMetadata, compressed []byte) (map[string][]byte, error) {
	assets, err := nativeArchiveInventory(metadata.manifest, metadata.ArchiveName)
	if err != nil {
		return nil, err
	}
	gzipReader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, err
	}
	expanded, err := io.ReadAll(io.LimitReader(gzipReader, nativeExpandedLimit+1))
	if err := errors.Join(err, gzipReader.Close()); err != nil {
		return nil, err
	}
	if len(expanded) > nativeExpandedLimit {
		return nil, errors.New("Native archive expansion exceeds its bound.")
	}
	root, ok := strings.CutSuffix(metadata.ArchiveName, ".tar.gz")
	if !ok || root == "" {
		return nil, errors.New("Invalid native archive filename.")
	}
	reader := tar.NewReader(bytes.NewReader(expanded))
	files := make(map[string][]byte, len(assets))
	sawRoot := false
	for count := 0; ; count++ {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if count == nativeEntryLimit {
			return nil, errors.New("Native archive has too many entries.")
		}
		if header.Typeflag == tar.TypeDir && header.Name == root+"/" {
			if sawRoot {
				return nil, errors.New("Duplicate native archive directory.")
			}
			if header.Mode&07000 != 0 || header.Size != 0 {
				return nil, errors.New("Native archive directory metadata is invalid.")
			}
			sawRoot = true
			continue
		}
		name, ok := strings.CutPrefix(header.Name, root+"/")
		if !ok || !slices.Contains(assets, name) {
			return nil, errors.New("Unexpected native archive path.")
		}
		if header.Typeflag != tar.TypeReg || header.Mode&07000 != 0 || header.Size <= 0 ||
			(name == "tmt" || name == "tmt-driver-herdr") && header.Mode&0111 == 0 {
			return nil, errors.New("Native archive requires nonempty regular files with safe permissions.")
		}
		if _, ok := files[name]; ok {
			return nil, errors.New("Duplicate native archive file.")
		}
		files[name], err = io.ReadAll(reader)
		if err != nil {
			return nil, err
		}
	}
	if len(files) != len(assets) {
		return nil, errors.New("Native archive is missing required files.")
	}
	return files, nil
}
