package colabdecoder

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/reearth/ygo/encoding"
)

// ErrRejected is a decoded update that cannot produce an admitted Colab projection.
var ErrRejected = errors.New("Colab decoder rejected the projection")

// projectedAny converts a Yjs Any value read by ygo into the projection value
// the native child produces: yrs serializes a number as an integer when it
// converts to i64 without loss, else as a float (null when not finite), and
// a buffer as its byte values. Numbers keep their literal as json.Number.
func projectedAny(value any) (any, bool) {
	switch v := value.(type) {
	case nil, bool, string:
		return v, true
	case int64:
		return json.Number(strconv.FormatInt(v, 10)), true
	case encoding.BigInt:
		return json.Number(strconv.FormatInt(int64(v), 10)), true
	case float32:
		return projectedFloat(float64(v)), true
	case float64:
		return projectedFloat(v), true
	case []byte:
		out := make([]any, len(v))
		for i, b := range v {
			out[i] = json.Number(strconv.Itoa(int(b)))
		}
		return out, true
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			converted, ok := projectedAny(item)
			if !ok {
				return nil, false
			}
			out[i] = converted
		}
		return out, true
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			converted, ok := projectedAny(item)
			if !ok {
				return nil, false
			}
			out[key] = converted
		}
		return out, true
	}
	return nil, false
}

func projectedFloat(f float64) any {
	if i, ok := losslessInt(f); ok {
		return json.Number(strconv.FormatInt(i, 10))
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	return json.Number(ryuFormat(f))
}

// losslessInt is yrs Number::as_i64 for a float: Rust's saturating cast,
// kept only when it converts back to the same value.
func losslessInt(f float64) (int64, bool) {
	var i int64
	switch {
	case math.IsNaN(f):
		i = 0
	case f >= math.MaxInt64:
		i = math.MaxInt64
	case f <= math.MinInt64:
		i = math.MinInt64
	default:
		i = int64(f)
	}
	return i, float64(i) == f
}

// ryuFormat writes a finite float as the native JSON does: the shortest
// digits, plain between 1e-5 and 1e16, else one digit, a fraction and a
// signed exponent (`1e+21`, `1e-7`).
func ryuFormat(f float64) string {
	scientific := strconv.FormatFloat(math.Abs(f), 'e', -1, 64)
	mantissa, exponent, _ := strings.Cut(scientific, "e")
	digits := strings.Replace(mantissa, ".", "", 1)
	e, _ := strconv.Atoi(exponent)
	length := len(digits)
	k := e - (length - 1) // the exponent of the last digit
	kk := length + k      // where the decimal point falls
	var out strings.Builder
	if math.Signbit(f) {
		out.WriteByte('-')
	}
	switch {
	case k >= 0 && kk <= 16:
		out.WriteString(digits)
		out.WriteString(strings.Repeat("0", k))
		out.WriteString(".0")
	case kk > 0 && kk <= 16:
		out.WriteString(digits[:kk])
		out.WriteByte('.')
		out.WriteString(digits[kk:])
	case kk > -5 && kk <= 0:
		out.WriteString("0.")
		out.WriteString(strings.Repeat("0", -kk))
		out.WriteString(digits)
	default:
		out.WriteString(digits[:1])
		if length > 1 {
			out.WriteByte('.')
			out.WriteString(digits[1:])
		}
		out.WriteByte('e')
		if kk > 0 {
			out.WriteByte('+')
		}
		out.WriteString(strconv.Itoa(kk - 1))
	}
	return out.String()
}

// appendJSON writes a projection value compactly with sorted keys and
// serde_json's string escapes.
func appendJSON(out []byte, value any) []byte {
	switch v := value.(type) {
	case nil:
		return append(out, "null"...)
	case bool:
		return strconv.AppendBool(out, v)
	case json.Number:
		return append(out, v...)
	case string:
		return appendJSONString(out, v)
	case []any:
		out = append(out, '[')
		for i, item := range v {
			if i > 0 {
				out = append(out, ',')
			}
			out = appendJSON(out, item)
		}
		return append(out, ']')
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		out = append(out, '{')
		for i, key := range keys {
			if i > 0 {
				out = append(out, ',')
			}
			out = appendJSONString(out, key)
			out = append(out, ':')
			out = appendJSON(out, v[key])
		}
		return append(out, '}')
	}
	panic("colabdecoder: unexpected projection value")
}

func appendJSONString(out []byte, text string) []byte {
	out = append(out, '"')
	plain := 0 // the start of the text not yet copied
	for i := 0; i < len(text); i++ {
		r := text[i]
		if r >= 0x20 && r != '"' && r != '\\' {
			continue
		}
		out = append(out, text[plain:i]...)
		plain = i + 1
		switch {
		case r == '"':
			out = append(out, '\\', '"')
		case r == '\\':
			out = append(out, '\\', '\\')
		case r == '\b':
			out = append(out, '\\', 'b')
		case r == '\f':
			out = append(out, '\\', 'f')
		case r == '\n':
			out = append(out, '\\', 'n')
		case r == '\r':
			out = append(out, '\\', 'r')
		case r == '\t':
			out = append(out, '\\', 't')
		default:
			out = append(out, `\u00`...)
			out = append(out, "0123456789abcdef"[r>>4], "0123456789abcdef"[r&15])
		}
	}
	out = append(out, text[plain:]...)
	return append(out, '"')
}

// decodeProjectionJSON reads JSON keeping each number's literal.
func decodeProjectionJSON(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}
