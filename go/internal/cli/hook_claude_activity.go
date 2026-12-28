package cli

import (
	"context"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// runClaudeActivity is native provider_hook_command.rs observe_activity_event
// (:2473-2512) for Claude: an approval prompt or a finished tool of the main
// session, observed for a verified caller whose session is already admitted,
// launched by TMT (launch) or started on its own. Such an event names,
// binds, resumes or revives nothing, decides nothing and prints nothing.
func (app application) runClaudeActivity(ctx context.Context, root home.Root, activity claude.Activity, launch *hookCoordinates) output.Report {
	if launch == nil {
		report, _ := app.withIndependentClaude(ctx, root, nil, func(store ports.Store, current *core.ResumeSnapshot,
			_ core.EndpointProbe, incarnation core.ProcessIncarnation, _ func() (*core.ResumeSnapshot, error),
		) output.Report {
			if current.PriorBinding != nil {
				app.recordClaudeActivity(ctx, root, store, activity, ports.ClaudeActivityObservation{
					Expected: *current.PriorBinding, Runtime: incarnation, ProviderSession: activity.Session,
					Kind: activity.Kind, ObservedAtMs: hookNowMs(),
				})
			}
			return hookReport{}
		})
		return report
	}
	claim, probe, failure, builtin := app.observeVerifiedHookCaller(ctx, root)
	if !builtin {
		claim, probe, failure = app.caller.observeHook(ctx)
	}
	if failure != nil {
		return hookReport{}
	}
	store := app.store
	if store == nil {
		current, err := openExistingHookStore(ctx, root)
		if err != nil || current == nil {
			return hookReport{}
		}
		defer current.Close()
		store = current
	}
	capture, ok := readHookCapture(ctx, store, launch, claim, probe)
	if !ok || !hookCommitAllowed(ctx) {
		return hookReport{}
	}
	main, err := claude.ProveActivityRuntime(ctx, activity.Session, capture, runtime.Observer{Process: process.Runner{}})
	if err != nil || main.PID == 0 {
		return hookReport{}
	}
	app.recordClaudeActivity(ctx, root, store, activity, ports.ClaudeActivityObservation{
		Expected: capture.Binding, Owner: capture.Owner, Runtime: main, ProviderSession: activity.Session,
		Kind: activity.Kind, ObservedAtMs: capture.ObservedAtMs,
	})
	return hookReport{}
}

// recordClaudeActivity commits the activity and then, best-effort, keeps the
// form an approval prompt shows for the waiting period it shows in (native
// :2917-2980): a failure leaves waiting reported without its form.
func (app application) recordClaudeActivity(ctx context.Context, root home.Root, store ports.Store, activity claude.Activity, event ports.ClaudeActivityObservation) {
	if event.Kind == ports.ClaudeIdlePrompt {
		// An idle notification is only a reason to read the current input line.
		screen, err := app.memberScreen(ctx, root, event.Expected)
		if err != nil || (claude.Driver{}).Classify(ports.Screen{Text: screen}) != ports.DriverIdle {
			return
		}
	}
	var waitingSince *uint64
	var observed bool
	err := hookCommit(ctx, store, func(tx ports.StoreTx) error {
		var err error
		waitingSince, observed, err = tx.Bindings().ObserveClaudeActivity(event)
		return err
	})
	if !noteClaudeActivity(ctx, event.Expected.Server, observed, err) {
		return
	}
	forms, canRecord := store.(ports.ProviderFormStore)
	if waitingSince == nil || activity.Form == nil || !canRecord || !commitWindowOpen(ctx, time.Now()) {
		return
	}
	binding := event.Expected
	_, _ = forms.RecordProviderForm(ctx, ports.ProviderFormObservation{
		BindingID: binding.ID, IdentityID: binding.IdentityID, Session: activity.Session,
		Form: *activity.Form, ToolUseID: activity.ToolUseID, WaitingSinceMs: *waitingSince, OpenedAtMs: hookNowMs(),
		ProviderVersion: claude.FormProviderVersion(event.Runtime),
	})
}

// noteClaudeActivity is what the hook answers for one observation, and
// whether the event was observed. Native returns the binding's server with
// every observed main event (:2757-2783), changed or not: the hook's
// workspace note. It refreshes no pane badge here; that belongs to the
// lifecycle paths (:1994, :2052). An event of another session ends as
// Observation::default(): no server and no failure (:2543-2562,
// :2630-2646). A failed observation is native's Err (:2936-2960): the
// callback is reported failed and names nothing.
func noteClaudeActivity(ctx context.Context, server core.ServerEvidence, observed bool, err error) bool {
	if err != nil {
		noteHookFailure(ctx)
		return false
	}
	if !observed {
		return false
	}
	noteHookWorkspace(ctx, server)
	return true
}
