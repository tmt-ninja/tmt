package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

func init() {
	if !flavor.NativeCompatible {
		return
	}
	command := grammar.child("__native-install")
	command.summary = "Internal offline native installation"
	command.options = []string{"handoff-version", "probe"}
	options = append(options,
		optionSpec{name: "handoff-version", value: true, help: "Installer handoff protocol"},
		optionSpec{name: "probe", help: "Report handoff capability without installing"},
	)
}

type nativeHandoffResult struct {
	Protocol     int                                `json:"protocol"`
	Installation *install.NativeHandoffInstallation `json:"installation"`
	Error        *string                            `json:"error"`
}

func (app application) runNativeHandoff(ctx context.Context, inv invocation, stdout, stderr io.Writer) int {
	if flavor.Trial {
		return publish(stdout, stderr, bindingFailure("NATIVE_INSTALL_TRIAL_REFUSED", install.ErrTrialInstallation.Error(), 1), inv.json)
	}
	if inv.options["handoff-version"] != strconv.Itoa(install.NativeHandoffVersion) {
		return publish(stdout, stderr, bindingFailure("USAGE_ERROR", "Unsupported native installer handoff.", 1), inv.json)
	}
	if !inv.json {
		return publish(stdout, stderr, bindingFailure("NATIVE_INSTALL_FAILED", "Installer handoff requires --json.", 1), false)
	}
	if inv.has("probe") {
		return writeNativeHandoffJSON(stdout, stderr, map[string]int{"protocol": install.NativeHandoffVersion}, 0)
	}
	if app.stdin == nil {
		return publish(stdout, stderr, bindingFailure("NATIVE_INSTALL_FAILED", "Could not read installer handoff input.", 1), true)
	}
	input, err := process.ReadInputStdin(app.stdin, install.NativeHandoffLimit)
	if err != nil {
		return publish(stdout, stderr, bindingFailure("NATIVE_INSTALL_FAILED", err.Error(), 1), true)
	}
	if len(input) > install.NativeHandoffLimit {
		return publish(stdout, stderr, bindingFailure("NATIVE_INSTALL_FAILED", "Installer handoff exceeds its bound.", 1), true)
	}
	ctx, stop := interrupt.NotifyTermination(ctx)
	defer stop()
	installation, err := install.InstallNativeHandoff(ctx, input)
	status := 0
	result := nativeHandoffResult{Protocol: install.NativeHandoffVersion, Installation: installation}
	if err != nil {
		message := err.Error()
		result.Error = &message
		status = 1
	}
	return writeNativeHandoffJSON(stdout, stderr, result, status)
}

func writeNativeHandoffJSON(stdout, stderr io.Writer, value any, status int) int {
	encoder := json.NewEncoder(stdout)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		_, _ = fmt.Fprintln(stderr, "error: Could not write installer handoff report.")
		return 1
	}
	return status
}
