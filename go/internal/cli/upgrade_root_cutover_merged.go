//go:build (darwin || linux) && nativecompat && !trial

package cli

import (
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const nativeWorkerCutover = true

// activatedWorkerRoot prepares the native default root for managed discovery.
func (app application) activatedWorkerRoot(managed bool, failureCode string) (home.Root, *output.Failure) {
	if !managed {
		return adapterRoot()
	}
	userHome, err := invoke.UserHomeDir()
	if err != nil {
		return home.Root{}, bindingFailure(failureCode, err.Error(), 1)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return home.Root{}, bindingFailure(failureCode, err.Error(), 1)
	}
	former, current, moved, err := install.PrepareManagedNativeRootCutover(invoke.LookupEnv, cwd, userHome, app.hookFlusherExecutable)
	if err != nil {
		return home.Root{}, bindingFailure(failureCode, err.Error(), 1)
	}
	if moved {
		writeRootMoveNotice(app.cutoverNotice, former, current)
	}
	root, err := home.Resolve(invoke.LookupEnv, userHome)
	if err != nil {
		return home.Root{}, bindingFailure(failureCode, err.Error(), 1)
	}
	return root, nil
}

// rootCutoverPending reports, without moving or creating anything, that the
// default root still waits for its managed move from the former default (or
// cannot be judged). An optional postamble must then stay silent: recording a
// hint would create the destination and make the next discovery refuse it
// (home/native_cutover.go guardNativeCutoverDatabase).
func rootCutoverPending(userHome string) bool {
	cwd, err := os.Getwd()
	if err != nil {
		return true
	}
	former, _, _, err := home.PlanNativeRootCutover(invoke.LookupEnv, cwd, userHome)
	return err != nil || former != ""
}
