package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"debug/elf"
	"debug/macho"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/sys"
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
	metadata   NativeUpgradeMetadata
	files      map[string][]byte
	executable map[string]bool
	archive    []byte
}

// ExecutableFiles names the verified files the archive marks executable, as
// native's Artifact.executable_files does.
func (c NativeCandidate) ExecutableFiles() map[string]bool { return maps.Clone(c.executable) }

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

// TransferFiles returns private copies of the original verified archive and manifest.
func (c NativeCandidate) TransferFiles() (archive, manifest []byte) {
	return slices.Clone(c.archive), slices.Clone(c.metadata.manifest)
}

// RetiredTarget is Intel Mac, built until 12-05 (#7273). Release indexes and
// PR catalogs published before then may still list it; readers check such an
// entry and never select it (native native_install.rs RETIRED_TARGET).
const RetiredTarget = "x86_64-apple-darwin"

// UnsupportedPlatformMessage is what an install or upgrade on a platform
// without a native artifact says (native unsupported_platform_message). It
// is refused before anything is fetched or changed.
func UnsupportedPlatformMessage(goos, goarch string) string {
	if goos == "darwin" && goarch == "amd64" {
		return "Intel Mac (x86_64) is not supported. Nothing was changed."
	}
	return "No native artifact is supported for this platform. Nothing was changed."
}

// NativeTarget is native native_target: the native artifact for this
// platform. Intel Mac has none since 12-05 (#7273).
func NativeTarget(goos, goarch string) (string, bool) {
	if goos == "darwin" && goarch == "amd64" {
		return "", false
	}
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
	candidate, err := verifyNativePayload(metadata, body)
	if err != nil {
		return NativeCandidate{}, err
	}
	observe(NativeProgress{Kind: "verified"})
	return candidate, nil
}

// ExtensionArchiveAcquirer is the verified published acquisition entry point
// consumed by extension installation.
type ExtensionArchiveAcquirer func(ctx context.Context, product string, channel NativeChannel, exact, target string,
	observe func(NativeProgress), checks ExtensionArchiveChecks) (NativeReleaseEvidence, error)

// ExtensionArchiveChecks can decline strict archive verification after an
// authenticated download when the selected release will not be installed.
type ExtensionArchiveChecks struct {
	SkipVerification func(NativeReleaseEvidence) (bool, error)
	Verify           func(NativeReleaseEvidence, []byte, []byte) error
}

// AcquireExtension follows the native published-extension acquisition sequence.
// The verifier owns the strict product inventory and manifest checksum checks.
func (s *NativeSource) AcquireExtension(ctx context.Context, product string, channel NativeChannel, exact, target string,
	observe func(NativeProgress), checks ExtensionArchiveChecks) (NativeReleaseEvidence, error) {
	var evidence NativeReleaseEvidence
	if !nativeExtensionProduct(product) {
		return evidence, errors.New("Unknown official extension product.")
	}
	if !channel.valid() {
		return evidence, errors.New("Published release channel required.")
	}
	if exact != "" {
		version, err := parseNativeVersion(exact)
		if err != nil {
			return evidence, err
		}
		if version.channel() != channel {
			return evidence, errors.New("The selected version does not belong to the selected channel.")
		}
	}
	if checks.Verify == nil {
		return evidence, errors.New("Published extension acquisition requires an archive verifier.")
	}
	if observe == nil {
		observe = func(NativeProgress) {}
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return evidence, err
	}
	record, err := s.productRecord(ctx, product, channel, exact)
	if err != nil {
		return evidence, err
	}
	archive, available := record.Archives[target]
	if !available {
		return evidence, errors.New("Unsupported release-index target.")
	}
	observe(NativeProgress{Kind: "selected", Version: record.Version, ArchiveBytes: uint64(archive.Size)})
	manifest, err := s.fetchAsset(ctx, record.Manifest, nil)
	if err != nil {
		return evidence, err
	}
	if err := checkNativeProductManifest(manifest, "tmt-"+product, target, record.Version, archive); err != nil {
		return evidence, err
	}
	compressed, err := s.fetchAsset(ctx, archive, func(received uint64, total *uint64) {
		observe(NativeProgress{Kind: "download", ReceivedBytes: received, TotalBytes: total})
	})
	if err != nil {
		return evidence, err
	}
	observe(NativeProgress{Kind: "downloaded"})
	if err := ctx.Err(); err != nil {
		return evidence, err
	}
	evidence = NativeReleaseEvidence{
		Channel: channel, Version: record.Version, ArchiveName: archive.Name,
		ArchiveSHA256: archive.SHA256, ManifestSHA256: record.Manifest.SHA256,
		ReleaseID: record.ReleaseID, Target: target,
	}
	return verifyExtensionDownload(ctx, evidence, manifest, compressed, observe, checks)
}

func verifyExtensionDownload(ctx context.Context, evidence NativeReleaseEvidence, manifest, archive []byte,
	observe func(NativeProgress), checks ExtensionArchiveChecks) (NativeReleaseEvidence, error) {
	if checks.SkipVerification != nil {
		skip, err := checks.SkipVerification(evidence)
		if err != nil {
			return NativeReleaseEvidence{}, err
		}
		if skip {
			return evidence, nil
		}
	}
	observe(NativeProgress{Kind: "verifying"})
	if err := checks.Verify(evidence, manifest, archive); err != nil {
		return NativeReleaseEvidence{}, err
	}
	if err := ctx.Err(); err != nil {
		return NativeReleaseEvidence{}, err
	}
	observe(NativeProgress{Kind: "verified"})
	return evidence, nil
}

// ExtensionArchiveRequest identifies one frozen published selection.
type ExtensionArchiveRequest struct {
	Product, Version, Target string
	Channel                  NativeChannel
}

type PrefetchedExtensionArchive struct {
	Acquire ExtensionArchiveAcquirer
	Err     error
}

// PrefetchExtensionArchives downloads with one shared transport and at most
// four workers. Buffered results contain only memory and strict verification
// remains with the ordered caller.
func PrefetchExtensionArchives(ctx context.Context, acquire ExtensionArchiveAcquirer, requests []ExtensionArchiveRequest) []PrefetchedExtensionArchive {
	if len(requests) < 2 {
		return nil
	}
	results := make([]PrefetchedExtensionArchive, len(requests))
	var workers sync.WaitGroup
	count := min(len(requests), 4)
	for worker := range count {
		workers.Go(func() {
			for i := worker; i < len(requests); i += count {
				results[i] = prefetchExtensionArchive(ctx, acquire, requests[i], nil)
			}
		})
	}
	workers.Wait()
	if err := ctx.Err(); err != nil {
		for i := range results {
			results[i] = PrefetchedExtensionArchive{Err: err}
		}
	}
	return results
}

// PrefetchExtensionArchivesEach downloads every request at once, one too, with
// at most four workers, and hands each result to ready on the caller's
// goroutine as soon as its own download ends (native prefetch_releases_each).
// observe is called from the download goroutines while the caller may be
// inside ready, so it must be safe for concurrent use.
func PrefetchExtensionArchivesEach(ctx context.Context, acquire ExtensionArchiveAcquirer, requests []ExtensionArchiveRequest,
	observe func(int, NativeProgress), ready func(int, PrefetchedExtensionArchive)) {
	type result struct {
		index   int
		archive PrefetchedExtensionArchive
	}
	// Buffered: a finished download never waits for the caller's activation.
	results := make(chan result, len(requests))
	var workers sync.WaitGroup
	count := min(len(requests), 4)
	for worker := range count {
		workers.Go(func() {
			for i := worker; i < len(requests); i += count {
				var progress func(NativeProgress)
				if observe != nil {
					progress = func(event NativeProgress) { observe(i, event) }
				}
				results <- result{i, prefetchExtensionArchive(ctx, acquire, requests[i], progress)}
			}
		})
	}
	go func() {
		workers.Wait()
		close(results)
	}()
	for done := range results {
		ready(done.index, done.archive)
	}
}

func prefetchExtensionArchive(ctx context.Context, acquire ExtensionArchiveAcquirer, request ExtensionArchiveRequest,
	observe func(NativeProgress)) PrefetchedExtensionArchive {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return PrefetchedExtensionArchive{Err: err}
	}
	var manifest, archive []byte
	var accepted NativeReleaseEvidence
	evidence, err := acquire(ctx, request.Product, request.Channel, request.Version, request.Target, observe, ExtensionArchiveChecks{
		Verify: func(evidence NativeReleaseEvidence, descriptor, payload []byte) error {
			if accepted.ReleaseID != 0 || evidence.ReleaseID == 0 ||
				len(descriptor) == 0 || len(descriptor) > nativeManifestLimit ||
				len(payload) == 0 || len(payload) > nativeArchiveLimit {
				return errors.New("Invalid prefetched extension release bytes.")
			}
			accepted, manifest, archive = evidence, descriptor, payload
			return nil
		},
	})
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return PrefetchedExtensionArchive{Err: err}
	}
	if evidence != accepted || evidence.ReleaseID == 0 || evidence.Version != request.Version ||
		evidence.Channel != request.Channel || evidence.Target != request.Target {
		return PrefetchedExtensionArchive{Err: errors.New("Prefetched release does not match the approved upgrade target.")}
	}
	var take sync.Mutex
	return PrefetchedExtensionArchive{Acquire: func(ctx context.Context, product string, channel NativeChannel, exact, target string,
		observe func(NativeProgress), checks ExtensionArchiveChecks) (NativeReleaseEvidence, error) {
		take.Lock()
		descriptor, payload := manifest, archive
		manifest, archive = nil, nil // Consume once, including on refusal.
		take.Unlock()
		if err := ctx.Err(); err != nil {
			return NativeReleaseEvidence{}, err
		}
		if descriptor == nil || product != request.Product || channel != request.Channel ||
			exact != request.Version || target != request.Target || checks.Verify == nil {
			return NativeReleaseEvidence{}, errors.New("Prefetched release does not match the approved upgrade target.")
		}
		if observe != nil {
			size := uint64(len(payload))
			observe(NativeProgress{Kind: "selected", Version: evidence.Version, ArchiveBytes: size})
			observe(NativeProgress{Kind: "download", ReceivedBytes: size, TotalBytes: &size})
			observe(NativeProgress{Kind: "downloaded"})
		} else {
			observe = func(NativeProgress) {}
		}
		return verifyExtensionDownload(ctx, evidence, descriptor, payload, observe, checks)
	}}
}

// VerifyNativeTransfer revalidates staged local release bytes before an
// installer can take the publication lock. It never runs the archive or
// treats the filesystem paths as release provenance.
func VerifyNativeTransfer(archivePath, manifestPath string, evidence NativeReleaseEvidence) (NativeCandidate, error) {
	if !filepath.IsAbs(archivePath) || !filepath.IsAbs(manifestPath) {
		return NativeCandidate{}, errors.New("Installer handoff paths must be absolute.")
	}
	target, ok := NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok || target != evidence.Target {
		return NativeCandidate{}, errors.New("Installer handoff target mismatch.")
	}
	version, err := parseNativeVersion(evidence.Version)
	if err != nil || version.channel() != evidence.Channel || evidence.ReleaseID == 0 ||
		!lowerHex(evidence.ArchiveSHA256, 64) || !lowerHex(evidence.ManifestSHA256, 64) {
		return NativeCandidate{}, errors.New("Installer handoff release mismatch.")
	}
	// Native handoff.rs reads the staged file's own name and lets the
	// manifest identify it (artifact.rs metadata, archive_root); a staged
	// archive need not carry the published name.
	name := filepath.Base(archivePath)
	if !validNativeArchiveName(name) {
		return NativeCandidate{}, errors.New("Invalid native archive filename.")
	}

	manifest, err := readNativeTransferFile(manifestPath, nativeManifestLimit)
	if err != nil {
		return NativeCandidate{}, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(manifest)) != evidence.ManifestSHA256 {
		return NativeCandidate{}, errors.New("Installer handoff manifest checksum mismatch.")
	}
	archive := nativeAsset{Name: name, SHA256: evidence.ArchiveSHA256}
	if err := checkNativeManifest(manifest, target, evidence.Version, archive); err != nil {
		return NativeCandidate{}, err
	}
	body, err := readNativeTransferFile(archivePath, nativeArchiveLimit)
	if err != nil {
		return NativeCandidate{}, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(body)) != archive.SHA256 {
		return NativeCandidate{}, errors.New("Installer handoff release mismatch.")
	}
	archive.Size = len(body)
	return verifyNativePayload(NativeUpgradeMetadata{
		Channel: evidence.Channel, Version: evidence.Version, ArchiveName: archive.Name, ArchiveBytes: uint64(archive.Size),
		archive: archive, manifest: manifest, target: target, releaseID: evidence.ReleaseID,
		manifestSHA: evidence.ManifestSHA256, version: evidence.Version,
	}, body)
}

// ReadNativePRTransfer reads the staged manifest and archive once. The
// manifest checksum is checked before the archive is opened. The caller
// admits the archive inventory and PR evidence before using the payload.
func ReadNativePRTransfer(manifestPath, archivePath, manifestSHA256 string) (manifest, archive []byte, err error) {
	if !filepath.IsAbs(manifestPath) || !filepath.IsAbs(archivePath) {
		return nil, nil, errors.New("Installer handoff paths must be absolute.")
	}
	manifest, err = readNativePRTransferFile(manifestPath, nativeManifestLimit)
	if err != nil {
		return nil, nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(manifest)) != manifestSHA256 {
		return nil, nil, errors.New("Installer handoff manifest checksum mismatch.")
	}
	archive, err = readNativePRTransferFile(archivePath, nativeArchiveLimit)
	if err != nil {
		return nil, nil, err
	}
	return manifest, archive, nil
}

var (
	errNativeTransferStatBound = errors.New("Installer handoff requires a bounded regular file.")
	errNativeTransferReadBound = errors.New("Installer handoff exceeds its bound.")
)

func readNativePRTransferFile(path string, limit int64) ([]byte, error) {
	body, err := readNativeTransferFile(path, limit)
	if err == nil {
		return body, nil
	}
	if errors.Is(err, errNativeTransferStatBound) || errors.Is(err, errNativeTransferReadBound) {
		return nil, errors.New("File exceeds the input bound.")
	}
	return nil, errors.New("Could not read a regular input file.")
}

func readNativeTransferFile(path string, limit int64) ([]byte, error) {
	file, err := sys.OpenReadOnlyNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("Installer handoff requires a bounded regular file.")
	}
	if info.Size() > limit {
		return nil, errNativeTransferStatBound
	}
	body, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, errNativeTransferReadBound
	}
	return body, nil
}

func verifyNativePayload(metadata NativeUpgradeMetadata, body []byte) (NativeCandidate, error) {
	files, executable, err := decodeNativeCLIArchive(metadata, body)
	if err != nil {
		return NativeCandidate{}, err
	}
	if err := CheckNativeCLIExecutable(bytes.NewReader(files["tmt"])); err != nil {
		return NativeCandidate{}, err
	}
	return NativeCandidate{metadata: metadata, files: files, executable: executable, archive: body}, nil
}

// CheckNativeCLIExecutable identifies the CLI executable of a verified
// archive or installed release without launching candidate code. A Go
// binary must be this command for this target and flavor. A binary without
// Go build information is the Rust CLI that native releases up to the switch
// shipped (Ben, 2026-12-11, #6938): only the native-compatible build installs
// or keeps it, so a rollback to a Rust release and an upgrade from one work,
// and only as an executable for this target. The release manifest cannot tell
// the two apart, since the Go manifest keeps cargo-dist's shape; checksums,
// inventory and the version policy are checked as for any release.
func CheckNativeCLIExecutable(binary io.ReaderAt) error {
	info, err := buildinfo.Read(binary)
	if err != nil {
		if flavor.NativeCompatible && nativeRustExecutableForThisTarget(binary) {
			return nil
		}
		return errors.New("Native archive does not contain the TMT Go executable. Nothing was changed.")
	}
	if info.Path != "github.com/tmt-ninja/tmt/go/cmd/tmt" || info.Main.Path != "github.com/tmt-ninja/tmt/go" {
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

// nativeRustExecutableForThisTarget reports an executable image for the
// running OS and CPU: Mach-O on macOS, ELF on Linux, the native targets'
// arm64 or amd64.
func nativeRustExecutableForThisTarget(binary io.ReaderAt) bool {
	switch runtime.GOOS {
	case "darwin":
		file, err := macho.NewFile(binary)
		if err != nil {
			return false
		}
		defer file.Close()
		return file.Type == macho.TypeExec &&
			(runtime.GOARCH == "arm64" && file.Cpu == macho.CpuArm64 || runtime.GOARCH == "amd64" && file.Cpu == macho.CpuAmd64)
	case "linux":
		file, err := elf.NewFile(binary)
		if err != nil {
			return false
		}
		defer file.Close()
		return (file.Type == elf.ET_EXEC || file.Type == elf.ET_DYN) &&
			(runtime.GOARCH == "arm64" && file.Machine == elf.EM_AARCH64 || runtime.GOARCH == "amd64" && file.Machine == elf.EM_X86_64)
	}
	return false
}

// nativeArchiveInventory is native artifact.rs inventory_bytes (:236-287)
// for the CLI. It reads only the selected artifact's assets, raw: another
// artifact of any shape is not looked at.
func nativeArchiveInventory(manifest []byte, name string) ([]string, error) {
	var document jsontext.Value
	if jsonv2.Unmarshal(manifest, &document, jsontext.AllowDuplicateNames(true)) != nil {
		// Go only: native passes serde_json's own error on.
		return nil, errors.New("Native archive asset inventory is missing.")
	}
	assets, ok := manifestElements(manifestMember(manifestMember(manifestMember(document, "artifacts"), name), "assets"))
	if !ok {
		return nil, errors.New("Native archive asset inventory is missing.")
	}
	expected := slices.Clone(nativeCLIInventory)
	var found []string
	skills := 0
	for _, asset := range assets {
		path, ok := manifestText(manifestMember(asset, "path"))
		if !ok {
			return nil, errors.New("Invalid archive asset path.")
		}
		if path == "skills" {
			skills++
		}
		found = append(found, path)
	}
	if skills > 1 {
		return nil, errors.New("Unexpected native archive asset inventory.")
	}
	if skills == 1 {
		return nil, errors.New("The TMT CLI release carries no agent skills.")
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

func decodeNativeCLIArchive(metadata NativeUpgradeMetadata, compressed []byte) (map[string][]byte, map[string]bool, error) {
	assets, err := nativeArchiveInventory(metadata.manifest, metadata.ArchiveName)
	if err != nil {
		return nil, nil, err
	}
	executable := make(map[string]bool)
	files, err := decodeNativeCLIEntries(metadata.ArchiveName, assets, compressed, executable)
	return files, executable, err
}

// DecodeOfflineNativeCLIArchive verifies the declared CLI inventory and checksum
// before decoding its entries. The caller owns bounded reads and manifest selection.
func DecodeOfflineNativeCLIArchive(name, digest string, manifest, compressed []byte) (files map[string][]byte, executable map[string]bool, err error) {
	assets, err := nativeArchiveInventory(manifest, name)
	if err != nil {
		return nil, nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(compressed)) != digest {
		return nil, nil, errors.New("Native archive checksum mismatch.")
	}
	executable = make(map[string]bool)
	files, err = decodeNativeCLIEntries(name, assets, compressed, executable)
	if err != nil {
		return nil, nil, err
	}
	return files, executable, nil
}

func decodeNativeCLIEntries(archiveName string, assets []string, compressed []byte, executable map[string]bool) (map[string][]byte, error) {
	root, ok := strings.CutSuffix(archiveName, ".tar.gz")
	if !ok || root == "" {
		return nil, errors.New("Invalid native archive filename.")
	}
	files := make(map[string][]byte, len(assets))
	sawRoot := false
	err := WalkNativeArchive(compressed, func(header *tar.Header, reader io.Reader) error {
		if header.Typeflag == tar.TypeDir && header.Name == root+"/" {
			if sawRoot {
				return errors.New("Duplicate native archive directory.")
			}
			if header.Mode&07000 != 0 || header.Size != 0 {
				return errors.New("Native archive directory metadata is invalid.")
			}
			sawRoot = true
			return nil
		}
		name, ok := strings.CutPrefix(header.Name, root+"/")
		if !ok || !slices.Contains(assets, name) {
			return errors.New("Unexpected native archive path.")
		}
		if header.Typeflag != tar.TypeReg || header.Mode&07000 != 0 || header.Size <= 0 ||
			(name == "tmt" || name == "tmt-driver-herdr") && header.Mode&0111 == 0 {
			return errors.New("Native archive requires nonempty regular files with safe permissions.")
		}
		if _, ok := files[name]; ok {
			return errors.New("Duplicate native archive file.")
		}
		body, err := io.ReadAll(reader)
		if err != nil {
			return err
		}
		files[name] = body
		if executable != nil && header.Mode&0111 != 0 {
			executable[name] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(files) != len(assets) {
		return nil, errors.New("Native archive is missing required files.")
	}
	return files, nil
}

// WalkNativeArchive visits bounded tar entries in order. The callback owns
// product inventory, path and permission validation. The reader is valid only
// during that entry's visit.
func WalkNativeArchive(compressed []byte, visit func(*tar.Header, io.Reader) error) error {
	if len(compressed) > nativeArchiveLimit {
		return errors.New("Native archive exceeds its bound.")
	}
	gzipReader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return err
	}
	expanded, err := io.ReadAll(io.LimitReader(gzipReader, nativeExpandedLimit+1))
	if err := errors.Join(err, gzipReader.Close()); err != nil {
		return err
	}
	if len(expanded) > nativeExpandedLimit {
		return errors.New("Native archive expansion exceeds its bound.")
	}
	reader := tar.NewReader(bytes.NewReader(expanded))
	for count := 0; ; count++ {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if count == nativeEntryLimit {
			return errors.New("Native archive has too many entries.")
		}
		if err := visit(header, reader); err != nil {
			return err
		}
	}
	return nil
}
