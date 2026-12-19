//go:build darwin || linux

package install

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const extensionManifestLimit = 4 << 20
const extensionArchiveLimit = 64 << 20

type localExtensionArchive struct {
	name, target, version, digest, requiresCLI string
	files                                      map[string]extensionArchiveFile
	provenance                                 *release.NativeReleaseEvidence
}

type extensionArchiveFile struct {
	body       []byte
	executable bool
}

type extensionArchiveInventory struct {
	required []string
	skills   bool
	hosted   bool
}

type localCLIArchive struct {
	name, target, version, digest string
	files                         map[string][]byte
	executable                    map[string]bool
}

// verifyLocalCLIArchive mirrors acquire_product for the CLI. The artifact's
// own checksum verifies its bytes without establishing publisher provenance.
func verifyLocalCLIArchive(manifest, archive, target string) (localCLIArchive, error) {
	metadata, err := readLocalExtensionInput(manifest, extensionManifestLimit)
	if err != nil {
		return localCLIArchive{}, err
	}
	name := filepath.Base(archive)
	if !validExtensionArchiveName(name) {
		return localCLIArchive{}, errors.New("Invalid native archive filename.")
	}
	version, digest, _, err := localNativeArchiveMetadata(metadata, "tmt-cli", name, target)
	if err != nil {
		return localCLIArchive{}, err
	}
	compressed, err := readLocalExtensionInput(archive, extensionArchiveLimit)
	if err != nil {
		return localCLIArchive{}, err
	}
	if err := VerifyLocalRelease("cli", version, target, archive, metadata, compressed); err != nil {
		return localCLIArchive{}, err
	}
	files, executable, err := release.DecodeOfflineNativeCLIArchive(name, digest, metadata, compressed)
	if err != nil {
		return localCLIArchive{}, err
	}
	return localCLIArchive{name: name, target: target, version: version, digest: digest, files: files, executable: executable}, nil
}

// verifyLocalExtensionArchive maps native_install/artifact.rs::acquire_product.
// It returns verified in-memory bytes. Local manifest checksums do not confer
// publisher provenance or permission to write to the install prefix.
func verifyLocalExtensionArchive(product, manifest, archive, target string) (localExtensionArchive, error) {
	var result localExtensionArchive
	if !officialExtension(product) {
		return result, errors.New("Unknown official extension.")
	}
	metadata, err := readLocalExtensionInput(manifest, extensionManifestLimit)
	if err != nil {
		return result, err
	}
	name := filepath.Base(archive)
	if !validExtensionArchiveName(name) {
		return result, errors.New("Invalid native archive filename.")
	}
	binary := "tmt-" + product
	version, digest, assets, err := localNativeArchiveMetadata(metadata, binary, name, target)
	if err != nil {
		return result, err
	}
	compressed, err := readLocalExtensionInput(archive, extensionArchiveLimit)
	if err != nil {
		return result, err
	}
	if err := VerifyLocalRelease(product, version, target, archive, metadata, compressed); err != nil {
		return result, err
	}
	return verifyExtensionArchivePayload(product, binary, name, target, version, digest, assets, compressed)
}

// VerifyLocalRelease is the one gate for an archive installed from a local
// path: a signed release record next to the archive must name the archive and
// its manifest (#8127). It is a variable only so tests of other behavior can
// stand in for it; only _test.go files may assign it, which an architecture
// test checks. There is no way to skip it in a built program.
var VerifyLocalRelease = release.AuthenticateLocalRelease

func validExtensionArchiveName(name string) bool {
	root, ok := strings.CutSuffix(name, ".tar.gz")
	return ok && root != "" && archiveAlphanumeric(root[0]) &&
		!strings.ContainsFunc(root, func(r rune) bool {
			return r > 127 || !(archiveAlphanumeric(byte(r)) || strings.ContainsRune("._-", r))
		})
}

func verifyExtensionArchivePayload(product, binary, name, target, version, digest string, assets jsontext.Value, compressed []byte) (localExtensionArchive, error) {
	inventory, err := localExtensionArchiveInventory(assets, product, binary)
	if err != nil {
		return localExtensionArchive{}, err
	}
	sum := sha256.Sum256(compressed)
	if hex.EncodeToString(sum[:]) != digest {
		return localExtensionArchive{}, errors.New("Native archive checksum mismatch.")
	}
	files, requirement, err := decodeLocalExtensionArchive(compressed, strings.TrimSuffix(name, ".tar.gz"), product, binary, inventory)
	if err != nil {
		return localExtensionArchive{}, err
	}
	return localExtensionArchive{name: name, target: target, version: version, digest: digest, files: files, requiresCLI: requirement}, nil
}

// acquirePublishedExtension preserves the acquisition provenance alongside the
// same verified payload shape used by the local archive entry point.
func acquirePublishedExtension(ctx context.Context,
	acquire release.ExtensionArchiveAcquirer,
	product string, channel release.NativeChannel, exact, target string,
	observe func(release.NativeProgress), skipVerification func(release.NativeReleaseEvidence) (bool, error)) (localExtensionArchive, error) {
	var candidate localExtensionArchive
	var accepted release.NativeReleaseEvidence
	checks := release.ExtensionArchiveChecks{
		Verify: func(evidence release.NativeReleaseEvidence, manifest, archive []byte) error {
			if err := checkPublishedExtensionSelection(product, channel, exact, target, evidence); err != nil {
				return err
			}
			var err error
			candidate, err = verifyPublishedExtensionArchive(product, evidence, manifest, archive)
			if err == nil && evidence.ArchiveSHA256 != candidate.digest {
				return errors.New("Published extension candidate does not match the selected release.")
			}
			if err == nil {
				accepted = evidence
				candidate.provenance = &accepted
			}
			return err
		},
	}
	if skipVerification != nil {
		checks.SkipVerification = func(evidence release.NativeReleaseEvidence) (bool, error) {
			if err := checkPublishedExtensionSelection(product, channel, exact, target, evidence); err != nil {
				return false, err
			}
			skip, err := skipVerification(evidence)
			if skip && err == nil {
				accepted = evidence
			}
			return skip, err
		}
	}
	evidence, err := acquire(ctx, product, channel, exact, target, observe, checks)
	if err != nil {
		return localExtensionArchive{}, err
	}
	if accepted.ReleaseID == 0 || evidence != accepted {
		return localExtensionArchive{}, errors.New("Published extension acquisition did not return the verified release.")
	}
	return candidate, nil
}

func checkPublishedExtensionSelection(product string, channel release.NativeChannel, exact, target string, evidence release.NativeReleaseEvidence) error {
	if evidence.Channel != channel || evidence.Target != target ||
		evidence.ArchiveName != "tmt-"+product+"-"+target+".tar.gz" ||
		!nativeInstallDigest(evidence.ArchiveSHA256) || !nativeInstallDigest(evidence.ManifestSHA256) ||
		evidence.ReleaseID == 0 || exact != "" && evidence.Version != exact {
		return errors.New("Published extension candidate does not match the selected release.")
	}
	return admitExtensionChannel(evidence.Version, channel)
}

func verifyPublishedExtensionArchive(product string, evidence release.NativeReleaseEvidence, manifest, archive []byte) (localExtensionArchive, error) {
	manifestDigest := sha256.Sum256(manifest)
	if hex.EncodeToString(manifestDigest[:]) != evidence.ManifestSHA256 {
		return localExtensionArchive{}, errors.New("Published extension manifest integrity does not match.")
	}
	binary := "tmt-" + product
	if !validExtensionArchiveName(evidence.ArchiveName) {
		return localExtensionArchive{}, errors.New("Invalid native archive filename.")
	}
	version, digest, assets, err := localNativeArchiveMetadata(manifest, binary, evidence.ArchiveName, evidence.Target)
	if err != nil {
		return localExtensionArchive{}, err
	}
	if version != evidence.Version {
		return localExtensionArchive{}, errors.New("Release index and cargo-dist manifest disagree.")
	}
	return verifyExtensionArchivePayload(product, binary, evidence.ArchiveName, evidence.Target, version, digest, assets, archive)
}

func readLocalExtensionInput(path string, limit int64) ([]byte, error) {
	file, err := sys.OpenReadOnlyNoFollow(path)
	if err != nil {
		return nil, errors.New("Could not read a regular input file.")
	}
	defer file.Close()
	return readExtensionInput(file, limit)
}

func readExtensionInput(file *os.File, limit int64) ([]byte, error) {
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("Could not read a regular input file.")
	}
	body, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, errors.New("Could not read a regular input file.")
	}
	if int64(len(body)) > limit {
		return nil, errors.New("File exceeds the input bound.")
	}
	return body, nil
}

func archiveAlphanumeric(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

func localNativeArchiveMetadata(body []byte, packageName, name, target string) (string, string, jsontext.Value, error) {
	// Cargo-dist manifests use ordinary JSON object semantics in native, and
	// native reads them as a serde_json Value (artifact.rs metadata :189-225):
	// a member that is missing or not of the expected kind is null, so it is
	// the check on that member that refuses, with its own sentence.
	allowDuplicates := jsontext.AllowDuplicateNames(true)
	member := func(value jsontext.Value, key string) jsontext.Value {
		var object map[string]jsontext.Value
		if value.Kind() != '{' || json.Unmarshal(value, &object, allowDuplicates) != nil {
			return nil
		}
		return object[key]
	}
	var manifest jsontext.Value
	if err := json.Unmarshal(body, &manifest, allowDuplicates); err != nil {
		// Go only: native passes serde_json's own error on (PORTING).
		return "", "", nil, errors.New("Invalid native release manifest.")
	}
	entry := member(member(manifest, "artifacts"), name)
	var triples []jsontext.Value
	if raw := member(entry, "target_triples"); raw.Kind() == '[' {
		_ = json.Unmarshal(raw, &triples, allowDuplicates)
	}
	text := func(value jsontext.Value, want string) bool {
		return value.Kind() == '"' && extensionReceiptText(value) == want
	}
	if !text(member(entry, "kind"), "executable-zip") || !text(member(entry, "name"), name) ||
		len(triples) != 1 || !text(triples[0], target) {
		return "", "", nil, errors.New("Native archive metadata or target does not match.")
	}
	digest := extensionReceiptText(member(member(entry, "checksums"), "sha256"))
	if !nativeInstallDigest(digest) {
		return "", "", nil, errors.New("Native archive requires a SHA-256 checksum.")
	}
	var releases []jsontext.Value
	if raw := member(manifest, "releases"); raw.Kind() != '[' || json.Unmarshal(raw, &releases, allowDuplicates) != nil {
		return "", "", nil, errors.New("Native manifest releases are missing.")
	}
	matches := 0
	var app, version jsontext.Value
	for _, item := range releases {
		var row struct {
			AppName    jsontext.Value   `json:"app_name"`
			AppVersion jsontext.Value   `json:"app_version"`
			Artifacts  []jsontext.Value `json:"artifacts"`
		}
		if json.Unmarshal(item, &row, allowDuplicates) == nil &&
			slices.ContainsFunc(row.Artifacts, func(value jsontext.Value) bool { return extensionReceiptText(value) == name }) {
			matches++
			app, version = row.AppName, row.AppVersion
		}
	}
	if matches != 1 || extensionReceiptText(app) != packageName {
		return "", "", nil, errors.New("Native archive must belong to exactly one TMT release.")
	}
	if version.Kind() != '"' {
		return "", "", nil, errors.New("Native release version is missing.")
	}
	versionText := extensionReceiptText(version)
	if _, valid := parseExtensionVersion(versionText); !valid {
		return "", "", nil, errors.New("Native release version is invalid.")
	}
	return versionText, digest, member(entry, "assets"), nil
}

func localExtensionArchiveInventory(raw jsontext.Value, product, binary string) (extensionArchiveInventory, error) {
	var result extensionArchiveInventory
	var assets []jsontext.Value
	allowDuplicates := jsontext.AllowDuplicateNames(true)
	if raw.Kind() != '[' || json.Unmarshal(raw, &assets, allowDuplicates) != nil {
		return result, errors.New("Native archive asset inventory is missing.")
	}
	required := extensionRequiredFiles(binary)
	seen := make(map[string]bool, len(assets))
	for _, asset := range assets {
		var entry struct {
			Path jsontext.Value `json:"path"`
		}
		if json.Unmarshal(asset, &entry, allowDuplicates) != nil || entry.Path.Kind() != '"' {
			return result, errors.New("Invalid archive asset path.")
		}
		path := extensionReceiptText(entry.Path)
		if seen[path] {
			return result, errors.New("Unexpected native archive asset inventory.")
		}
		seen[path] = true
		switch {
		case path == "skills":
			result.skills = true
		case product == "colab" && path == "dist-hosted":
			result.hosted = true
		case path == extensionUsesFile, slices.Contains(required, path):
			result.required = append(result.required, path)
		default:
			return result, errors.New("Unexpected native archive asset inventory.")
		}
	}
	for _, path := range required {
		if !seen[path] {
			return result, errors.New("Unexpected native archive asset inventory.")
		}
	}
	return result, nil
}

func decodeLocalExtensionArchive(compressed []byte, root, product, binary string, inventory extensionArchiveInventory) (map[string]extensionArchiveFile, string, error) {
	files := make(map[string]extensionArchiveFile)
	directories := make(map[string]bool)
	paths := make(map[string]bool)
	skillFiles, hostedFiles := 0, 0
	err := release.WalkNativeArchive(compressed, func(header *tar.Header, reader io.Reader) error {
		name, ok := strings.CutPrefix(header.Name, root+"/")
		path := strings.TrimRight(name, "/")
		if !ok || strings.ContainsFunc(name, func(r rune) bool { return r > 127 || r == '\\' }) ||
			(name != "" && slices.ContainsFunc(strings.Split(path, "/"), func(part string) bool {
				return part == "" || part == "." || part == ".."
			})) {
			return errors.New("Unexpected native archive path.")
		}
		inSkills := inventory.skills && strings.HasPrefix(name, "skills/") && name != "skills/"
		inHosted := inventory.hosted && strings.HasPrefix(name, "dist-hosted/") && name != "dist-hosted/"
		if header.Typeflag == tar.TypeDir && (path == "" || inSkills || inHosted ||
			inventory.skills && path == "skills" || inventory.hosted && path == "dist-hosted") {
			if header.Mode&07000 != 0 || header.Size != 0 {
				return errors.New("Native archive directory metadata is invalid.")
			}
			if directories[path] {
				return errors.New("Duplicate native archive directory.")
			}
			directories[path] = true
			return nil
		}
		if !inSkills && !inHosted && !slices.Contains(inventory.required, name) {
			return errors.New("Unexpected native archive path.")
		}
		executable := header.Mode&0111 != 0
		if header.Typeflag != tar.TypeReg || header.Mode&07000 != 0 || strings.HasSuffix(name, "/") ||
			header.Size == 0 && !inHosted || name == binary && !executable ||
			(name == extensionUsesFile || inHosted) && executable || inSkills && header.Size > 1<<20 {
			return errors.New("Native archive requires nonempty regular files with safe permissions.")
		}
		if paths[name] {
			return errors.New("Duplicate native archive file.")
		}
		if inSkills {
			skillFiles++
			if skillFiles > 16*64 {
				return errors.New("A release carries too many agent skill files.")
			}
		}
		if inHosted {
			hostedFiles++
		}
		body, err := io.ReadAll(reader)
		if err != nil {
			return err
		}
		files[name] = extensionArchiveFile{body: body, executable: executable}
		paths[name] = true
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	for _, path := range inventory.required {
		if !paths[path] {
			return nil, "", errors.New("Native archive is missing required files.")
		}
	}
	var requirement string
	if declaration, ok := files[extensionUsesFile]; ok {
		uses, err := parseExtensionDeclaration(product, declaration.body)
		if err != nil {
			return nil, "", err
		}
		requirement = uses.RequiresCLI
	}
	for path := range files {
		if directories[path] || extensionParentIsFile(paths, path) {
			return nil, "", errors.New("Conflicting native archive paths.")
		}
	}
	if inventory.skills && skillFiles == 0 {
		return nil, "", errors.New("The release declares agent skills but carries none.")
	}
	if inventory.hosted && hostedFiles == 0 {
		return nil, "", errors.New("The release declares a hosted tree but carries none.")
	}
	if _, err := extensionInventoryPaths(paths, product, binary); err != nil {
		return nil, "", err
	}
	for directory := range directories {
		if directory == "" {
			continue
		}
		holdsFile := false
		for path := range files {
			if strings.HasPrefix(path, directory+"/") {
				holdsFile = true
				break
			}
		}
		if !holdsFile {
			return nil, "", errors.New("Unexpected native archive directory.")
		}
	}
	return files, requirement, nil
}
