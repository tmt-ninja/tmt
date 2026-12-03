//go:build (!darwin && !linux) || !nativecompat || trial

package cli

import (
	"context"
	"io"
)

func runNativeOfflineInstall(_ context.Context, inv invocation, stdout, stderr io.Writer) int {
	return publish(stdout, stderr, bindingFailure("NOT_PORTED",
		"Command '__native-install' without --handoff-version is not yet ported.", 2), inv.json)
}
