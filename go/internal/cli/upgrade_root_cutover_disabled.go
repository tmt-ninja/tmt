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

// prepareOrdinaryRoot is a no-op outside the merged build: the isolated
// flavor never reads or moves the native default roots.
func prepareOrdinaryRoot(string, string) *output.Failure { return nil }
