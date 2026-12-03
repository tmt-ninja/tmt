//go:build (darwin || linux) && nativecompat && !trial

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

func runNativeOfflineInstall(ctx context.Context, inv invocation, stdout, stderr io.Writer) int {
	if product := inv.options["product"]; product != "" && product != "cli" {
		return publish(stdout, stderr, bindingFailure("NOT_PORTED", "Offline installation for product '"+product+"' is not yet ported.", 2), inv.json)
	}
	raw := inv.options["channel"]
	channel := release.NativeChannel(strings.ToLower(raw))
	if channel != release.NativeStable && channel != release.NativeAlpha {
		if validUpgradePR(raw) {
			return publish(stdout, stderr, bindingFailure("NATIVE_INSTALL_FAILED",
				"PR channel policy requires matching PR, head and run evidence.", 1), inv.json)
		}
		return publish(stdout, stderr, bindingFailure("USAGE_ERROR",
			fmt.Sprintf("error: invalid value '%s' for '--channel <channel>': Select stable, alpha or pr<N> with a positive bounded PR number.\n", raw), 1), inv.json)
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		return publish(stdout, stderr, bindingFailure("NATIVE_INSTALL_UNSUPPORTED",
			"No native artifact is supported for this platform.", 1), inv.json)
	}
	ctx, stop := interrupt.NotifyTermination(ctx)
	defer stop()
	report, err := install.InstallOfflineCLI(ctx, inv.options["archive"], inv.options["manifest"],
		inv.options["prefix"], target, channel, inv.has("pin"), inv.has("unpin"))
	if err != nil {
		message, status := err.Error(), 1
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			message, status = "Native installation interrupted before activation.", 130
		}
		return publish(stdout, stderr, bindingFailure("NATIVE_INSTALL_FAILED", message, status), inv.json)
	}
	if inv.json {
		encoder := json.NewEncoder(stdout)
		encoder.SetEscapeHTML(false)
		err = encoder.Encode(report)
	} else {
		// Native's human report keeps the requested spelling of the prefix.
		what := fmt.Sprintf("tmt %s at %s/bin/tmt", report.Version, strings.TrimRight(inv.options["prefix"], "/"))
		if report.Changed {
			err = success(stdout, "Installed "+what)
		} else {
			_, err = fmt.Fprintln(stdout, "Current "+what)
		}
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "error: Could not write installer report.")
		return 1
	}
	return 0
}
