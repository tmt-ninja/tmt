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

// CombinesQueuedPrompts reports whether one new turn can start with
// several queued prompts. This never folds them into a running turn.
func (d DriverName) CombinesQueuedPrompts() bool { return d == DriverAgy }

// JoinsTypedTexts reports whether texts that TMT typed at one moment can reach
// the agent as one prompt, and whether a missing prompt event is a sign that it
// did not take a text. Measured for Claude Code 2.1.358 only.
func (d DriverName) JoinsTypedTexts() bool { return d == DriverClaude }

// CapturesReplies selects drivers whose verified turn-end hook answers a
// delivered request without giving the model a reply command or receipt.
func (d DriverName) CapturesReplies() bool {
	return d == DriverAgy || d == DriverCodex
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
	{DriverAgy, DriverHueCyan},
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
