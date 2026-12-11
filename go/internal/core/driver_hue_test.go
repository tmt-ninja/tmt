package core

import "testing"

// Native core/src/driver/descriptor.rs:105-192: every built-in driver and its
// declared hue, in ALL order. A driver added on either side without its hue
// fails this row.
func TestBuiltinDriverHuesMatchNativeDescriptors(t *testing.T) {
	native := []struct {
		name string
		hue  DriverHue
	}{
		{"claude", DriverHueAmber},
		{"codex", DriverHueGreen},
		{"gemini", DriverHueNeutral},
		{"agy", DriverHueNeutral},
		{"pi", DriverHueNeutral},
		{"opencode", DriverHueNeutral},
		{"muse", DriverHueNeutral},
		{"cursor-agent", DriverHueNeutral},
	}
	if len(driverHues) != len(native) {
		t.Fatalf("%d built-in drivers declare a hue, native has %d", len(driverHues), len(native))
	}
	for i, want := range native {
		if got := driverHues[i]; string(got.name) != want.name || got.hue != want.hue {
			t.Errorf("driver %d = %s %s, want %s %s", i, got.name, got.hue, want.name, want.hue)
		}
		if hue, ok := BuiltinDriverHue(want.name); !ok || hue != want.hue {
			t.Errorf("BuiltinDriverHue(%q) = %q, %t, want %q", want.name, hue, ok, want.hue)
		}
	}
	// named() ignores ASCII case only.
	if hue, ok := BuiltinDriverHue("ClAuDe"); !ok || hue != DriverHueAmber {
		t.Errorf("mixed-case claude = %q, %t", hue, ok)
	}
	for _, unknown := range []string{"", "fixture-agent", "claude ", "ｃlaude", "codexx"} {
		if hue, ok := BuiltinDriverHue(unknown); ok {
			t.Errorf("BuiltinDriverHue(%q) = %q, want none", unknown, hue)
		}
	}
}
