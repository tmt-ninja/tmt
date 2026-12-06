package core

import (
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"
)

// NameLimit counts Unicode scalar values after trimming and NFKC.
const NameLimit = 64

var (
	ErrNameEmptyOrControl = errors.New("Identity name must not be empty or contain control characters.")
	ErrNamePaneTarget     = errors.New("Identity name must not look like a pane target.")
	ErrNameTooLong        = errors.New("Identity name must be at most 64 characters.")
)

// ValidatedName preserves the display spelling and its case-insensitive key.
type ValidatedName struct {
	display   Name
	canonical string
}

func (n ValidatedName) DisplayName() Name     { return n.display }
func (n ValidatedName) CanonicalName() string { return n.canonical }

const combiningGraphemeJoiner = "\u034f"

func TargetText(value string) string {
	trimmed := strings.TrimFunc(value, ecmascriptSpace)
	composed := norm.NFKC.String(trimmed)
	if strings.Count(composed, combiningGraphemeJoiner) == strings.Count(trimmed, combiningGraphemeJoiner) ||
		!utf8.ValidString(trimmed) {
		return composed
	}

	// x/text bounds nonstarter runs by adding joiners. Split at literal
	// joiners so only the synthetic ones are discarded. Sorting after
	// decomposition restores canonical order across the synthetic boundaries.
	segments := strings.Split(trimmed, combiningGraphemeJoiner)
	for i, segment := range segments {
		decomposed := strings.ReplaceAll(norm.NFKD.String(segment), combiningGraphemeJoiner, "")
		segments[i] = composeName(decomposed)
	}
	return strings.Join(segments, combiningGraphemeJoiner)
}

type nameRune struct {
	value rune
	class uint8
}

func composeName(decomposed string) string {
	runes := make([]nameRune, 0, utf8.RuneCountInString(decomposed))
	marks := 0
	orderMarks := func() {
		slices.SortStableFunc(runes[marks:], func(a, b nameRune) int { return int(a.class) - int(b.class) })
	}
	for _, value := range decomposed {
		class := norm.NFD.PropertiesString(string(value)).CCC()
		if class == 0 {
			orderMarks()
			marks = len(runes) + 1
		}
		runes = append(runes, nameRune{value, class})
	}
	orderMarks()

	// NFC on one unblocked pair supplies the Unicode composition mapping,
	// including Hangul, without imposing a limit on the whole mark run.
	var lastClass uint8
	starter := -1
	output := make([]rune, 0, len(runes))
	for _, item := range runes {
		if starter >= 0 && (lastClass == 0 || lastClass < item.class) {
			pair := norm.NFC.String(string(output[starter]) + string(item.value))
			combined, size := utf8.DecodeRuneInString(pair)
			if size == len(pair) {
				output[starter] = combined
				continue
			}
		}
		if item.class == 0 {
			starter = len(output)
		}
		output = append(output, item.value)
		lastClass = item.class
	}
	return string(output)
}

func NormalizeName(value string) string {
	return lowercaseName(TargetText(value))
}

type sigmaContext uint8

const (
	sigmaBoundary sigmaContext = iota
	sigmaCased
	sigmaIgnorable
)

func lowercaseName(target string) string {
	lower := cases.Lower(language.Und)
	if !strings.ContainsRune(target, 'Σ') {
		return lower.String(target)
	}

	// Probe the same Unicode casing tables with a single rune in context.
	// A cased rune blocks final sigma on its own. An ignorable rune only
	// blocks it when a cased rune follows it. Neither probe hits the limit.
	contexts := make(map[rune]sigmaContext)
	classify := func(value rune) sigmaContext {
		if class, found := contexts[value]; found {
			return class
		}
		class := sigmaBoundary
		probe := "AΣ" + string(value)
		switch {
		case strings.HasPrefix(lower.String(probe), "aσ"):
			class = sigmaCased
		case strings.HasPrefix(lower.String(probe+"A"), "aσ"):
			class = sigmaIgnorable
		}
		contexts[value] = class
		return class
	}

	var result strings.Builder
	previous := sigmaBoundary
	consumed := 0
	for i, value := range target {
		if value == 'Σ' {
			result.WriteString(target[consumed:i])
			consumed = i + len("Σ")
			next := sigmaBoundary
			if previous == sigmaCased {
				for _, following := range target[consumed:] {
					if next = classify(following); next != sigmaIgnorable {
						break
					}
				}
			}
			if previous == sigmaCased && next != sigmaCased {
				result.WriteRune('ς')
			} else {
				result.WriteRune('σ')
			}
			previous = sigmaCased
		} else if class := classify(value); class != sigmaIgnorable {
			previous = class
		}
	}
	result.WriteString(target[consumed:])
	return lower.String(result.String())
}

// IsPaneTarget uses this process's registered hosts (native is_pane_target).
func IsPaneTarget(value string) bool {
	return RegisteredHostTargets().IsPaneTarget(value)
}

// ValidateName checks a new name against this process's registered target
// grammars (native validate_name) and applies the length limit. Existing
// identities may retain older names.
func ValidateName(value string) (ValidatedName, error) {
	return RegisteredHostTargets().ValidateName(value)
}

func ValidateExistingName(value string) (ValidatedName, error) {
	return (HostTargets{}).validateName(value, false)
}

// ValidateName refuses new names when either their text or their lookup key
// addresses a pane in this invocation.
func (targets HostTargets) ValidateName(value string) (ValidatedName, error) {
	return targets.validateName(value, true)
}

func (targets HostTargets) validateName(value string, newName bool) (ValidatedName, error) {
	display := strings.TrimFunc(value, ecmascriptSpace)
	if display == "" || !utf8.ValidString(display) || strings.ContainsFunc(display, func(r rune) bool {
		return r < 0x20 || r == 0x7f
	}) {
		return ValidatedName{}, ErrNameEmptyOrControl
	}
	target := TargetText(display)
	canonical := lowercaseName(target)
	if isTmuxTarget(canonical) {
		return ValidatedName{}, ErrNamePaneTarget
	}
	if newName {
		if targets.isPaneTargetText(target) || targets.IsPaneTarget(canonical) {
			return ValidatedName{}, ErrNamePaneTarget
		}
		if utf8.RuneCountInString(target) > NameLimit {
			return ValidatedName{}, ErrNameTooLong
		}
	}
	return ValidatedName{display: Name(display), canonical: canonical}, nil
}

func isPTYPaneID(value string) bool {
	suffix, ok := strings.CutPrefix(value, "pty_")
	if !ok || len(suffix) == 0 || len(suffix) > 64 {
		return false
	}
	for _, b := range []byte(suffix) {
		if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'z') {
			return false
		}
	}
	return true
}

func isTmuxTarget(value string) bool {
	if id, ok := strings.CutPrefix(value, "%"); ok && isASCIIDigits(id) {
		return true
	}
	if session, pane, ok := strings.Cut(value, ":"); ok {
		return session != "" && !strings.ContainsFunc(session, ecmascriptSpace) && isWindowPane(pane)
	}
	return isWindowPane(value)
}

func isWindowPane(value string) bool {
	window, pane, ok := strings.Cut(value, ".")
	return ok && isASCIIDigits(window) && isASCIIDigits(pane)
}

func isASCIIDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// CommandWord quotes one shell argument for a command shown in a hint.
func CommandWord(value string) string {
	if value != "" && !strings.ContainsFunc(value, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-._", r))
	}) {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}
