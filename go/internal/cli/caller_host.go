package cli

import (
	"context"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// observeCodexCallerHost is the codex identify_caller observation over the
// caller's ancestry (native drivers/codex/caller.rs observe_snapshot with
// direct = false), replaceable in tests.
var observeCodexCallerHost = func(ctx context.Context) (runtime.CodexDigestHostEvidence, error) {
	return (runtime.Observer{Process: process.Runner{}}).ObserveCodexDigestHost(ctx, os.Getpid())
}

// requireIndependentHost is native caller_context.rs
// require_independent_host_for (:79-127) over Registry::identify_caller
// (drivers.rs:279-318). Only codex recognizes a caller in this port. A
// recognized runtime on a shared host, or two recognized runtimes, refuses:
// the inherited host pane must not authorize a sender or a binding. name is
// the operand a fix should start, or "".
func requireIndependentHost(ctx context.Context, name string) *output.Failure {
	return requireIndependentHostWith(ctx, name, observeCodexCallerHost, os.Getenv("CODEX_THREAD_ID") != "")
}

func requireIndependentHostWith(ctx context.Context, name string,
	observe func(context.Context) (runtime.CodexDigestHostEvidence, error), threadSet bool,
) *output.Failure {
	host, err := observe(ctx)
	switch {
	case err != nil && threadSet:
		// codex classify: an ancestry error with CODEX_THREAD_ID set is
		// Failed; without it the driver did not recognize a caller.
		failure := callerIdentityAmbiguous()
		failure.Message += " " + err.Error()
		return failure
	case err != nil, host.PID == 0:
		return nil
	}
	attribution := core.HostAmbiguous
	if host.Kind == runtime.CodexDigestHostIndependent {
		attribution = core.HostIndependent
	}
	if attribution.PermitsHostFallback() {
		return nil
	}
	quoted := ""
	if name != "" {
		quoted = core.CommandWord(name)
	}
	return callerIdentityAmbiguous().WithRuntimeRefusal(codex.CallerRefusal(quoted))
}

func callerIdentityAmbiguous() *output.Failure {
	return &output.Failure{Code: "CALLER_IDENTITY_AMBIGUOUS", Status: 1,
		Message:    "The runtime host does not establish which agent invoked this command.",
		Suggestion: "Use --identity <name> where supported, or select the intended pane explicitly for binding operations. The inherited host pane was not used."}
}
