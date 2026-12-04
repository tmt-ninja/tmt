//go:build (!darwin && !linux) || !nativecompat || trial

package cli

import (
	"context"
	"io"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
)

func runNativeOfflineInstall(_ context.Context, inv invocation, stdout, stderr io.Writer) int {
	return publish(stdout, stderr, bindingFailure("NOT_PORTED",
		"Command '__native-install' without --handoff-version is not yet ported.", 2), inv.json)
}

var legacyNativeHandoffInstaller func(context.Context, []byte) (*install.NativeHandoffInstallation, error)

var prNativeHandoffInstaller func(context.Context, []byte, uint32) (*install.NativeHandoffInstallation, error)
