//go:build (darwin || linux) && (!nativecompat || trial)

package install

import "testing"

// The offline entry points exist only in the nativecompat build.
func gateInstallCheck(*testing.T, string, string, string, error) {}
