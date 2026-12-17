package release

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// SemanticVersion is a SemVer 2.0.0 version as the semver crate reads it:
// the one reader for native's selections, installed states, receipts and
// declared minimums (tmt-core native_install.rs, tmt-adapters
// native_install). The release index has its own, narrower grammar
// (parseNativeVersion).
type SemanticVersion struct {
	numbers [3]uint64
	pre     []string
	build   []string
}

// ParseSemanticVersion answers the semver crate's own error text.
func ParseSemanticVersion(s string) (SemanticVersion, error) {
	var version SemanticVersion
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
		version.pre, s, err = semanticIdentifiers(rest, position, true)
		if err != nil {
			return version, err
		}
	}
	if rest, ok := strings.CutPrefix(s, "+"); ok {
		position = "build metadata"
		var err error
		version.build, s, err = semanticIdentifiers(rest, position, false)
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

func semanticIdentifiers(s, position string, prerelease bool) ([]string, string, error) {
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
		if prerelease && len(identifier) > 1 && identifier[0] == '0' && semanticDigits(identifier) {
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

// Compare is the semver crate's total order: precedence, then build
// metadata.
func (v SemanticVersion) Compare(other SemanticVersion) int {
	if order := v.Precedence(other); order != 0 {
		return order
	}
	return slices.CompareFunc(v.build, other.build, compareBuildIdentifier)
}

// Accepts is native Channel::accepts for the two published channels
// (tmt-core native_install.rs :72-80). It answers for stable and alpha
// only: native's accepts admits ANY version on a PR channel, and this
// answers false for one, so a caller that can hold a PR channel must decide
// that case itself before asking.
func (c NativeChannel) Accepts(version SemanticVersion) bool {
	// PR admission verifies the archived version and source independently
	// (native Channel::accepts).
	if c.IsPR() {
		return true
	}
	if c == NativeStable {
		return len(version.pre) == 0
	}
	return c == NativeAlpha && len(version.pre) != 0 && version.pre[0] == "alpha"
}

func semanticDigits(text string) bool {
	return text != "" && !strings.ContainsFunc(text, func(r rune) bool { return r < '0' || r > '9' })
}

func compareBuildIdentifier(a, b string) int {
	switch {
	case semanticDigits(a) && semanticDigits(b):
		aValue, bValue := strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
		if order := cmp.Compare(len(aValue), len(bValue)); order != 0 {
			return order
		}
		if order := strings.Compare(aValue, bValue); order != 0 {
			return order
		}
		return cmp.Compare(len(a), len(b))
	case semanticDigits(a):
		return -1
	case semanticDigits(b):
		return 1
	default:
		return strings.Compare(a, b)
	}
}

// Precedence is SemVer precedence (the semver crate's cmp_precedence):
// build metadata does not take part.
func (v SemanticVersion) Precedence(minimum SemanticVersion) int {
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
		case semanticDigits(a) && semanticDigits(b):
			if order := cmp.Compare(len(a), len(b)); order != 0 {
				return order
			}
		case semanticDigits(a):
			return -1
		case semanticDigits(b):
			return 1
		}
		if order := strings.Compare(a, b); order != 0 {
			return order
		}
	}
	return cmp.Compare(len(v.pre), len(minimum.pre))
}
