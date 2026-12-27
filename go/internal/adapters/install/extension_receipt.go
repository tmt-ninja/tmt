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
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// These bounds map to native_install/{skills_tree,hosted_tree}.rs.
const extensionReceiptLimit = 64*1024 + 2*256*(256+64+len("              {\n                \"path\": \"\",\n                \"sha256\": \"\"\n              },\n")) +
	16*64*(len("skills")+1+64+1+512+64+16)
const hostedReceiptEntries = 2048
const hostedReceiptPathLimit = 1024 + len("dist-hosted")
const extensionRepairEntryLimit = 4096

var errExtensionInventoryChanged = errors.New("Installed release inventory has changed.")
var errExtensionFileMode = errors.New("Installed release file type or permissions have changed.")
var errExtensionRequirementChanged = errors.New("Installed CLI requirement does not match its declaration.")

type extensionReceiptDamage struct {
	detail          string
	requiresArchive bool
	repairPrefix    string
	product         string
	version         string
}

func (d *extensionReceiptDamage) Error() string { return d.detail }

// RepairRequired is native native_install::repair.rs RepairRequired: a
// managed extension release that failed verification and that one exact
// repair may replace. Detail is the verification failure.
type RepairRequired struct {
	Product, Version, Prefix, Detail string
	RequiresArchive                  bool
}

// RepairRequiredFrom reports the repair a failure names, if any. Damage
// without repair authority (an unsafe layout or foreign link) names none.
func RepairRequiredFrom(err error) *RepairRequired {
	var damage *extensionReceiptDamage
	if !errors.As(err, &damage) || damage.repairPrefix == "" || damage.version == "" {
		return nil
	}
	return &RepairRequired{Product: damage.product, Version: damage.version, Prefix: damage.repairPrefix,
		Detail: damage.detail, RequiresArchive: damage.requiresArchive}
}

type installedExtensionReceipt struct {
	versionText                        string
	channel                            string
	pinned                             *string
	version                            extensionVersion
	declaration                        extensionDeclaration
	archiveName, archiveSHA256, target string
	fileDigests                        map[string]string
	publishedSource                    *nativeInstallSource
	fingerprint                        [sha256.Size]byte
	activeExecutable                   string
}

// ExtensionInstallation is the read-only local part of native setup.rs::Entry.
type ExtensionInstallation struct {
	Version, Channel, Pinned *string
	Missing                  bool
	Status, Detail           string
	CLI                      *ExtensionCLICompatibility
	Uses                     []ExtensionUseStatus
	Repair                   *ExtensionRepair
	managed                  LocalExtensionInstallation
}

type ExtensionRepair struct {
	Prefix          string
	RequiresArchive bool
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
		var damage *extensionReceiptDamage
		if errors.As(err, &damage) && damage.repairPrefix != "" {
			return ExtensionInstallation{Status: "repairRequired", Detail: damage.detail,
				Repair: &ExtensionRepair{Prefix: damage.repairPrefix, RequiresArchive: damage.requiresArchive}}
		}
		return ExtensionInstallation{Status: "invalid", Detail: err.Error()}
	}
	result := ExtensionInstallation{
		Version: &receipt.versionText, Channel: &receipt.channel, Pinned: receipt.pinned,
		managed: LocalExtensionInstallation{
			Executable: command, Version: receipt.versionText, Skills: extensionSkillNames(maps.Keys(receipt.fileDigests)),
			activeExecutable: receipt.activeExecutable, activeReceipt: receipt.fingerprint,
		},
	}
	if requirement := receipt.declaration.RequiresCLI; requirement != "" {
		minimum, _ := parseExtensionMinimum(requirement)
		version, valid := parseExtensionVersion(running)
		result.CLI = &ExtensionCLICompatibility{Requires: requirement, Running: running,
			Compatible: valid && version.Precedence(minimum) >= 0}
	}
	for _, use := range receipt.declaration.Uses {
		result.Uses = append(result.Uses, installedExtensionUse(prefix, use))
	}
	return result
}

// SelectedRelease returns the receipt-bound release of a verified inventory row.
func (i ExtensionInstallation) SelectedRelease() LocalExtensionInstallation { return i.managed }

// FrozenExtensionPredecessorChanged observes the retained receipt even when
// the command link was removed. It grants no publication authority.
func FrozenExtensionPredecessorChanged(prefix, product, previous string) bool {
	if !officialExtension(product) {
		return false
	}
	receipt, err := inspectExtensionReceipt(prefix, product)
	return err == nil && (receipt.versionText != previous || receipt.pinned != nil)
}

// WithActiveSkills reads the exact release selected by the inventory entry.
func (i ExtensionInstallation) WithActiveSkills(prefix, product string, use func([]OwnedSkill)) error {
	return i.managed.WithActiveSkills(prefix, product, use)
}

func inspectExtensionReceipt(prefix, product string) (installedExtensionReceipt, error) {
	binary := "tmt-" + product
	root := filepath.Join(prefix, "lib", binary)
	var result installedExtensionReceipt
	// Native admits the layout in this order and with these two answers
	// (native_install/publication.rs existing_identity :91-115, directory
	// :60-75). The io error keeps its cause: callers ask it for "missing".
	for _, path := range []string{prefix, filepath.Join(prefix, "lib"), filepath.Join(prefix, "bin"), root, filepath.Join(root, "releases")} {
		info, err := os.Lstat(path)
		if err != nil {
			return result, osCause{err}
		}
		if !info.IsDir() {
			return result, errors.New("Native installation directory is occupied by another entry.")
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
	if err != nil {
		return result, errExtensionReceipt
	}
	if !valid || !core.ValidUUID(id) {
		return result, errors.New("Native current pointer is not an owned release.")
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
		return result, errors.New("Native current release is not a real directory.")
	}
	result, err = readExtensionReceipt(active, canonical, id, product, binary)
	link, linkErr := os.Readlink(filepath.Join(prefix, "bin", binary))
	ownedLink := linkErr == nil && link == filepath.Join("..", "lib", binary, "current", binary)
	if err != nil {
		var damage *extensionReceiptDamage
		if errors.As(err, &damage) {
			if ownedLink && extensionRepairLayoutSafe(canonical, binary, id) {
				damage.repairPrefix, damage.product, damage.version = canonical, product, result.versionText
			}
			return result, damage
		}
		// A failure within an active receipt is damage, not product absence
		// for the extension-use API that also consumes this verifier.
		return installedExtensionReceipt{}, errors.New(err.Error())
	}
	if !ownedLink && !errors.Is(linkErr, fs.ErrNotExist) {
		return installedExtensionReceipt{}, errExtensionReceipt
	}
	result.activeExecutable = filepath.Join(canonical, "lib", binary, pointer, binary)
	return result, nil
}

// WithActiveSkills verifies the elected installation and holds its product
// lock while the caller publishes or retires owned skills.
func (i LocalExtensionInstallation) WithActiveSkills(prefix, product string, use func([]OwnedSkill)) error {
	if !officialExtension(product) {
		return errors.New("Unknown official extension.")
	}
	if prefix == "" {
		return errors.New("Installation prefix must not be empty.")
	}
	binary := "tmt-" + product
	return withLockedExtensionSlot(prefix, product, binary, os.O_RDONLY, extensionSlotOptions{},
		func(control *os.Root, _ *os.File, selected *localExtensionSelection) error {
			if i.activeExecutable != selected.executable(binary) || i.activeReceipt != selected.receipt.fingerprint {
				return errNativeReleaseChanged
			}
			bundle, err := readSelectedExtensionSkills(control, product, binary, selected)
			if err != nil {
				return err
			}
			use(bundle)
			return nil
		})
}

// WithPublishedActiveSkills publishes only the verified release bundle and
// keeps the product lock held through the caller's settlement.
func (i LocalExtensionInstallation) WithPublishedActiveSkills(prefix, product string, root home.Root, userHome string,
	settle func([]OwnedSkill, []OwnedPublication, error)) error {
	if flavor.Trial {
		return ErrTrialInstallation
	}
	return i.WithActiveSkills(prefix, product, func(bundle []OwnedSkill) {
		var published []OwnedPublication
		var err error
		if len(bundle) != 0 {
			err = EnsureSkillPublicationRoots(root.Dir, userHome)
			if err == nil {
				published, err = installOwnedSkills(root, product, bundle, ownedSkillRelease)
			}
		}
		settle(bundle, published, err)
	})
}

var errExtensionSkillDigest = errors.New("An installed agent skill file has changed; TMT will not use or replace this release.")

func readSelectedExtensionSkills(control *os.Root, product, binary string, selected *localExtensionSelection) ([]OwnedSkill, error) {
	active, err := openSelectedExtensionRelease(control, binary, selected)
	if err != nil {
		return nil, err
	}
	defer active.Close()

	files := make(map[string][]SkillFile)
	for _, path := range slices.Sorted(maps.Keys(selected.receipt.fileDigests)) {
		relative, ok := strings.CutPrefix(path, "skills/")
		if !ok {
			continue
		}
		name, file, _ := strings.Cut(relative, "/")
		content, err := readReleaseSkillFile(active, path, selected.receipt.fileDigests[path])
		if err != nil {
			return nil, err
		}
		files[name] = append(files[name], SkillFile{Path: file, Content: string(content)})
	}

	live, err := observeLocalExtensionSelection(selected.prefix, product, binary)
	if err != nil {
		return nil, err
	}
	if !selected.matches(live) {
		return nil, errNativeReleaseChanged
	}
	result := make([]OwnedSkill, 0, len(files))
	for _, name := range slices.Sorted(maps.Keys(files)) {
		result = append(result, OwnedSkill{Name: name, Files: files[name]})
	}
	return result, nil
}

func openSelectedExtensionRelease(control *os.Root, binary string, selected *localExtensionSelection) (*os.File, error) {
	releases, err := openNativeChildDirectory(control, "releases", 0)
	if err != nil {
		return nil, err
	}
	defer releases.Close()
	releasesDir, err := releases.Open(".")
	if err != nil {
		return nil, err
	}
	defer releasesDir.Close()
	active, err := sys.OpenEntryNoFollow(releasesDir, selected.releaseID, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(selected.prefix, "lib", binary, "releases", selected.releaseID)
	if held, err := active.Stat(); err != nil || !os.SameFile(held, selected.entries[path]) {
		active.Close()
		return nil, errNativeReleaseChanged
	}
	return active, nil

}

func readReleaseSkillFile(active *os.File, path, expected string) ([]byte, error) {
	parent := active
	defer func() {
		if parent != active {
			parent.Close()
		}
	}()
	parts := strings.Split(path, "/")
	for _, component := range parts[:len(parts)-1] {
		child, err := sys.OpenEntryNoFollow(parent, component, os.O_RDONLY, 0)
		if err != nil {
			return nil, err
		}
		if parent != active {
			parent.Close()
		}
		parent = child
	}
	file, err := sys.OpenEntryNoFollow(parent, parts[len(parts)-1], os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	body, err := readExtensionInput(file, maxOwnedFileBytes)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(body)
	if hex.EncodeToString(digest[:]) != expected {
		return nil, errExtensionSkillDigest
	}
	return body, nil
}

func readExtensionReceipt(active *os.File, prefix, id, product, binary string) (installedExtensionReceipt, error) {
	var result installedExtensionReceipt
	limit := extensionReceiptLimit
	if product == "page" || product == "colab" {
		limit += hostedReceiptEntries * (hostedReceiptPathLimit + 64 + 16)
	}
	file, err := sys.OpenEntryNoFollow(active, nativeReceiptName, os.O_RDONLY, 0)
	if err != nil {
		return result, errors.New("Could not read a regular input file.")
	}
	defer file.Close()
	body, err := readExtensionInput(file, int64(limit))
	if err != nil {
		return result, err
	}
	receipt, err := decodeExtensionReceipt(body, prefix, id)
	if err != nil {
		return result, err
	}
	var hashes map[string]jsontext.Value
	if receipt.fields["file_sha256"].Kind() != '{' || json.Unmarshal(receipt.fields["file_sha256"], &hashes) != nil {
		return result, errors.New("Missing installed file digests.")
	}
	var required string
	if raw, present := receipt.fields["requires_cli"]; present {
		required = extensionReceiptText(raw)
		if _, valid := parseExtensionMinimum(required); !valid || hashes[extensionUsesFile] == nil {
			return result, errors.New("Invalid installed CLI requirement.")
		}
	}
	tree, digests, err := extensionInventory(hashes, product, binary)
	if err != nil {
		return result, err
	}
	for _, key := range []string{"archive", "target"} {
		if receipt.fields[key].Kind() != '"' {
			return result, errInvalidExtensionReceipt
		}
	}
	receipt.installation.archiveName = extensionReceiptText(receipt.fields["archive"])
	receipt.installation.archiveSHA256 = extensionReceiptText(receipt.fields["archive_sha256"])
	receipt.installation.target = extensionReceiptText(receipt.fields["target"])
	receipt.installation.fileDigests = digests
	receipt.installation.fingerprint = sha256.Sum256(body)
	if err := verifyExtensionInventory(active, filepath.Join(prefix, "lib", binary, "releases", id), "", tree, digests, binary); err != nil {
		return receipt.installation, extensionDamage(err, receipt.installation.publishedSource == nil)
	}
	var declaration extensionDeclaration
	if expected, present := digests[extensionUsesFile]; present {
		body := readProviderFile(active, extensionUsesFile, extensionUsesLimit)
		sum := sha256.Sum256(body)
		if hex.EncodeToString(sum[:]) != expected {
			return result, errExtensionReceipt
		}
		declaration, err = parseExtensionDeclaration(product, body)
		if err != nil {
			return receipt.installation, &extensionReceiptDamage{detail: err.Error(), requiresArchive: receipt.installation.publishedSource == nil}
		}
	}
	if declaration.RequiresCLI != required {
		return receipt.installation, extensionDamage(errExtensionRequirementChanged, receipt.installation.publishedSource == nil)
	}
	receipt.installation.declaration = declaration
	return receipt.installation, nil
}

var errInvalidExtensionReceipt = errors.New("Invalid native installation receipt.")

type extensionReceiptMetadata struct {
	fields       map[string]jsontext.Value
	installation installedExtensionReceipt
}

// decodeExtensionReceipt follows native_install/receipt.rs::parse_metadata_identity
// through provenance. Later reads validate the file inventory and declaration.
func decodeExtensionReceipt(body []byte, prefix, id string) (extensionReceiptMetadata, error) {
	var receipt extensionReceiptMetadata
	top, err := scanNativePRJSON(body)
	if err != nil {
		return receipt, err
	}
	if top != '{' {
		if !jsontext.Value(body).IsValid() {
			return receipt, errInvalidNativePRJSON
		}
		return receipt, errors.New("Native receipt ownership does not match its installation.")
	}
	if err := json.Unmarshal(body, &receipt.fields); err != nil {
		return receipt, errInvalidNativePRJSON
	}
	fields := receipt.fields
	if string(fields["schema_version"]) != "1" {
		return receipt, errors.New("Native receipt ownership does not match its installation.")
	}
	for _, check := range []struct{ key, expected string }{{"release_id", id}, {"prefix", prefix}} {
		if fields[check.key].Kind() != '"' {
			return receipt, errInvalidExtensionReceipt
		}
		if extensionReceiptText(fields[check.key]) != check.expected {
			return receipt, errors.New("Native receipt ownership does not match its installation.")
		}
	}
	if fields["pinned_version"] == nil {
		return receipt, errors.New("Native receipt digest or pin metadata is invalid.")
	}
	if fields["archive_sha256"].Kind() != '"' {
		return receipt, errInvalidExtensionReceipt
	}
	if !nativeInstallDigest(extensionReceiptText(fields["archive_sha256"])) {
		return receipt, errors.New("Native receipt digest or pin metadata is invalid.")
	}
	if fields["version"].Kind() != '"' {
		return receipt, errInvalidExtensionReceipt
	}
	versionText := extensionReceiptText(fields["version"])
	version, ok := parseExtensionVersion(versionText)
	if !ok {
		return receipt, errors.New("Invalid installed version.")
	}
	if fields["channel"].Kind() != '"' {
		return receipt, errInvalidExtensionReceipt
	}
	channel := strings.ToLower(extensionReceiptText(fields["channel"]))
	pr := false
	if digits, ok := strings.CutPrefix(extensionReceiptText(fields["channel"]), "pr"); ok {
		number, err := strconv.ParseUint(digits, 10, 31)
		pr = err == nil && number > 0 && strconv.FormatUint(number, 10) == digits
	}
	if channel != "stable" && channel != "alpha" && !pr {
		return receipt, errors.New("Invalid installed channel.")
	}
	var pinned *string
	if fields["pinned_version"].Kind() != 'n' {
		pin := extensionReceiptText(fields["pinned_version"])
		if _, valid := parseExtensionVersion(pin); !valid {
			return receipt, errors.New("Invalid installed pin.")
		}
		pinned = &pin
	}
	// A PR channel takes any version (native Channel::accepts).
	published := release.NativeChannel(channel)
	if ((published == release.NativeStable || published == release.NativeAlpha) && !published.Accepts(version)) ||
		(pinned != nil && *pinned != versionText) {
		return receipt, errors.New("Installed version, channel and pin disagree.")
	}
	source, valid := decodeExtensionSource(fields["source"])
	if !valid {
		var source nativeInstallSource
		if json.Unmarshal(fields["source"], &source) == nil && source.Kind == "github-actions" {
			return receipt, errors.New("Invalid native PR provenance.")
		}
		return receipt, errors.New("Invalid native release provenance.")
	}
	if pr {
		return receipt, errors.New("Native PR channel requires matching Actions provenance.")
	}
	receipt.installation = installedExtensionReceipt{versionText: versionText, channel: channel, pinned: pinned, version: version, publishedSource: source}
	return receipt, nil
}

func extensionReceiptText(raw jsontext.Value) string {
	var text string
	if raw.Kind() == '"' {
		_ = json.Unmarshal(raw, &text)
	}
	return text
}

func decodeExtensionSource(raw jsontext.Value) (*nativeInstallSource, bool) {
	if extensionReceiptText(raw) == "local-archive" {
		return nil, true
	}
	// Native PR receipts admit only the CLI product.
	source, valid := decodeNativeReleaseSource(raw)
	if !valid {
		return nil, false
	}
	return &source, true
}

func extensionInventory(hashes map[string]jsontext.Value, product, binary string) (map[string]map[string]bool, map[string]string, error) {
	names := make(map[string]bool, len(hashes))
	for name := range hashes {
		names[name] = true
	}
	paths, err := extensionInventoryPaths(names, product, binary)
	if err != nil {
		return nil, nil, err
	}
	tree := map[string]map[string]bool{"": {nativeReceiptName: true}}
	digests := make(map[string]string, len(hashes))
	for _, path := range paths {
		digest := extensionReceiptText(hashes[path])
		if !nativeInstallDigest(digest) {
			return nil, nil, errors.New("Invalid installed file digest.")
		}
		digests[path] = digest
		for part := path; part != ""; {
			parent, name := "", part
			if index := strings.LastIndexByte(part, '/'); index >= 0 {
				parent, name = part[:index], part[index+1:]
			}
			if tree[parent] == nil {
				tree[parent] = make(map[string]bool)
			}
			tree[parent][name] = true
			part = parent
		}
	}
	return tree, digests, nil
}

// extensionInventoryPaths validates the retained file inventory in native
// metadata order. Both archive and receipt validation use these same paths.
func extensionInventoryPaths(paths map[string]bool, product, binary string) ([]string, error) {
	required := extensionRequiredFiles(binary)
	var skillPaths, hostedPaths []string
	optional := 0
	if paths[extensionUsesFile] {
		optional = 1
	}
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		switch {
		case strings.HasPrefix(path, "skills/"):
			skillPaths = append(skillPaths, path)
		case (product == "page" || product == "colab") && strings.HasPrefix(path, "dist-hosted/") && path != "dist-hosted/":
			hostedPaths = append(hostedPaths, path)
		}
	}
	for _, path := range hostedPaths {
		if !validHostedReceiptPath(path) {
			return nil, errors.New("Unexpected hosted archive path.")
		}
		if extensionParentIsFile(paths, path) {
			return nil, errors.New("Conflicting hosted archive paths.")
		}
	}
	if len(hostedPaths) > 0 && (!paths["dist-hosted/index.html"] || !paths["dist-hosted/THIRD-PARTY-NOTICES.txt"]) {
		return nil, errors.New("Hosted archive entry or notices are missing.")
	}
	if len(paths) != len(required)+len(skillPaths)+len(hostedPaths)+optional {
		return nil, errors.New("Unexpected installed file digest inventory.")
	}
	skillsByName := make(map[string][]string)
	for _, path := range skillPaths {
		name, file, ok := strings.Cut(strings.TrimPrefix(path, "skills/"), "/")
		if !ok || !skills.ValidOwnedName(name) || !validOwnedFile(file) {
			return nil, errors.New("Unexpected native archive path.")
		}
		skillsByName[name] = append(skillsByName[name], path)
	}
	if len(skillsByName) > 16 {
		return nil, errors.New("A release carries too many agent skills.")
	}
	for _, name := range slices.Sorted(maps.Keys(skillsByName)) {
		if len(skillsByName[name]) > 64 || !paths["skills/"+name+"/SKILL.md"] {
			return nil, errors.New("Each bundled agent skill needs a SKILL.md and at most 64 files.")
		}
		for _, path := range skillsByName[name] {
			if extensionParentIsFile(paths, path) {
				return nil, errors.New("A bundled skill path is both a file and a directory.")
			}
		}
	}

	ordered := append(required, skillPaths...)
	ordered = append(ordered, hostedPaths...)
	if optional != 0 {
		ordered = append(ordered, extensionUsesFile)
	}
	return ordered, nil
}

func extensionRequiredFiles(binary string) []string {
	return []string{binary, "LICENSE", "NATIVE-INSTALL.md", "THIRD-PARTY-NOTICES.txt"}
}

func extensionParentIsFile(paths map[string]bool, path string) bool {
	root := strings.IndexByte(path, '/')
	for index := strings.LastIndexByte(path, '/'); index > root; index = strings.LastIndexByte(path, '/') {
		path = path[:index]
		if paths[path] {
			return true
		}
	}
	return false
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

// verifyExtensionInventory checks one directory of the release, held open as
// directory and found at where.
func verifyExtensionInventory(directory *os.File, where, relative string, tree map[string]map[string]bool, hashes map[string]string, binary string) error {
	expected := tree[relative]
	found, err := directory.Readdirnames(len(expected) + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if len(found) != len(expected) {
		return errExtensionInventoryChanged
	}
	for _, name := range found {
		if !expected[name] {
			return errExtensionInventoryChanged
		}
		if relative == "" && name == nativeReceiptName {
			continue
		}
		path := filepath.Join(relative, name)
		if tree[path] != nil {
			if err := verifyExtensionDirectory(directory, where, name, path, tree, hashes, binary); err != nil {
				return err
			}
			continue
		}
		limit := int64(nativeInstalledFileLimit)
		if strings.HasPrefix(path, "skills/") {
			limit = 1 << 20
		}
		if err := verifyNativeFileDigest(directory, name, hashes[path], limit, path == binary, false); err != nil {
			if errors.Is(err, errNativeFileMode) {
				if relative == "" {
					return errExtensionFileMode
				}
				return errExtensionInventoryChanged
			}
			return err
		}
	}
	return nil
}

func verifyExtensionDirectory(parent *os.File, where, name, path string, tree map[string]map[string]bool, hashes map[string]string, binary string) error {
	// Native receipt.rs looks at a recorded directory without following it
	// (:506-510, :518-521 for a tree's root; verify_tree :47-63 below it):
	// anything there that is not a real directory, a link included, is a
	// changed inventory, not a failure of the read.
	if info, err := os.Lstat(filepath.Join(where, name)); err == nil && !info.IsDir() {
		return errExtensionInventoryChanged
	}
	directory, err := sys.OpenEntryNoFollow(parent, name, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer directory.Close()
	if info, err := directory.Stat(); err != nil || !info.IsDir() {
		return errExtensionInventoryChanged
	}
	return verifyExtensionInventory(directory, filepath.Join(where, name), path, tree, hashes, binary)
}

func extensionDamage(err error, requiresArchive bool) error {
	if err != errExtensionInventoryChanged && err != errExtensionFileMode &&
		err != errNativeFileDigest && err != errExtensionRequirementChanged && !errors.Is(err, fs.ErrNotExist) {
		// A read failure, including a bound refusal, gives no repair authority.
		return err
	}
	return &extensionReceiptDamage{detail: err.Error(), requiresArchive: requiresArchive}
}

// extensionRepairLayoutSafe maps native repair.rs::safe_layout. It checks
// only metadata and caps enumeration of the retained release at 4,096 entries.
func extensionRepairLayoutSafe(prefix, binary, id string) bool {
	namespace := filepath.Join(prefix, "lib", binary)
	release := filepath.Join(namespace, "releases", id)
	for _, path := range []string{prefix, filepath.Join(prefix, "lib"), filepath.Join(prefix, "bin"), namespace,
		filepath.Join(namespace, "releases"), release, filepath.Join(release, nativeReceiptName)} {
		info, err := os.Lstat(path)
		if err != nil || !extensionRepairEntrySafe(info, true) {
			return false
		}
	}
	root, err := os.OpenRoot(release)
	if err != nil {
		return false
	}
	defer root.Close()
	pending := []string{"."}
	remaining := extensionRepairEntryLimit
	for len(pending) > 0 {
		path := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		directory, err := root.Open(path)
		if err != nil {
			return false
		}
		for {
			names, err := directory.Readdirnames(min(64, remaining+1))
			if err != nil && !errors.Is(err, io.EOF) || len(names) > remaining {
				_ = directory.Close()
				return false
			}
			remaining -= len(names)
			for _, name := range names {
				entry := filepath.Join(path, name)
				info, err := root.Lstat(entry)
				if err != nil || !extensionRepairEntrySafe(info, false) {
					_ = directory.Close()
					return false
				}
				if info.IsDir() {
					pending = append(pending, entry)
				}
			}
			if errors.Is(err, io.EOF) {
				break
			}
		}
		_ = directory.Close()
	}
	return true
}

func extensionRepairEntrySafe(info os.FileInfo, control bool) bool {
	mode := info.Mode()
	return (mode.IsDir() || mode.IsRegular()) && sys.FileOwnedByEffectiveUser(info) &&
		mode&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) == 0 && (!control || mode.Perm()&0022 == 0)
}
