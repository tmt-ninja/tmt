//go:build (darwin || linux) && nativecompat && !trial

package cli

import (
	"os"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const nativeWorkerCutover = true

// Only the activated upgrade protocols discover and silently prepare the native
// default root here. Ordinary commands keep their existing root resolver.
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

var ordinaryRootCutover struct {
	once sync.Once
	err  error
}

// prepareOrdinaryRoot is native ConfigPaths::discover's rename::prepare for
// every ordinary command: once per process and before any state opens, the
// default root is classified, a former default moves only for this managed
// executable, and an unmanaged one refuses with native's text. An explicit
// TMT_HOME skips it. The classifier and mover are the upgrade workers' own.
func prepareOrdinaryRoot(executable, userHome string) *output.Failure {
	ordinaryRootCutover.once.Do(func() {
		if executable == "" {
			executable, ordinaryRootCutover.err = os.Executable()
			if ordinaryRootCutover.err != nil {
				return
			}
		}
		cwd, err := os.Getwd()
		if err == nil {
			_, err = install.PrepareManagedNativeRootCutover(invoke.LookupEnv, cwd, userHome, executable)
		}
		ordinaryRootCutover.err = err
	})
	if ordinaryRootCutover.err != nil {
		return &output.Failure{Code: "INTERNAL_ERROR", Message: ordinaryRootCutover.err.Error(), Status: 1}
	}
	return nil
}
