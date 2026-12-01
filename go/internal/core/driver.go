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

func (d DriverName) HasNativeResumeRuntime() bool {
	return slices.Contains(nativeResumeRuntimes[:], d)
}
