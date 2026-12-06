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
	if _, err := install.PrepareManagedNativeRootCutover(invoke.LookupEnv, cwd, userHome, app.hookFlusherExecutable); err != nil {
		return home.Root{}, bindingFailure(failureCode, err.Error(), 1)
	}
	root, err := home.Resolve(invoke.LookupEnv, userHome)
	if err != nil {
		return home.Root{}, bindingFailure(failureCode, err.Error(), 1)
	}
	return root, nil
}
