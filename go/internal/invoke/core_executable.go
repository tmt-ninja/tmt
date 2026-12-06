package invoke

import (
	"os"
	"sync/atomic"
)

// declaredCore is native core_executable.rs DECLARED: the tmt that Core's
// companions call back, set once when this process starts as Core.
var declaredCore atomic.Pointer[string]

// DeclareCore is native core_executable::declare_core. Only the CLI entry
// calls it, once, with the callback chosen before any activation; a later
// declaration is ignored, as with native's OnceLock.
func DeclareCore(path string) {
	declaredCore.CompareAndSwap(nil, &path)
}

// CoreExecutable is native core_executable::selected for a Core process:
// the declared Core, else this executable. Native's inherited
// TMT_EXECUTABLE branch serves processes outside Core that embed its
// library; every Go caller of this is the Core binary, so an inherited
// value, which may be untrusted, is never selected.
func CoreExecutable() (string, error) {
	if declared := declaredCore.Load(); declared != nil {
		return *declared, nil
	}
	return os.Executable()
}
