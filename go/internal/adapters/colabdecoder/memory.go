package colabdecoder

import (
	"errors"
	"fmt"
	"runtime/debug"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	hardMemoryBytes = 512 * 1024 * 1024
	softMemoryBytes = 384 * 1024 * 1024
)

func limitChildMemory() (bool, error) {
	err := sys.LimitData(hardMemoryBytes)
	if errors.Is(err, sys.ErrDataLimitUnsupported) {
		// The input caps and parent deadline still apply.
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("Colab decoder memory limit failed: %w", err)
	}
	debug.SetMemoryLimit(softMemoryBytes)
	return true, nil
}
