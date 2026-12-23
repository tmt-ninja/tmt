package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Simulation verifies the same live endpoint without touching or detaching
// a binding as normal implicit caller reconciliation would.
func previewRuleActor(ctx context.Context, store ports.Store, claim callerClaim, probe core.EndpointProbe) core.IdentityID {
	var identity *core.Identity
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		identity, err = verifiedCaller(tx, claim, probe)
		return err
	})
	if err != nil || identity == nil {
		return ""
	}
	return identity.ID
}

func (app application) runAPI(args []string, stdout, stderr io.Writer) int {
	var session, help, jsonOutput bool
	for _, arg := range args {
		switch arg {
		case "--session":
			if !session {
				session = true
				continue
			}
		case "--help", "-h":
			help = true
			continue
		case "--json":
			if !jsonOutput {
				jsonOutput = true
				continue
			}
		}
		return publish(stdout, stderr, &output.Failure{
			Code: "USAGE_ERROR", Message: fmt.Sprintf("Unexpected argument '%s' for 'api'.", arg), Status: 1,
		}, slices.Contains(args, "--json"))
	}
	if help {
		if err := renderHelp(stdout, []string{"api"}); err != nil {
			fmt.Fprintf(stderr, "error: %s\n", err)
			return 1
		}
		return 0
	}
	// Native api_command.rs:59-89 discovers the root for each request that
	// needs paths until one succeeds; a failure, the plain resolution's
	// included, is that request's API_UNAVAILABLE.
	discover := func() (home.Root, bool) {
		root, failure := adapterRoot()
		if failure != nil {
			return home.Root{}, false
		}
		discovered, refused := app.callbackRoot(root)
		return discovered, refused == nil
	}
	// Native main.rs:173 register_approved discovers (and so moves a
	// managed former root) before the api session serves anything, and
	// registers approved hosts once: none when that discovery fails
	// (host/external.rs:24-41). Request retries only resolve the root.
	if started, ok := discover(); app.processEntry {
		var targets core.HostTargets
		if ok {
			targets = host.ReadExternalApprovals(started).Targets()
		}
		core.RegisterExternalHosts(targets)
	}
	server := api.Server{Discover: func() (api.Server, bool) {
		discovered, ok := discover()
		if !ok {
			return api.Server{}, false
		}
		return api.Server{
			RuleActor: func(ctx context.Context, store *storage.Storage, preview bool) storage.RuleActor {
				return app.ruleActor(ctx, discovered, store, preview)
			},
			IsPerson: app.caller.isPerson,
			Board:    app.boardReads(discovered), Service: app.serviceActions(discovered),
			JobActor: func(ctx context.Context, store *storage.Storage, explicit *string) (*core.JobActor, *core.RequestFailure) {
				return app.jobActor(ctx, discovered, store, explicit)
			},
			Root: discovered, ExecuteJob: app.jobAPIExecution(discovered),
			ResolveEvaluators: func(store *storage.Storage) orchestration.EvaluatorResolver { return jobEvaluators(store) },
			CaptureWorkspace:  app.workspaceCapture(discovered),
			ResolveUserName:   configuredUserNameResolver(discovered),
			DispatchDelivery:  app.apiDispatchDelivery(discovered),
			SendNow:           app.apiSendNow(discovered),
			IdentityAction:    app.apiIdentityAction(discovered),
		}, true
	}}
	if app.stdin == nil {
		fmt.Fprintln(stderr, "error: api requires stdin")
		return 1
	}
	var status int
	var err error
	if session {
		file, ok := stdout.(*os.File)
		if !ok {
			fmt.Fprintln(stderr, "error: api --session requires redirected stdout")
			return 1
		}
		invoke.PinCore()
		status, err = server.ServeSession(app.stdin, file)
	} else {
		status, err = server.ServeOnce(app.stdin, stdout)
	}
	if err != nil {
		// Native main.rs:98-112 words every io::Error the api command
		// returns this way, a failed read of stdin included. The cause
		// after the colon is Go's error text, not native's.
		fmt.Fprintf(stderr, "error: Could not write CLI output: %s\n", err)
		return 1
	}
	return status
}

func adapterRoot() (home.Root, *output.Failure) {
	userHome, err := processHome()
	if err != nil {
		return home.Root{}, &output.Failure{Code: "HOME_UNKNOWN", Message: err.Error(), Status: 1}
	}
	root, err := home.Resolve(invoke.LookupEnv, userHome)
	if err != nil {
		return home.Root{}, &output.Failure{Code: "NATIVE_ROOT_REFUSED", Message: err.Error(), Status: 2}
	}
	return root, nil
}

// Only the local API installs this verifier. A missing or stale binding alone
// is never evidence of a human. A bound pane retains its own seat authority.
func (app application) ruleActor(ctx context.Context, root home.Root, store *storage.Storage, preview bool) storage.RuleActor {
	claim, probe, failure := app.caller.observe(ctx)
	endpoint := core.EndpointKey{Host: probe.Server.Host, ServerID: probe.Server.ID, PaneID: claim.pane.PaneID}
	if failure == nil {
		id := previewRuleActor(ctx, store, claim, probe)
		if id != "" {
			if !preview {
				app.store = store
				if actual, bad := app.terminalSender(ctx, root); bad != nil || actual != id {
					return storage.RuleActor{}
				}
			}
			return storage.RuleActor{ID: id, Endpoint: &endpoint}
		}
	}
	kind, chain := app.caller.callerEvidence(ctx, os.Getpid(), time.Second)
	if kind != callerHuman || !localRuleCaller(chain, failure, claim, probe) {
		return storage.RuleActor{}
	}
	setting, err := configuredUserNameResolver(root)()
	if err != nil {
		return storage.RuleActor{}
	}
	person, err := api.ReadConfiguredPerson(ctx, store, setting)
	if err != nil || person == nil {
		return storage.RuleActor{}
	}
	actor := storage.RuleActor{ID: person.ID, LocalHuman: true}
	if failure == nil {
		actor.Endpoint = &endpoint
	}
	return actor
}

func localRuleCaller(chain []string, failure *output.Failure, claim callerClaim, probe core.EndpointProbe) bool {
	for _, cmd := range chain {
		if strings.HasPrefix(cmd, "tmt-remote") || cmd == "sshd" || cmd == "sshd-session" || failure != nil && strings.HasPrefix(cmd, "tmux") {
			return false
		}
	}
	if failure != nil {
		return failure.Code == "IDENTITY_REQUIRED"
	}
	if !claim.matchesProbe(probe) || probe.Server.ID == "" {
		return false
	}
	for _, p := range probe.Panes {
		if p.ID == claim.pane.PaneID {
			return p.MarkerEmpty && p.Marker == nil
		}
	}
	return false
}
