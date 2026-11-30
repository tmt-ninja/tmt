//go:build darwin || linux

package install

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// These bounds map to native_install/{skills_tree,hosted_tree}.rs.
const extensionReceiptLimit = 64*1024 + 2*256*(256+64+len("              {\n                \"path\": \"\",\n                \"sha256\": \"\"\n              },\n")) +
	16*64*(len("skills")+1+64+1+512+64+16)
const hostedReceiptEntries = 2048
const hostedReceiptPathLimit = 1024 + len("dist-hosted")

type installedExtensionReceipt struct {
	versionText string
	channel     string
	pinned      *string
	version     extensionVersion
	declaration extensionDeclaration
}

// ExtensionInstallation is the read-only local part of native setup.rs::Entry.
type ExtensionInstallation struct {
	Version, Channel, Pinned *string
	Missing                  bool
	Status, Detail           string
	CLI                      *ExtensionCLICompatibility
	Uses                     []ExtensionUseStatus
}

type ExtensionCLICompatibility struct {
	Requires   string `json:"requires"`
	Running    string `json:"running"`
	Compatible bool   `json:"compatible"`
}

// ReadExtensionInstallation observes the native activation and command link
// before verifying the receipt. A PATH command does not supply install proof.
func ReadExtensionInstallation(prefix, product, running string) ExtensionInstallation {
	if !officialExtension(product) {
		return ExtensionInstallation{Status: "invalid", Detail: errExtensionReceipt.Error()}
	}
	command := filepath.Join(prefix, "bin", "tmt-"+product)
	current := filepath.Join(prefix, "lib", "tmt-"+product, "current")
	_, activeErr := os.Lstat(current)
	_, commandErr := os.Lstat(command)
	hasActivation := activeErr == nil
	switch {
	case errors.Is(commandErr, fs.ErrNotExist) && hasActivation:
		return ExtensionInstallation{Status: "partiallyRemoved"}
	case errors.Is(commandErr, fs.ErrNotExist) && errors.Is(activeErr, fs.ErrNotExist):
		return ExtensionInstallation{Missing: true}
	case !hasActivation:
		return ExtensionInstallation{Status: "unmanaged", Detail: "no TMT installation behind it"}
	case commandErr != nil:
		return ExtensionInstallation{Status: "invalid", Detail: commandErr.Error()}
	}
	receipt, err := inspectExtensionReceipt(prefix, product)
	if err != nil {
		return ExtensionInstallation{Status: "invalid", Detail: err.Error()}
	}
	result := ExtensionInstallation{Version: &receipt.versionText, Channel: &receipt.channel, Pinned: receipt.pinned}
	if requirement := receipt.declaration.RequiresCLI; requirement != "" {
		minimum, _ := parseExtensionMinimum(requirement)
		version, valid := parseExtensionVersion(running)
		result.CLI = &ExtensionCLICompatibility{Requires: requirement, Running: running,
			Compatible: valid && version.compareMinimum(minimum) >= 0}
	}
	for _, use := range receipt.declaration.Uses {
		result.Uses = append(result.Uses, installedExtensionUse(prefix, use))
	}
	return result
}

func inspectExtensionReceipt(prefix, product string) (installedExtensionReceipt, error) {
	binary := "tmt-" + product
	root := filepath.Join(prefix, "lib", binary)
	var result installedExtensionReceipt
	for _, path := range []string{root, prefix, filepath.Join(prefix, "lib"), filepath.Join(prefix, "bin"), filepath.Join(root, "releases")} {
		info, err := os.Lstat(path)
		if err != nil {
			return result, err
		}
		if !info.IsDir() {
			return result, errExtensionReceipt
		}
	}
	canonical, err := filepath.EvalSymlinks(prefix)
	if err != nil {
		return result, err
	}
	canonical, err = filepath.Abs(canonical)
	if err != nil {
		return result, err
	}
	pointer, err := os.Readlink(filepath.Join(root, "current"))
	id, valid := strings.CutPrefix(pointer, "releases/")
	if err != nil || !valid || !core.ValidUUID(id) {
		return result, errExtensionReceipt
	}
	releases, err := sys.OpenReadOnlyNoFollow(filepath.Join(root, "releases"))
	if err != nil {
		return result, err
	}
	defer releases.Close()
	active, err := sys.OpenEntryNoFollow(releases, id, os.O_RDONLY, 0)
	if err != nil {
		return result, err
	}
	defer active.Close()
	if info, err := active.Stat(); err != nil || !info.IsDir() {
		return result, errExtensionReceipt
	}
	result, err = readExtensionReceipt(active, canonical, id, product, binary)
	if err != nil {
		return installedExtensionReceipt{}, errExtensionReceipt
	}
	link, err := os.Readlink(filepath.Join(prefix, "bin", binary))
	if !errors.Is(err, fs.ErrNotExist) && (err != nil || link != filepath.Join("..", "lib", binary, "current", binary)) {
		return installedExtensionReceipt{}, errExtensionReceipt
	}
	return result, nil
}

func readExtensionReceipt(active *os.File, prefix, id, product, binary string) (installedExtensionReceipt, error) {
	var receipt struct {
		nativeInstallReceipt
		RequiredCLI jsontext.Value `json:"requires_cli"`
		Archive     *string        `json:"archive"`
		Target      *string        `json:"target"`
	}
	var result installedExtensionReceipt
	limit := extensionReceiptLimit
	if product == "colab" {
		limit += hostedReceiptEntries * (hostedReceiptPathLimit + 64 + 16)
	}
	if err := json.Unmarshal(readProviderFile(active, nativeReceiptName, limit), &receipt); err != nil ||
		receipt.SchemaVersion != 1 || receipt.ReleaseID != id || receipt.Prefix != prefix ||
		receipt.Archive == nil || receipt.Target == nil || !nativeInstallDigest(receipt.ArchiveSHA256) ||
		!validExtensionSource(receipt.Source) {
		return result, errExtensionReceipt
	}
	version, ok := parseExtensionVersion(receipt.Version)
	channel := strings.ToLower(string(receipt.Channel))
	if !ok || !(channel == "stable" && len(version.pre) == 0 ||
		channel == "alpha" && len(version.pre) > 0 && version.pre[0] == "alpha") {
		return result, errExtensionReceipt
	}
	var pinned *string
	if string(receipt.PinnedVersion) != "null" {
		var pin string
		if json.Unmarshal(receipt.PinnedVersion, &pin) != nil || pin != receipt.Version {
			return result, errExtensionReceipt
		}
		pinned = &pin
	}
	var required string
	if receipt.RequiredCLI != nil && (json.Unmarshal(receipt.RequiredCLI, &required) != nil || required == "") {
		return result, errExtensionReceipt
	}
	tree, err := extensionInventory(receipt.FileSHA256, product, binary)
	if err != nil {
		return result, err
	}
	if err := verifyExtensionInventory(active, "", tree, receipt.FileSHA256, binary); err != nil {
		return result, err
	}
	var declaration extensionDeclaration
	if expected, present := receipt.FileSHA256[extensionUsesFile]; present {
		body := readProviderFile(active, extensionUsesFile, extensionUsesLimit)
		sum := sha256.Sum256(body)
		if hex.EncodeToString(sum[:]) != expected {
			return result, errExtensionReceipt
		}
		declaration, err = parseExtensionDeclaration(product, body)
		if err != nil {
			return result, err
		}
	}
	if declaration.RequiresCLI != required {
		return result, errExtensionReceipt
	}
	return installedExtensionReceipt{versionText: receipt.Version, channel: channel, pinned: pinned, version: version, declaration: declaration}, nil
}

func validExtensionSource(raw jsontext.Value) bool {
	var local string
	if json.Unmarshal(raw, &local) == nil && local == "local-archive" {
		return true
	}
	// Native PR receipts admit only the CLI product.
	var source nativeInstallSource
	return json.Unmarshal(raw, &source, json.RejectUnknownMembers(true)) == nil && source.Kind == "github-release" &&
		(source.Repository == "tmt-ninja/tmt" || source.Repository == "pj-tmt/tmt" || source.Repository == "wkh237/tmt") &&
		source.ReleaseID != 0 && nativeInstallDigest(source.ManifestSHA256)
}

func extensionInventory(hashes map[string]string, product, binary string) (map[string]map[string]bool, error) {
	required := map[string]bool{binary: true, "LICENSE": true, "NATIVE-INSTALL.md": true, "THIRD-PARTY-NOTICES.txt": true}
	for path := range required {
		if !nativeInstallDigest(hashes[path]) {
			return nil, errExtensionReceipt
		}
	}
	tree := map[string]map[string]bool{"": {nativeReceiptName: true}}
	skillCounts := make(map[string]int)
	hosted := 0
	for path, digest := range hashes {
		if !nativeInstallDigest(digest) {
			return nil, errExtensionReceipt
		}
		switch {
		case required[path] || path == extensionUsesFile:
		case strings.HasPrefix(path, "skills/"):
			name, file, ok := strings.Cut(strings.TrimPrefix(path, "skills/"), "/")
			if !ok || !skills.ValidOwnedName(name) || !validOwnedFile(file) {
				return nil, errExtensionReceipt
			}
			skillCounts[name]++
		case product == "colab" && strings.HasPrefix(path, "dist-hosted/"):
			if !validHostedReceiptPath(path) {
				return nil, errExtensionReceipt
			}
			hosted++
		default:
			return nil, errExtensionReceipt
		}
	}
	if len(skillCounts) > 16 {
		return nil, errExtensionReceipt
	}
	for name, count := range skillCounts {
		if count > 64 || hashes["skills/"+name+"/SKILL.md"] == "" {
			return nil, errExtensionReceipt
		}
	}
	if hosted > 0 && (hashes["dist-hosted/index.html"] == "" || hashes["dist-hosted/THIRD-PARTY-NOTICES.txt"] == "") {
		return nil, errExtensionReceipt
	}
	for path := range hashes {
		for part := path; part != ""; {
			parent, name := "", part
			if index := strings.LastIndexByte(part, '/'); index >= 0 {
				parent, name = part[:index], part[index+1:]
			}
			if _, conflict := hashes[parent]; conflict {
				return nil, errExtensionReceipt
			}
			if tree[parent] == nil {
				tree[parent] = make(map[string]bool)
			}
			tree[parent][name] = true
			part = parent
		}
	}
	return tree, nil
}

func validHostedReceiptPath(path string) bool {
	if len(path) > hostedReceiptPathLimit {
		return false
	}
	for part := range strings.SplitSeq(strings.TrimPrefix(path, "dist-hosted/"), "/") {
		if part == "" || part[0] == '.' || strings.ContainsFunc(part, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._-", r))
		}) {
			return false
		}
	}
	return true
}

func verifyExtensionInventory(directory *os.File, relative string, tree map[string]map[string]bool, hashes map[string]string, binary string) error {
	expected := tree[relative]
	found, err := directory.Readdirnames(len(expected) + 1)
	if err != nil && !errors.Is(err, io.EOF) || len(found) != len(expected) {
		return errExtensionReceipt
	}
	for _, name := range found {
		if !expected[name] {
			return errExtensionReceipt
		}
		if relative == "" && name == nativeReceiptName {
			continue
		}
		path := filepath.Join(relative, name)
		if tree[path] != nil {
			if err := verifyExtensionDirectory(directory, name, path, tree, hashes, binary); err != nil {
				return err
			}
			continue
		}
		limit := int64(nativeInstalledFileLimit)
		if strings.HasPrefix(path, "skills/") {
			limit = 1 << 20
		}
		if err := verifyNativeFileDigest(directory, name, hashes[path], limit, path == binary, false); err != nil {
			return err
		}
	}
	return nil
}

func verifyExtensionDirectory(parent *os.File, name, path string, tree map[string]map[string]bool, hashes map[string]string, binary string) error {
	directory, err := sys.OpenEntryNoFollow(parent, name, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer directory.Close()
	return verifyExtensionInventory(directory, path, tree, hashes, binary)
}
