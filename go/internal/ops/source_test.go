package ops

import (
	"math/big"
	"strconv"
	"testing"
)

// Ports of source.rs tests.
func TestModelFamiliesAndValueFormatsMatchNative(t *testing.T) {
	for name, want := range map[string]string{"claude-opus-4-7": "opus", "claude-sonnet-4-5": "sonnet", "claude-haiku-4": "haiku", "CLAUDE-FABLE-5": "fable", "gpt-6.1-sol": "sol", "gpt-6-astra": "astra", "gpt-5.6-luna": "luna", "opus": "opus", "solar-model": "solar-model", "unknown-long-model": "unknown-long-model", "": ""} {
		if got := modelName(name); got != want {
			t.Errorf("%q = %q", name, got)
		}
	}
	for _, c := range []struct {
		value string
		want  string
	}{{"0", "0"}, {"999", "999"}, {"1000", "1.0k"}, {"18200", "18.2k"}, {"99949", "99.9k"}, {"99950", "100k"}, {"100000", "100k"}, {"340000", "340k"}, {"999499", "999k"}, {"999500", "1.0M"}, {"1400000", "1.4M"}, {"120000000", "120M"}, {"999500000", "1.0B"}, {maxU128.String(), "340282366920938463463374607432B"}} {
		value, _ := new(big.Int).SetString(c.value, 10)
		if got := formatTokens(value); got != c.want {
			t.Errorf("%s = %s", c.value, got)
		}
		if value.BitLen() <= 53 {
			if got, _ := renderValue(Number(c.value), FormatTokens, 0); got != c.want {
				t.Errorf("render %s = %s", c.value, got)
			}
		}
	}
	if got, _ := renderValue(Number("-1"), FormatTokens, 0); got != "0" {
		t.Error(got)
	}
	at := func(value any, format Format) string { got, _ := renderValue(value, format, 10_000_000); return got }
	num := func(n int) Number { return Number(strconv.Itoa(n)) }
	for _, c := range []struct {
		value  any
		format Format
		want   string
	}{{num(950), FormatTokens, "950"}, {num(487_123), FormatTokens, "487k"}, {num(999_499), FormatTokens, "999k"}, {num(999_500), FormatTokens, "1.0M"}, {num(1_234_567), FormatTokens, "1.2M"}, {"487123", FormatTokens, "487k"}, {num(10_000_000 - 42_000), FormatAge, "42s"}, {num(10_000_000 - 300_000), FormatAge, "5m"}, {num(10_000_000 - 3*3_600_000), FormatAge, "3h"}, {num(0), FormatAge, "2h"}, {num(20_000_000), FormatAge, "0s"}, {num(12_345), FormatCount, "12,345"}, {num(1_000_000), FormatCount, "1,000,000"}, {num(-4_321), FormatCount, "-4,321"}, {num(12), FormatCount, "12"}, {"n/a", FormatTokens, "n/a"}, {num(1234), FormatText, "1234"}} {
		if got := at(c.value, c.format); got != c.want {
			t.Errorf("%v %s = %q", c.value, c.format, got)
		}
	}
}
