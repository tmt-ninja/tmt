package core

import (
	"encoding/json"
	"math"
	"testing"
)

// TestSerdeF64MatchesNativeSerdeJSON pins native serde_json 1.0.151's f64
// text. Rows come from zmij 1.0.23 (the formatter serde_json 1.0.151's
// write_f64 calls): tests/test.rs (1.0, 0.0, -0.0, 43210.0,
// -5942736479622170.0, 3.439070283483335e+35, 2.9802322387695312e-8,
// 6.62607015e-34) and lib.rs write's FIXED_DEC_EXP -5..=15 and
// ExpStringTable for the rest; NaN and infinities are null per serde_json
// ser.rs serialize_f64.
func TestSerdeF64MatchesNativeSerdeJSON(t *testing.T) {
	for _, row := range []struct {
		value float64
		want  string
	}{
		{3, "3.0"}, {12.5, "12.5"}, {-2, "-2.0"}, {1, "1.0"}, {0, "0.0"}, {math.Copysign(0, -1), "-0.0"},
		{43210, "43210.0"}, {-5942736479622170, "-5942736479622170.0"},
		{0.00001, "0.00001"}, {0.000012, "0.000012"}, {1e-6, "1e-6"}, {1e-7, "1e-7"},
		{2.9802322387695312e-8, "2.9802322387695312e-8"}, {6.62607015e-34, "6.62607015e-34"},
		{1e15, "1000000000000000.0"}, {1e16, "1e+16"}, {123456789012345680, "1.2345678901234568e+17"},
		{3.439070283483335e+35, "3.439070283483335e+35"}, {544431068535091.6, "544431068535091.6"},
		{math.NaN(), "null"}, {math.Inf(1), "null"}, {math.Inf(-1), "null"},
	} {
		if got := serdeF64(row.value); got != row.want {
			t.Errorf("serdeF64(%v) = %s, want %s", row.value, got, row.want)
		}
	}
	body, err := json.Marshal(UsageRateWindow{WindowMinutes: 300, UsedPercent: 12, ResetsAtMs: 9})
	if err != nil || string(body) != `{"windowMinutes":300,"usedPercent":12.0,"resetsAtMs":9}` {
		t.Fatalf("window = %s, %v", body, err)
	}
}
