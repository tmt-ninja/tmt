//go:build (!darwin && !linux) || !nativecompat || trial

package cli

import (
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const nativeWorkerCutover = false

func (application) activatedWorkerRoot(bool, string) (home.Root, *output.Failure) {
	return adapterRoot()
}

// rootCutoverPending: this build has no managed root move.
func rootCutoverPending(string) bool { return false }
