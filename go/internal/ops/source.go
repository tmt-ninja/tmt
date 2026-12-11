package ops

import (
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// Column sources (source.rs): where a configured column reads its value.

const sourcePaths = "member, presence, cwd, target, session.driver, session.model, " +
	"session.usage.tokens, session.usage.remaining, meta.<key>, meta.squad.<field>, " +
	"fields.<provided field>, usage.w1, usage.w2, usage.w3 (board only)"

type originKind uint8

const (
	originMember originKind = iota
	originPresence
	originCwd
	originTarget
	originSessionDriver
	originSessionModel
	originUsageTokens
	originObservedWindow
	originUsageRemaining
	originMeta
	originSquadField
)

// ColumnSource is a parsed `from` path.
type ColumnSource struct {
	Path   string
	kind   originKind
	window int
	key    string
}

// Format is how a column shows its value.
type Format string

const (
	FormatText   Format = "text"
	FormatTokens Format = "tokens"
	FormatAge    Format = "age"
	FormatCount  Format = "count"
)

func parseFormat(name string) (Format, bool) {
	switch Format(name) {
	case FormatText, FormatTokens, FormatAge, FormatCount:
		return Format(name), true
	}
	return "", false
}

func metadataKey(key string) bool {
	if key == "" || len(key) > 128 || strings.HasPrefix(key, ".") || strings.HasSuffix(key, ".") || strings.Contains(key, "..") {
		return false
	}
	for _, b := range []byte(key) {
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '.' || b == '_' || b == '-') {
			return false
		}
	}
	return true
}

// parseColumnSource is ColumnSource::parse.
func parseColumnSource(path string, field, provided func(string) bool) (*ColumnSource, bool) {
	source := &ColumnSource{Path: path}
	switch path {
	case "member":
		source.kind = originMember
	case "presence":
		source.kind = originPresence
	case "cwd":
		source.kind = originCwd
	case "target":
		source.kind = originTarget
	case "session.driver":
		source.kind = originSessionDriver
	case "session.model":
		source.kind = originSessionModel
	case "session.usage.tokens":
		source.kind = originUsageTokens
	case "session.usage.remaining":
		source.kind = originUsageRemaining
	case "usage.w1", "usage.w2", "usage.w3":
		source.kind, source.window = originObservedWindow, int(path[len(path)-1]-'1')
	default:
		if name, ok := strings.CutPrefix(path, "fields."); ok {
			if !provided(name) {
				return nil, false
			}
			source.kind, source.key = originSquadField, name
			break
		}
		key, ok := strings.CutPrefix(path, "meta.")
		if !ok {
			return nil, false
		}
		if name, ok := strings.CutPrefix(key, "squad."); ok {
			if !field(name) {
				return nil, false
			}
			source.kind, source.key = originSquadField, name
		} else {
			if !metadataKey(key) {
				return nil, false
			}
			source.kind, source.key = originMeta, key
		}
	}
	return source, true
}

// Window is the observed token window index of usage.wN.
func (s *ColumnSource) Window() (int, bool) {
	if s == nil || s.kind != originObservedWindow {
		return 0, false
	}
	return s.window, true
}

// BoardOnly sources have no value outside the board.
func (s *ColumnSource) BoardOnly() bool { _, ok := s.Window(); return ok }

// ReadsMetadata reports a meta.<key> source.
func (s *ColumnSource) ReadsMetadata() bool { return s != nil && s.kind == originMeta }

var modelFamilies = []string{"opus", "sonnet", "haiku", "fable", "sol", "astra", "luna"}

// modelName is source.rs model_name: the model family, else the full name.
func modelName(name string) string {
	for _, component := range strings.FieldsFunc(name, func(c rune) bool {
		return !(c < 0x80 && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'))
	}) {
		for _, family := range modelFamilies {
			if strings.EqualFold(component, family) {
				return family
			}
		}
	}
	return name
}

// sourceNumber is source.rs number: a JSON number or a numeric string, finite.
func sourceNumber(value any) (float64, bool) {
	var number float64
	switch typed := value.(type) {
	case Number:
		parsed, err := strconv.ParseFloat(string(typed), 64)
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			return 0, false
		}
		number = parsed
	case string:
		text := strings.TrimSpace(typed)
		// Rust's f64 parser has no hex floats or digit separators.
		if strings.ContainsAny(text, "xX_") {
			return 0, false
		}
		parsed, err := strconv.ParseFloat(text, 64)
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			return 0, false
		}
		number = parsed
	default:
		return 0, false
	}
	return number, !math.IsInf(number, 0) && !math.IsNaN(number)
}

// renderValue is source.rs render_value; false is no value.
func renderValue(value any, format Format, nowMS uint64) (string, bool) {
	text := func() (string, bool) {
		switch typed := value.(type) {
		case string:
			return typed, true
		case nil:
			return "", false
		}
		return Encode(value), true
	}
	if format == FormatText {
		return text()
	}
	number, ok := sourceNumber(value)
	if !ok {
		return text()
	}
	switch format {
	case FormatTokens:
		return formatTokens(saturatingU128(math.Round(number))), true
	case FormatAge:
		return formatAge(float64(nowMS) - number), true
	}
	return formatCount(number), true
}

var maxU128 = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 128), big.NewInt(1))

// saturatingU128 is Rust's `f64 as u128`.
func saturatingU128(number float64) *big.Int {
	if number <= 0 || math.IsNaN(number) {
		return new(big.Int)
	}
	value, _ := new(big.Float).SetFloat64(number).Int(nil)
	if value.Cmp(maxU128) > 0 {
		return new(big.Int).Set(maxU128)
	}
	return value
}

// formatTokens is source.rs tokens: 999, 1.2k, 12.3M, 999B.
func formatTokens(value *big.Int) string {
	n := func(v int64) *big.Int { return big.NewInt(v) }
	if value.Cmp(n(1_000)) < 0 {
		return value.String()
	}
	var scale *big.Int
	suffix := "k"
	switch {
	case value.Cmp(n(1_000_000_000)) >= 0:
		scale, suffix = n(1_000_000_000), "B"
	case value.Cmp(n(1_000_000)) >= 0:
		scale, suffix = n(1_000_000), "M"
	default:
		scale = n(1_000)
	}
	half := new(big.Int).Quo(scale, n(2))
	if scale.Cmp(n(1_000_000_000)) < 0 && value.Cmp(new(big.Int).Sub(new(big.Int).Mul(scale, n(1_000)), half)) >= 0 {
		scale = new(big.Int).Mul(scale, n(1_000))
		half = new(big.Int).Quo(scale, n(2))
		if scale.Cmp(n(1_000_000)) == 0 {
			suffix = "M"
		} else {
			suffix = "B"
		}
	}
	whole, remainder := new(big.Int).QuoRem(value, scale, new(big.Int))
	if whole.Cmp(n(100)) < 0 {
		tenths := new(big.Int).Mul(whole, n(10))
		tenths.Add(tenths, new(big.Int).Quo(new(big.Int).Add(new(big.Int).Mul(remainder, n(10)), half), scale))
		if tenths.Cmp(n(1_000)) < 0 {
			t := tenths.Int64()
			return strconv.FormatInt(t/10, 10) + "." + strconv.FormatInt(t%10, 10) + suffix
		}
	}
	if remainder.Cmp(half) >= 0 {
		whole.Add(whole, n(1))
	}
	return whole.String() + suffix
}

func saturatingU64(number float64) uint64 {
	switch {
	case !(number > 0):
		return 0
	case number >= 18446744073709551615:
		return math.MaxUint64
	}
	return uint64(number)
}

func formatAge(elapsedMS float64) string {
	seconds := saturatingU64(elapsedMS / 1_000)
	switch {
	case seconds < 60:
		return strconv.FormatUint(seconds, 10) + "s"
	case seconds < 3_600:
		return strconv.FormatUint(seconds/60, 10) + "m"
	case seconds < 86_400:
		return strconv.FormatUint(seconds/3_600, 10) + "h"
	}
	return strconv.FormatUint(seconds/86_400, 10) + "d"
}

func formatCount(number float64) string {
	rounded := math.Round(number)
	var whole int64
	switch {
	case rounded >= 9223372036854775807:
		whole = math.MaxInt64
	case rounded <= -9223372036854775808:
		whole = math.MinInt64
	default:
		whole = int64(rounded)
	}
	magnitude := uint64(whole)
	if whole < 0 {
		magnitude = uint64(-(whole + 1)) + 1
	}
	digits := strconv.FormatUint(magnitude, 10)
	var grouped strings.Builder
	if whole < 0 {
		grouped.WriteByte('-')
	}
	for index := range len(digits) {
		if index > 0 && (len(digits)-index)%3 == 0 {
			grouped.WriteByte(',')
		}
		grouped.WriteByte(digits[index])
	}
	return grouped.String()
}

func (s *ColumnSource) raw(member *Member) (any, bool) {
	text := func(value any) (any, bool) {
		if text, ok := value.(string); ok {
			return text, true
		}
		return nil, false
	}
	seen := member.Seen
	usage := Path(seen, "resume", "usage")
	switch s.kind {
	case originMember:
		return member.Name, true
	case originPresence:
		return member.Presence, true
	case originCwd:
		return text(Path(seen, "cwd"))
	case originTarget:
		return text(Path(seen, "target"))
	case originSessionDriver:
		return text(Path(seen, "resume", "driver"))
	case originSessionModel:
		if name, ok := Str(Path(seen, "resume", "model")); ok {
			return modelName(name), true
		}
	case originUsageTokens:
		if tokens, ok := U64(Path(usage, "tokens")); ok {
			return Number(strconv.FormatUint(tokens, 10)), true
		}
	case originUsageRemaining:
		used, usedOK := U64(Path(usage, "tokens"))
		window, windowOK := U64(Path(usage, "windowTokens"))
		if usedOK && windowOK {
			if used > window {
				used = window
			}
			return Number(strconv.FormatUint(window-used, 10)), true
		}
	case originMeta:
		if value, ok := member.Meta[s.key]; ok {
			return value, true
		}
	case originSquadField:
		if value, ok := member.Fields[s.key]; ok {
			return value, true
		}
	}
	return nil, false
}

// Number is the source's value as a finite number.
func (s *ColumnSource) Number(member *Member) (float64, bool) {
	raw, ok := s.raw(member)
	if !ok {
		return 0, false
	}
	return sourceNumber(raw)
}

// Value is the source's shown value; empty is none.
func (s *ColumnSource) Value(member *Member, format Format, nowMS uint64) (string, bool) {
	raw, ok := s.raw(member)
	if !ok {
		return "", false
	}
	shown, ok := renderValue(raw, format, nowMS)
	return shown, ok && shown != ""
}
