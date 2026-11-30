package cli

import (
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// switchRequest is the part of a handoff launch (resume --driver, or
// resume --new) that native run_command/switch_driver.rs repeats in its
// remedies. A nil model or effort was not given.
type switchRequest struct {
	name          string
	retry         bool
	model, effort *string
	channel       channelMode
}

// switchRerun is native switch_driver::rerun: the same handoff launch once
// more, a switch to driver, else --new.
func switchRerun(request switchRequest, driver *string) string {
	selection := "--new"
	if driver != nil {
		selection = "--driver " + core.CommandWord(*driver)
	}
	var options string
	if request.retry {
		options += " --retry"
	}
	for _, option := range []struct {
		flag  string
		value *string
	}{{"--model", request.model}, {"--effort", request.effort}} {
		if option.value != nil {
			options += " " + option.flag + " " + core.CommandWord(*option.value)
		}
	}
	switch request.channel {
	case channelDisabled:
		options += " --no-channel"
	case channelRequired:
		options += " --channel"
	}
	return flavor.Binary + " resume " + selection + options + " -- " + core.CommandWord(request.name)
}

// switchRetry is native switch_driver::retry.
func switchRetry(request switchRequest, driver string) string {
	return switchRerun(request, &driver)
}

// switchChannelRetry is native switch_driver::channel_retry: driver is the
// switch target; nil is a fresh start (--new).
func switchChannelRetry(request switchRequest, driver *string) string {
	request.channel = channelDisabled
	return "Retry without the channel: " + switchRerun(request, driver)
}

// switchChannelRefusal is native switch_driver::channel_refusal: a handoff
// launch cannot carry its initial input through a message channel.
func switchChannelRefusal(request switchRequest, driver *string) *output.Failure {
	return &output.Failure{Code: "CHANNEL_UNSUPPORTED",
		Message:    "This driver's message-channel launch cannot accept initial handoff input. No agent was stopped or launched.",
		Status:     1,
		Suggestion: switchChannelRetry(request, driver)}
}

// switchStaleSuggestion is native resume.rs select_command's remedy for a
// stale record of the driver being switched to: retry that record once more.
func switchStaleSuggestion(request switchRequest, driver string) string {
	request.retry = true
	return "To try the selected driver's session once more, run: " + switchRetry(request, driver)
}

// initialHandoffMessage is native lifecycle initial_message: the built-in
// Claude, Codex, Pi and Agy drivers take the handoff text as one argument
// after "--" (drivers/claude.rs:460, codex.rs:648, pi.rs:636, agy.rs:636);
// any other driver keeps the default (runtime/lifecycle.rs:260) and refuses.
func initialHandoffMessage(driver core.DriverName, args []string, message string) ([]string, bool) {
	switch driver {
	case core.DriverClaude, core.DriverCodex, "pi", "agy":
		return append(append([]string{}, args...), "--", message), true
	}
	return args, false
}
