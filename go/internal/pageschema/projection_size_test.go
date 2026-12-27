package colabschema

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"math/rand/v2"
	"testing"
)

// canonicalProjectionValue is the value the count stands for, with every
// number as the integer a browser reads.
func canonicalProjectionValue(value any) (any, bool) {
	switch value := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(value))
		for key, field := range value {
			normalized, ok := canonicalProjectionValue(field)
			if !ok {
				return nil, false
			}
			result[key] = normalized
		}
		return result, true
	case []any:
		result := make([]any, len(value))
		for index, item := range value {
			normalized, ok := canonicalProjectionValue(item)
			if !ok {
				return nil, false
			}
			result[index] = normalized
		}
		return result, true
	case nil, string, bool:
		return value, true
	default:
		return browserInteger(value)
	}
}

func randomProjection(rng *rand.Rand, depth int) any {
	texts := []string{"", "plain", "quote\"back\\slash", "\b\f\n\r\t", "\x00\x1f\x7f", "<&>\u2028", "中文 😀", "bad\xff", "cut\xe4\xb8"}
	switch n := rng.IntN(12); {
	case n < 3 && depth > 0:
		out := map[string]any{}
		for range rng.IntN(4) {
			// Damaged text is rare enough that most values stay canonical.
			out[texts[rng.IntN(7)]] = randomProjection(rng, depth-1)
		}
		return out
	case n < 5 && depth > 0:
		out := make([]any, rng.IntN(4))
		for i := range out {
			out[i] = randomProjection(rng, depth-1)
		}
		return out
	case n < 8:
		if rng.IntN(20) == 0 {
			return texts[7+rng.IntN(2)]
		}
		return texts[rng.IntN(7)]
	case n == 8:
		return []any{nil, true, false}[rng.IntN(3)]
	default:
		if rng.IntN(20) == 0 {
			return []any{json.Number("1.5"), json.Number("-1"), json.Number("1e400"), 2.5}[rng.IntN(4)]
		}
		return []any{json.Number("0"), json.Number("10"), json.Number("9007199254740991"), json.Number("1e3"), 7.0, int64(12), uint64(99)}[rng.IntN(7)]
	}
}

func TestProjectionSizeIsItsEncodedLength(t *testing.T) {
	rng := rand.New(rand.NewPCG(8101, 2))
	fits, refused := 0, 0
	for range 20_000 {
		value := randomProjection(rng, 4)
		size := -1
		if normalized, ok := canonicalProjectionValue(value); ok {
			if encoded, err := jsonv2.Marshal(normalized); err == nil {
				size = len(encoded)
			}
		}
		if size < 0 {
			refused++
			if projectionWithinBytes(value, 1<<20) {
				t.Fatalf("admitted %#v", value)
			}
			continue
		}
		fits++
		if !projectionWithinBytes(value, size) || projectionWithinBytes(value, size-1) {
			t.Fatalf("%#v is %d bytes", value, size)
		}
	}
	if fits < 1000 || refused < 100 {
		t.Fatalf("%d canonical and %d refused values", fits, refused)
	}
}
