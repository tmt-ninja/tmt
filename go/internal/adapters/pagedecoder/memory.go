package colabdecoder

import (
	"errors"
	"fmt"
	"runtime/debug"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	// hardMemoryBytes is the native child's budget, as Linux RLIMIT_DATA:
	// committed private writable memory, not the Go runtime's reservations.
	hardMemoryBytes = 512 * 1024 * 1024
	// softMemoryBytes makes the collector work before the hard limit ends
	// the child.
	softMemoryBytes = 384 * 1024 * 1024
)

// limitChildMemory installs the whole-process memory boundary of the child
// and reports whether it is enforced. Where it is unavailable (macOS, or a
// race-instrumented build) the input caps and the owner's deadline bound
// the child, as they bound the native child there.
func limitChildMemory() (bool, error) {
	if raceBuild {
		return false, nil
	}
	err := sys.LimitData(hardMemoryBytes)
	if errors.Is(err, sys.ErrDataLimitUnsupported) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("Colab decoder memory limit failed: %w", err)
	}
	debug.SetMemoryLimit(softMemoryBytes)
	return true, nil
}

// memoryEnforcedHere reports whether this build's children run under the limit.
func memoryEnforcedHere() bool {
	return !raceBuild && sys.DataLimitSupported
}

// MemoryLimit reports the decoder budget available to this binary.
func MemoryLimit() string {
	if memoryEnforcedHere() {
		return memoryEnforced
	}
	return memoryUnavailable
}
