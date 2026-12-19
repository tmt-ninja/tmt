package invoke

import (
	"os"
	"sync"
	"sync/atomic"
)

// declaredCore is native core_executable.rs DECLARED: the tmt that Core's
// companions call back, set once when this process starts as Core.
var declaredCore atomic.Pointer[func() string]

// DeclareCore is native core_executable::declare_core. Only the CLI entry
// calls it. The first declaration wins. Resolve it once on demand so commands
// without companions need not inspect the installed release.
func DeclareCore(resolve func() string) {
	once := sync.OnceValue(resolve)
	declaredCore.CompareAndSwap(nil, &once)
}

// PinCore selects the callback before changing the active release or
// starting a session that can outlive it. Undeclared callers have no
// managed callback to pin.
func PinCore() {
	if declared := declaredCore.Load(); declared != nil {
		(*declared)()
	}
}

// CoreExecutable is native core_executable::selected for a Core process:
// the declared Core, else this executable. Native's inherited
// TMT_EXECUTABLE branch serves processes outside Core that embed its
// library; every Go caller of this is the Core binary, so an inherited
// value, which may be untrusted, is never selected.
func CoreExecutable() (string, error) {
	if declared := declaredCore.Load(); declared != nil {
		return (*declared)(), nil
	}
	return os.Executable()
}
