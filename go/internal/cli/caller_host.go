package cli

import (
	"context"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/pi"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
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

// codexReplyProof runs only on a denied sandbox reply. A thread marker alone
// cannot distinguish a managed process from a nested or unrelated Codex.
func (app application) codexReplyProof(ctx context.Context, root home.Root) func() bool {
	return func() bool {
		candidate, _ := callerSessionCoordinates(invoke.LookupEnv)
		if candidate == nil || candidate.harness != core.DriverCodex {
			return false
		}
		ctx, cancel := context.WithTimeout(ctx, callerSessionBudget)
		defer cancel()
		session := candidate.session.Session
		snapshot, err := storage.ManagedCodexReplySession(ctx, root, session)
		if err != nil || snapshot == nil {
			return false
		}
		binding := snapshot.PriorBinding
		observer := runtime.Observer{Process: process.Runner{}}
		caller := os.Getpid()
		host, err := observer.ObserveCodexDigestHost(ctx, caller)
		if err != nil {
			return false
		}
		switch host.Kind {
		case runtime.CodexDigestHostIndependent:
			chain, err := observer.PinnedCallerAncestry(ctx, caller)
			return err == nil && ctx.Err() == nil && codexReplyAncestry(binding.Session, host.PID, chain)
		case runtime.CodexDigestHostShared:
			scope, ok := channel.ReadCodexHookScope(invoke.LookupEnv)
			if !ok || app.caller.probe == nil {
				return false
			}
			lease, err := channel.FindCodexHookLease(ctx, root, scope, session, false)
			if err != nil || lease == nil || !lease.MatchesReadyServerPID(host.PID) || !lease.MatchesBinding(snapshot.Identity, *binding) {
				return false
			}
			probe, err := app.caller.probe(ctx, ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID})
			if err != nil {
				return false
			}
			proved, err := lease.Prove(ctx, snapshot.Identity, *binding, probe, observer, caller)
			return err == nil && proved && ctx.Err() == nil
		}
		return false
	}
}

func codexReplyAncestry(s core.BindingSessionState, nearest int, chain []runtime.Incarnation) bool {
	if s.Runtime == nil || s.LaunchOwner == nil || uint64(nearest) != s.Runtime.PID {
		return false
	}
	found := false
	for _, p := range chain {
		if p.PID == nearest {
			found = p.Start == s.Runtime.StartIdentity
		}
		if uint64(p.PID) == s.LaunchOwner.PID {
			return found && p.Start == s.LaunchOwner.StartIdentity
		}
	}
	return false
}
