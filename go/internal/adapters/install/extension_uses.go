//go:build darwin || linux

package install

import (
	"cmp"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const extensionUsesFile = "TMT-USES.json"
const extensionUsesLimit = 4 << 10

type ExtensionUseFacts struct {
	Feature   string  `json:"feature"`
	Label     string  `json:"label"`
	Extension string  `json:"extension"`
	Requires  string  `json:"requires"`
	Available bool    `json:"available"`
	Installed *string `json:"installed"`
	Reason    *string `json:"reason"`
}

type ExtensionUseStatus struct {
	ExtensionUseFacts
	Hint string `json:"hint"`
}

type ExtensionUseUndeclared struct{ Message string }

func (e *ExtensionUseUndeclared) Error() string { return e.Message }

func ValidExtensionUse(extension, feature string) bool {
	return officialExtension(extension) && validUseFeature(feature)
}

func officialExtension(name string) bool {
	switch name {
	case "ops", "remote", "colab", "digest":
		return true
	default:
		return false
	}
}

func validUseFeature(s string) bool {
	if len(s) == 0 || len(s) > 32 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-')
	})
}

type declaredExtensionUse struct {
	Feature   string `json:"feature"`
	Label     string `json:"label"`
	Extension string `json:"extension"`
	Requires  string `json:"requires"`
	minimum   extensionVersion
}

type extensionDeclaration struct {
	Uses             []declaredExtensionUse
	RequiresCLI      string
	MessageProtocols []uint8
}

var errExtensionReceipt = errors.New("invalid native extension installation")

func parseExtensionDeclaration(owner string, data []byte) (extensionDeclaration, error) {
	var wire struct {
		Version   int                    `json:"version"`
		Uses      []declaredExtensionUse `json:"uses"`
		Requires  jsontext.Value         `json:"requiresCli"`
		Protocols jsontext.Value         `json:"messageProtocols"`
	}
	if len(data) > extensionUsesLimit || json.Unmarshal(data, &wire, json.RejectUnknownMembers(true), jsontext.AllowDuplicateNames(true)) != nil ||
		wire.Version != 1 || wire.Uses == nil || len(wire.Uses) > 8 {
		return extensionDeclaration{}, errExtensionReceipt
	}
	var requires string
	if wire.Requires != nil {
		if json.Unmarshal(wire.Requires, &requires) != nil {
			return extensionDeclaration{}, errExtensionReceipt
		}
		if _, ok := parseExtensionMinimum(requires); !ok {
			return extensionDeclaration{}, errExtensionReceipt
		}
	}
	var protocols []uint8
	if wire.Protocols != nil {
		var values []uint16
		if json.Unmarshal(wire.Protocols, &values) != nil || len(values) == 0 || len(values) > 8 {
			return extensionDeclaration{}, errExtensionReceipt
		}
		var last uint16
		for _, value := range values {
			if value <= last || value > 255 {
				return extensionDeclaration{}, errExtensionReceipt
			}
			last = value
			protocols = append(protocols, uint8(value))
		}
	}
	features := make(map[string]bool, len(wire.Uses))
	for i := range wire.Uses {
		use := &wire.Uses[i]
		minimum, valid := parseExtensionMinimum(use.Requires)
		if !valid || !validUseFeature(use.Feature) || features[use.Feature] ||
			!officialExtension(use.Extension) || use.Extension == owner || !validUseLabel(use.Label) {
			return extensionDeclaration{}, errExtensionReceipt
		}
		features[use.Feature], use.minimum = true, minimum
	}
	return extensionDeclaration{Uses: wire.Uses, RequiresCLI: requires, MessageProtocols: protocols}, nil
}

// MessageProtocols returns the message-protocol versions the installed,
// verified release of product declares, ascending; empty when it declares
// none. An error means product has no readable managed installation under
// prefix (native native_install/uses.rs message_protocols).
func MessageProtocols(prefix, product string) ([]uint8, error) {
	receipt, err := inspectExtensionReceipt(prefix, product)
	if err != nil {
		return nil, err
	}
	return receipt.declaration.MessageProtocols, nil
}

func validUseLabel(label string) bool {
	length := utf8.RuneCountInString(label)
	return length >= 1 && length <= 48 && !strings.ContainsFunc(label, func(r rune) bool {
		return unicode.IsControl(r) || strings.ContainsRune("\u061c\u200e\u200f\u2028\u2029", r) ||
			(r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069')
	})
}

// CheckExtensionUse reads only the managed receipts and payloads under prefix.
func CheckExtensionUse(prefix, caller, feature string) (ExtensionUseStatus, error) {
	if !ValidExtensionUse(caller, feature) {
		return ExtensionUseStatus{}, errExtensionReceipt
	}
	calling, err := inspectExtensionReceipt(prefix, caller)
	if errors.Is(err, fs.ErrNotExist) {
		return ExtensionUseStatus{}, &ExtensionUseUndeclared{caller + " has no managed installation to read its optional uses from."}
	}
	if err != nil {
		return ExtensionUseStatus{}, err
	}
	for _, use := range calling.declaration.Uses {
		if use.Feature == feature {
			return installedExtensionUse(prefix, use), nil
		}
	}
	return ExtensionUseStatus{}, &ExtensionUseUndeclared{fmt.Sprintf("%s declares no optional use named %s.", caller, feature)}
}

// ExtensionAffectedUse identifies one currently working optional feature
// that would stop working after the selected change.
type ExtensionAffectedUse struct {
	Extension string `json:"extension"`
	Feature   string `json:"feature"`
	Label     string `json:"label"`
}

// AffectedExtensionUses ports native uses.rs::affected for one declaring
// extension. An empty replacement denotes removal.
func AffectedExtensionUses(prefix, owner, target, replacement string) []ExtensionAffectedUse {
	if owner == target || !officialExtension(owner) || !officialExtension(target) {
		return nil
	}
	var next extensionVersion
	if replacement != "" {
		version, ok := parseExtensionVersion(replacement)
		if !ok {
			return nil
		}
		next = version
	}
	receipt, err := inspectExtensionReceipt(prefix, owner)
	if err != nil {
		return nil
	}
	var affected []ExtensionAffectedUse
	for _, use := range receipt.declaration.Uses {
		if use.Extension == target && (replacement == "" || next.compareMinimum(use.minimum) < 0) &&
			installedExtensionUse(prefix, use).Available {
			affected = append(affected, ExtensionAffectedUse{Extension: owner, Feature: use.Feature, Label: use.Label})
		}
	}
	return affected
}

type extensionVersion struct {
	numbers [3]uint64
	pre     []string
	build   []string
}

func parseExtensionMinimum(s string) (extensionVersion, bool) {
	text, ok := strings.CutPrefix(s, ">=")
	if !ok || len(s) > 64 || strings.Contains(text, "+") {
		return extensionVersion{}, false
	}
	return parseExtensionVersion(text)
}

func parseExtensionVersion(s string) (extensionVersion, bool) {
	version, err := parseExtensionReleaseVersion(s)
	return version, err == nil
}

func parseExtensionReleaseVersion(s string) (extensionVersion, error) {
	var version extensionVersion
	if s == "" {
		return version, errors.New("empty string, expected a semver version")
	}
	position := ""
	for i, field := range [...]string{"major version number", "minor version number", "patch version number"} {
		position = field
		n := strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' })
		if n < 0 {
			n = len(s)
		}
		if n == 0 {
			if s == "" {
				return version, fmt.Errorf("unexpected end of input while parsing %s", position)
			}
			bad, _ := utf8.DecodeRuneInString(s)
			return version, fmt.Errorf("unexpected character %q while parsing %s", bad, position)
		}
		if n > 1 && s[0] == '0' {
			return version, fmt.Errorf("invalid leading zero in %s", position)
		}
		number, err := strconv.ParseUint(s[:n], 10, 64)
		if err != nil {
			return version, fmt.Errorf("value of %s exceeds u64::MAX", position)
		}
		version.numbers[i] = number
		s = s[n:]
		if i == 2 {
			break
		}
		rest, hasDot := strings.CutPrefix(s, ".")
		if !hasDot {
			if s == "" {
				return version, fmt.Errorf("unexpected end of input while parsing %s", position)
			}
			bad, _ := utf8.DecodeRuneInString(s)
			return version, fmt.Errorf("unexpected character %q after %s", bad, position)
		}
		s = rest
	}
	if rest, ok := strings.CutPrefix(s, "-"); ok {
		position = "pre-release identifier"
		var err error
		version.pre, s, err = extensionVersionIdentifiers(rest, position, true)
		if err != nil {
			return version, err
		}
	}
	if rest, ok := strings.CutPrefix(s, "+"); ok {
		position = "build metadata"
		var err error
		version.build, s, err = extensionVersionIdentifiers(rest, position, false)
		if err != nil {
			return version, err
		}
	}
	if s != "" {
		bad, _ := utf8.DecodeRuneInString(s)
		return version, fmt.Errorf("unexpected character %q after %s", bad, position)
	}
	return version, nil
}

func extensionVersionIdentifiers(s, position string, prerelease bool) ([]string, string, error) {
	var identifiers []string
	for {
		n := strings.IndexFunc(s, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-')
		})
		if n < 0 {
			n = len(s)
		}
		if n == 0 {
			return nil, "", fmt.Errorf("empty identifier segment in %s", position)
		}
		identifier := s[:n]
		if prerelease && len(identifier) > 1 && identifier[0] == '0' && decimalIdentifier(identifier) {
			return nil, "", fmt.Errorf("invalid leading zero in %s", position)
		}
		identifiers = append(identifiers, identifier)
		s = s[n:]
		if rest, hasDot := strings.CutPrefix(s, "."); hasDot {
			s = rest
		} else {
			return identifiers, s, nil
		}
	}
}

// ExtensionVersionNewer compares verified extension receipt and release versions.
func ExtensionVersionNewer(latest, installed string) bool {
	candidate, ok := parseExtensionVersion(latest)
	current, valid := parseExtensionVersion(installed)
	return ok && valid && candidate.compareMinimum(current) > 0
}

// ExtensionUpgradeVersionNewer matches native upgrade_all's full semver
// ordering, including build metadata when the precedence is equal.
func ExtensionUpgradeVersionNewer(latest, installed string) (bool, error) {
	candidate, err := parseExtensionReleaseVersion(latest)
	if err != nil {
		return false, err
	}
	current, err := parseExtensionReleaseVersion(installed)
	if err != nil {
		return false, err
	}
	if order := candidate.compareMinimum(current); order != 0 {
		return order > 0, nil
	}
	return slices.CompareFunc(candidate.build, current.build, compareExtensionBuildIdentifier) > 0, nil
}

func compareExtensionBuildIdentifier(a, b string) int {
	switch {
	case decimalIdentifier(a) && decimalIdentifier(b):
		aValue, bValue := strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
		if order := cmp.Compare(len(aValue), len(bValue)); order != 0 {
			return order
		}
		if order := strings.Compare(aValue, bValue); order != 0 {
			return order
		}
		return cmp.Compare(len(a), len(b))
	case decimalIdentifier(a):
		return -1
	case decimalIdentifier(b):
		return 1
	default:
		return strings.Compare(a, b)
	}
}

func decimalIdentifier(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool { return r < '0' || r > '9' })
}

// Build metadata is irrelevant here because the declared minimum has none.
func (v extensionVersion) compareMinimum(minimum extensionVersion) int {
	for i, number := range v.numbers {
		if order := cmp.Compare(number, minimum.numbers[i]); order != 0 {
			return order
		}
	}
	switch {
	case len(v.pre) == 0 && len(minimum.pre) != 0:
		return 1
	case len(v.pre) != 0 && len(minimum.pre) == 0:
		return -1
	}
	for i := 0; i < min(len(v.pre), len(minimum.pre)); i++ {
		a, b := v.pre[i], minimum.pre[i]
		switch {
		case decimalIdentifier(a) && decimalIdentifier(b):
			if order := cmp.Compare(len(a), len(b)); order != 0 {
				return order
			}
		case decimalIdentifier(a):
			return -1
		case decimalIdentifier(b):
			return 1
		}
		if order := strings.Compare(a, b); order != 0 {
			return order
		}
	}
	return cmp.Compare(len(v.pre), len(minimum.pre))
}

func installedExtensionUse(prefix string, use declaredExtensionUse) ExtensionUseStatus {
	status := ExtensionUseStatus{ExtensionUseFacts: ExtensionUseFacts{
		Feature: use.Feature, Label: use.Label, Extension: use.Extension, Requires: use.Requires,
	}}
	var receipt installedExtensionReceipt
	_, err := os.Lstat(filepath.Join(prefix, "bin", "tmt-"+use.Extension))
	if !errors.Is(err, fs.ErrNotExist) {
		receipt, err = inspectExtensionReceipt(prefix, use.Extension)
	}
	var reason string
	switch {
	case errors.Is(err, fs.ErrNotExist):
		reason = "missing"
	case err != nil:
		reason = "damaged"
	default:
		status.Installed = &receipt.versionText
		if receipt.version.compareMinimum(use.minimum) >= 0 {
			status.Available = true
			return status
		}
		reason = "tooOld"
	}
	status.Reason = &reason
	status.Hint = status.ListingHint("")
	return status
}

// ListingHint follows native UseStatus::hint, including a non-default prefix.
func (status ExtensionUseStatus) ListingHint(prefix string) string {
	if status.Reason == nil {
		return ""
	}
	name := status.Extension
	title := strings.ToUpper(name[:1]) + name[1:]
	label := status.Label
	var suffix string
	if prefix != "" {
		suffix = " --prefix " + ExtensionCommandWord(prefix)
	}
	switch *status.Reason {
	case "missing":
		return fmt.Sprintf("%s needs the %s extension: tmt extension install %s --yes%s", label, title, name, suffix)
	case "tooOld":
		return fmt.Sprintf("%s needs %s %s or newer (installed %s): tmt extension upgrade %s --yes%s",
			label, title, strings.TrimPrefix(status.Requires, ">="), *status.Installed, name, suffix)
	default:
		return fmt.Sprintf("%s needs the %s extension, which is installed but damaged: run tmt extension ls%s for its repair", label, title, suffix)
	}
}

// ExtensionCommandWord is the native install guidance's shell-word format.
func ExtensionCommandWord(value string) string {
	if value != "" && !strings.ContainsFunc(value, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-:=@%+,", r))
	}) {
		return value
	}
	return core.CommandWord(value)
}
