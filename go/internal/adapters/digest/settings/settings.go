// Package settings owns the Digest extension's digest.toml document.
package settings

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const MaxMillis uint64 = 9_007_199_254_740_991

type Failure struct {
	Code    string
	Message string
}

type Config struct {
	Default    string
	Enabled    bool
	FlushCount int64
}

func invalid(message string) *Failure {
	return &Failure{"DIGEST_SETTINGS_INVALID", message}
}

func parse(data []byte) (Config, *Failure) {
	document, failure := decode(data)
	if failure != nil {
		return Config{}, failure
	}
	return validate(document)
}

func decode(data []byte) (map[string]any, *Failure) {
	if !utf8.Valid(data) {
		return nil, invalid("digest.toml must be UTF-8")
	}
	var document map[string]any
	if err := toml.Unmarshal(data, &document); err != nil {
		return nil, invalid("Invalid digest.toml: " + err.Error())
	}
	return document, nil
}

func validate(document map[string]any) (Config, *Failure) {
	cfg := Config{Default: "auto", Enabled: true, FlushCount: 10}
	if value, found := document["default"]; found {
		mode, ok := value.(string)
		if !ok {
			return cfg, invalid("default must be a duration, auto or off")
		}
		if failure := validMode(mode); failure != nil {
			return cfg, failure
		}
		cfg.Default = ModeText(mode)
	}
	if value, found := document["enabled"]; found {
		enabled, ok := value.(bool)
		if !ok {
			return cfg, invalid("enabled must be true or false")
		}
		cfg.Enabled = enabled
	}
	if failure := validateCaps(document); failure != nil {
		return cfg, failure
	}
	if value, found := document["flushCount"]; found {
		count, ok := value.(int64)
		if !ok || count <= 0 {
			return cfg, invalid("flushCount must be a positive integer")
		}
		cfg.FlushCount = count
	}
	if failure := validateAttribution(document, "defaultSetByIdentityId", "defaultSetAtMs"); failure != nil {
		return cfg, failure
	}
	if value, found := document["members"]; found {
		members, ok := value.(map[string]any)
		if !ok {
			return cfg, invalid("members must be a UUID-keyed table")
		}
		for id, entry := range members {
			if !core.ValidUUID(id) {
				return cfg, invalid("Member keys must be canonical identity UUIDs")
			}
			row, ok := entry.(map[string]any)
			if !ok {
				return cfg, invalid("Each member must be a table")
			}
			mode, ok := row["mode"].(string)
			if !ok {
				return cfg, invalid("Member mode must be a duration, auto or off")
			}
			if failure := validMode(mode); failure != nil {
				return cfg, failure
			}
			if failure := validateCaps(row); failure != nil {
				return cfg, failure
			}
			if mode != "auto" && (row["maxWait"] != nil || row["maxCount"] != nil) {
				return cfg, invalid("maxWait and maxCount apply to an auto member only")
			}
			if failure := validateAttribution(row, "setByIdentityId", "setAtMs"); failure != nil {
				return cfg, failure
			}
		}
	}
	cfg.Enabled = cfg.Enabled && cfg.Default != "off"
	return cfg, nil
}

func validMode(mode string) *Failure {
	if mode == "off" || mode == "auto" {
		return nil
	}
	if _, ok := DurationMillis(mode); !ok {
		return invalid("Use a time with a unit, for example 10m, or auto, off or default")
	}
	return nil
}

func validateCaps(row map[string]any) *Failure {
	if _, ok := row["lowInterval"]; ok {
		if !core.ValidLowMaxWaitMs(storedLowMaxWait(row)) {
			return invalid("lowInterval must be between 30s and 1h")
		}
	}
	if value, found := row["maxWait"]; found {
		text, ok := value.(string)
		if !ok {
			return invalid("maxWait must be a duration string such as '90s'")
		}
		ms, ok := DurationMillis(text)
		if !ok || ms < 30_000 || ms > 3_600_000 {
			return invalid("The longest wait must be a duration from 30s to 1h (3600s)")
		}
	}
	if value, found := row["maxCount"]; found {
		count, ok := value.(int64)
		if !ok || count < 1 || count > 100 {
			return invalid("The most messages held must be a whole number from 1 to 100")
		}
	}
	return nil
}

func validateAttribution(row map[string]any, setter, at string) *Failure {
	if value, found := row[setter]; found {
		id, ok := value.(string)
		if !ok || !core.ValidUUID(id) {
			return invalid(setter + " must be a canonical identity UUID")
		}
	}
	if value, found := row[at]; found {
		stamp, ok := value.(int64)
		if !ok || stamp < 0 || uint64(stamp) > MaxMillis {
			return invalid(at + " must be a nonnegative JS-safe integer")
		}
	}
	return nil
}

// ModeText canonicalizes a bare decimal duration into seconds.
func ModeText(mode string) string {
	if mode != "" && '0' <= mode[len(mode)-1] && mode[len(mode)-1] <= '9' {
		return mode + "s"
	}
	return mode
}

func capsText(ms uint64) string {
	if ms%1000 == 0 {
		return fmt.Sprintf("%ds", ms/1000)
	}
	return fmt.Sprintf("%dms", ms)
}

type GlobalEdit struct {
	Mode      string
	Setter    string
	AtMs      int64
	MaxWaitMs *uint64
	MaxCount  *uint64
}

func (edit GlobalEdit) rootFields(current Config) ([]field, *Failure) {
	if (edit.MaxWaitMs != nil || edit.MaxCount != nil) && edit.Mode != "auto" {
		return nil, invalid("--max-wait and --max-count apply to auto only")
	}
	switch edit.Mode {
	case "off":
		return []field{{key: "enabled", literal: "false"}}, nil
	case "on":
		fields := []field{{key: "enabled"}}
		if current.Default == "off" {
			fields = append(fields, field{key: "default", literal: `"auto"`})
		}
		return fields, nil
	}
	if failure := validMode(edit.Mode); failure != nil {
		return nil, failure
	}
	if edit.Setter != "" && !core.ValidUUID(edit.Setter) || edit.AtMs < 0 || uint64(edit.AtMs) > MaxMillis {
		return nil, invalid("Invalid identity or write timestamp")
	}
	fields := []field{
		{"default", strconv.Quote(ModeText(edit.Mode))},
		{"defaultSetAtMs", strconv.FormatInt(edit.AtMs, 10)},
		{key: "defaultSetByIdentityId"},
	}
	if edit.Setter != "" {
		fields[2].literal = strconv.Quote(edit.Setter)
	}
	if edit.MaxWaitMs != nil {
		fields = append(fields, field{"maxWait", strconv.Quote(capsText(*edit.MaxWaitMs))})
	}
	if edit.MaxCount != nil {
		fields = append(fields, field{"maxCount", strconv.FormatUint(*edit.MaxCount, 10)})
	}
	return append(fields, field{key: "enabled"}), nil
}

// DurationMillis accepts only exact positive whole milliseconds, as settings.rs does.
func DurationMillis(value string) (uint64, bool) {
	number, unit := value, uint64(1000)
	for _, candidate := range []struct {
		suffix string
		ms     uint64
	}{{"ms", 1}, {"s", 1000}, {"m", 60_000}, {"h", 3_600_000}, {"d", 86_400_000}} {
		if prefix, ok := strings.CutSuffix(value, candidate.suffix); ok {
			number, unit = prefix, candidate.ms
			break
		}
	}
	whole, fraction, decimal := strings.Cut(number, ".")
	if !decimalDigits(whole) || (decimal && (len(fraction) > 9 || !decimalDigits(fraction))) {
		return 0, false
	}
	base, err := strconv.ParseUint(whole, 10, 64)
	if err != nil || base > MaxMillis/unit {
		return 0, false
	}
	milliseconds := base * unit
	if decimal {
		digits, err := strconv.ParseUint(fraction, 10, 64)
		if err != nil {
			return 0, false
		}
		scale := uint64(1)
		for range len(fraction) {
			scale *= 10
		}
		digits *= unit
		if digits%scale != 0 {
			return 0, false
		}
		milliseconds += digits / scale
	}
	if milliseconds == 0 || milliseconds > MaxMillis {
		return 0, false
	}
	return milliseconds, true
}

func decimalDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, digit := range text {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}
