//go:build (darwin || linux) && nativecompat && !trial

package home

import (
	"io/fs"
	"os"
)

// PlanNativeRootCutover checks the native defaults without granting
// publication authority. An empty former path means no move is needed.
func PlanNativeRootCutover(env Env, cwd, userHome string) (former, current string, source fs.FileInfo, err error) {
	plan, err := classifyNativeRootCutover(env, cwd, userHome, os.Stat, os.Lstat)
	if err != nil || plan == nil {
		return "", "", nil, err
	}
	return plan.former, plan.current, plan.source, nil
}
