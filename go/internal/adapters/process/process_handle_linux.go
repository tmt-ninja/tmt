package process

import "github.com/tmt-ninja/tmt/go/internal/sys"

// PinnedProcess names an exact process incarnation without PID reuse.
type PinnedProcess = sys.PinnedProcess

func PinProcess(pid int) (*PinnedProcess, error) {
	return sys.PinProcess(pid)
}

func ProcessOwner(pid int) (uint32, error) {
	return sys.ProcessOwner(pid)
}
