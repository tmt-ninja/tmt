package cli

import (
	"context"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/pi"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// identifyCaller is native Registry::builtin().identify_caller over this
// process's ancestry, replaceable in tests.
var identifyCaller = func(ctx context.Context) (runtime.RecognizedCaller, bool, error) {
	return (runtime.Observer{Process: process.Runner{}}).IdentifyCaller(ctx, os.Getpid(), callerMarkers(invoke.LookupEnv))
}

// callerMarkers are the session variables native classifiers read: codex
// CODEX_THREAD_ID when set, and pi has_marker.
func callerMarkers(lookup func(string) (string, bool)) runtime.CallerMarkers {
	_, thread := lookup("CODEX_THREAD_ID")
	session, _ := lookup("PI_SESSION_ID")
	agent, _ := lookup("PI_CODING_AGENT")
	ai, _ := lookup("AI_AGENT")
	return runtime.CallerMarkers{CodexThread: thread, PiMarker: session != "" || agent != "" || ai == "pi"}
}

// requireIndependentHost is native caller_context.rs
// require_independent_host_for (:79-127): a recognized runtime on a shared
// host, two recognized runtimes, or a failed observation refuses, so the
// inherited host pane never authorizes a sender or a binding. name is the
// operand a fix should start, or "".
func requireIndependentHost(ctx context.Context, name string) *output.Failure {
	caller, recognized, err := identifyCaller(ctx)
	return independentHostFailure(caller, recognized, err, name)
}

func independentHostFailure(caller runtime.RecognizedCaller, recognized bool, err error, name string) *output.Failure {
	switch {
	case err != nil:
		failure := callerIdentityAmbiguous()
		failure.Message += " " + err.Error()
		return failure
	case !recognized:
		return nil
	case caller.Conflict:
		return callerIdentityAmbiguous()
	case caller.Host.PermitsHostFallback():
		return nil
	}
	quoted := ""
	if name != "" {
		quoted = core.CommandWord(name)
	}
	failure := callerIdentityAmbiguous()
	// Native Registry::caller_refusal: the recognized driver owns its
	// explanation; cursor-agent has none.
	switch caller.Driver {
	case core.DriverCodex:
		return failure.WithRuntimeRefusal(codex.CallerRefusal(quoted))
	case "pi":
		return failure.WithRuntimeRefusal(pi.CallerRefusal(quoted))
	}
	return failure
}

func callerIdentityAmbiguous() *output.Failure {
	return &output.Failure{Code: "CALLER_IDENTITY_AMBIGUOUS", Status: 1,
		Message:    "The runtime host does not establish which agent invoked this command.",
		Suggestion: "Use --identity <name> where supported, or select the intended pane explicitly for binding operations. The inherited host pane was not used."}
}
