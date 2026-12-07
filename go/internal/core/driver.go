package core

import "slices"

// DriverName is a provider admitted by the Phase 1 launch adapters.
type DriverName string

const (
	DriverClaude DriverName = "claude"
	DriverCodex  DriverName = "codex"
	DriverGemini DriverName = "gemini"
	DriverAgy    DriverName = "agy"
)

func (d DriverName) Valid() bool {
	switch d {
	case DriverClaude, DriverCodex, DriverGemini:
		return true
	default:
		return false
	}
}

// nativeResumeRuntimes follows RuntimeRegistry::first_party in
// rust/crates/tmt-adapters/src/runtime.rs, which registers built-in modules
// with a runtime. Go launch admission has its own supported-driver set.
var nativeResumeRuntimes = [...]DriverName{DriverClaude, DriverCodex, "agy", "pi"}

// CapturesReplies is native driver/descriptor.rs captures_replies (#7126):
// a request typed to this driver carries no reply command, and the final of
// the turn its text starts is the reply. Only agy declares it.
func (d DriverName) CapturesReplies() bool {
	return d == DriverAgy
}

func (d DriverName) HasNativeResumeRuntime() bool {
	return slices.Contains(nativeResumeRuntimes[:], d)
}

// DriverHue is native driver/descriptor.rs Hue: the display hue a built-in
// driver declares. What a hue looks like belongs to the presentation layer.
type DriverHue string

const (
	DriverHueNeutral DriverHue = "neutral"
	DriverHueMagenta DriverHue = "magenta"
	DriverHueCyan    DriverHue = "cyan"
	DriverHueAmber   DriverHue = "amber"
	DriverHueGreen   DriverHue = "green"
)

// driverHues is the hue of every built-in driver, in native descriptor.rs ALL
// order (:105-192). Core has no descriptor table yet; this is its hue column.
var driverHues = [...]struct {
	name DriverName
	hue  DriverHue
}{
	{DriverClaude, DriverHueAmber},
	{DriverCodex, DriverHueGreen},
	{DriverGemini, DriverHueNeutral},
	{DriverAgy, DriverHueNeutral},
	{"pi", DriverHueNeutral},
	{"opencode", DriverHueNeutral},
	{"muse", DriverHueNeutral},
	{"cursor-agent", DriverHueNeutral},
}

// BuiltinDriverNames lists the built-in drivers that declare a hue, in native
// descriptor.rs ALL order.
func BuiltinDriverNames() []string {
	names := make([]string, len(driverHues))
	for i, driver := range driverHues {
		names[i] = string(driver.name)
	}
	return names
}

// BuiltinDriverHue is native descriptor.rs named(name).hue: the declared hue
// of the built-in driver with this name, ignoring ASCII case. A name that is
// not a built-in driver has none.
func BuiltinDriverHue(name string) (DriverHue, bool) {
	for _, driver := range driverHues {
		if asciiEqualFold(string(driver.name), name) {
			return driver.hue, true
		}
	}
	return "", false
}

func asciiEqualFold(left, right string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range len(left) {
		a, b := left[i], right[i]
		if 'A' <= a && a <= 'Z' {
			a += 'a' - 'A'
		}
		if 'A' <= b && b <= 'Z' {
			b += 'a' - 'A'
		}
		if a != b {
			return false
		}
	}
	return true
}
