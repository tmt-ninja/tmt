package invoke

import (
	"os"
	"path/filepath"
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

// CoreExecutable is native core_executable::selected: the declared Core,
// else an absolute inherited TMT_EXECUTABLE, else this executable.
func CoreExecutable() (string, error) {
	if declared := declaredCore.Load(); declared != nil {
		return *declared, nil
	}
	if inherited := os.Getenv("TMT_EXECUTABLE"); filepath.IsAbs(inherited) {
		return inherited, nil
	}
	return os.Executable()
}
