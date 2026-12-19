package proof

import (
	"math/rand"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

func text(s string) map[string]any { return map[string]any{"s": s, "marks": []any{}} }

func applyDelta(t testing.TB, s string, d Delta) string {
	t.Helper()
	h, err := d.hunks(len([]rune(s)))
	if err != nil {
		t.Fatal(err, d, s)
	}
	return colabschema.SpliceText(text(s), h)["s"].(string)
}

func randomDelta(r *rand.Rand, length int, letter rune) Delta {
	var d Delta
	for at := 0; ; {
		keep := min(r.Intn(5), length-at)
		d = d.add(Step{Keep: keep})
		at += keep
		if r.Intn(2) == 0 {
			d = d.add(Step{Insert: string([]rune{letter, letter + 1}[:1+r.Intn(2)])})
		} else if at < length {
			n := min(1+r.Intn(3), length-at)
			d = d.add(Step{Delete: n})
			at += n
		}
		if at >= length || r.Intn(4) == 0 {
			return d
		}
	}
}

// Two changes of one text give the same text in either order.
func TestTwoChangesMeet(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for range 200_000 {
		base := make([]rune, r.Intn(12))
		for i := range base {
			base[i] = rune('0' + i%10)
		}
		a, b := randomDelta(r, len(base), 'a'), randomDelta(r, len(base), 'x')
		left := r.Intn(2) == 0
		one := applyDelta(t, applyDelta(t, string(base), a), b.Over(a, !left))
		two := applyDelta(t, applyDelta(t, string(base), b), a.Over(b, left))
		if one != two {
			t.Fatalf("%q a=%v b=%v left=%v: %q %q", string(base), a, b, left, one, two)
		}
	}
}
