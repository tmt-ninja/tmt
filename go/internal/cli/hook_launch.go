package cli

import (
	"context"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/pi"
	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const hookLaunchLifetime = 24 * time.Hour

var errHookLaunchChanged = errors.New("binding or launch intent changed")

type hookLaunchIntent = ports.LaunchIntent

// hookLaunchPrep is a prepared managed launch. HooksUnavailable is native
// run.rs prepare_launch_hooks failing (claude.rs:502, pi.rs:700): no
// refusal, the original command launches; only the intent error is fatal.
type hookLaunchPrep struct {
	Spec             ports.ProcessSpec
	Intent           *hookLaunchIntent
	HooksInstalled   bool
	HooksUnavailable error
}

type hookLaunchCoordinator struct {
	store ports.Store
	now   func() time.Time
	// checked is the member that a resume was checked for.
	checked *core.ResumeSnapshot
	// late admits only while no newer start took over the member's pane.
	late bool
}

// prepareHookLaunch uses the invocation's open store and own live incarnation.
func (app application) prepareHookLaunch(ctx context.Context, root home.Root, binding core.Binding, provider string,
	command ports.ProcessSpec, startupInput bool,
) (ports.ProcessSpec, *hookLaunchIntent, error) {
	prepared, err := app.prepareHookLaunchWithResume(ctx, root, binding, provider, command, startupInput, nil, nil)
	return prepared.Spec, prepared.Intent, err
}

func (app application) prepareHookLaunchWithResume(ctx context.Context, root home.Root, binding core.Binding, provider string,
	command ports.ProcessSpec, startupInput bool, expectation *core.ResumeExpectation, checked *core.ResumeSnapshot,
) (hookLaunchPrep, error) {
	// Native run.rs prepare_launch_hooks: core_executable::selected; its
	// failure makes the hooks unavailable, not the launch.
	executable, selectErr := invoke.CoreExecutable()
	if selectErr != nil {
		executable = ""
	}
	// Fatal: the launch owner is the intent's fence (native begin_launch_observation), not a hook input.
	observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, os.Getpid())
	if err != nil {
		return hookLaunchPrep{}, err
	}
	if observed.State != runtime.Alive || observed.Incarnation.PID != os.Getpid() {
		return hookLaunchPrep{}, errHookLaunchChanged
	}
	owner := core.ProcessIncarnation{PID: uint64(observed.Incarnation.PID), StartIdentity: observed.Incarnation.Start}
	coordinator := hookLaunchCoordinator{store: app.store, now: time.Now, checked: checked}
	prepared, err := coordinator.prepare(ctx, root, binding, core.DriverName(provider), command, owner, executable, startupInput, expectation)
	if err == nil && selectErr != nil {
		prepared.HooksUnavailable = selectErr
	}
	return prepared, err
}

// admitHookLaunch commits an independently verified foreground observation
// while the parent run invocation still owns that launch.
func (app application) admitHookLaunch(ctx context.Context, root home.Root, intent *hookLaunchIntent,
	main core.ProcessIncarnation,
) (*core.Binding, error) {
	return app.admitHookLaunchWithChannel(ctx, false, intent, main, "", nil)
}

// admitHookLaunchWithChannel accepts a thread only from the exact launch
// lease's foreground proof. It forwards the choice in the same writer request.
func (app application) admitHookLaunchWithChannel(ctx context.Context, late bool, intent *hookLaunchIntent,
	main core.ProcessIncarnation, leaseSession string, selectedChannel *bool,
) (*core.Binding, error) {
	if intent == nil || intent.Owner.PID != uint64(os.Getpid()) {
		return nil, errHookLaunchChanged
	}
	coordinator := hookLaunchCoordinator{store: app.store, now: time.Now, late: late}
	return coordinator.admit(ctx, intent, main, leaseSession, selectedChannel)
}

// prepare records the intent before handing the caller a launchable command.
// The caller has already verified the binding and the launch-owner incarnation.
func (c hookLaunchCoordinator) prepare(ctx context.Context, root home.Root, binding core.Binding,
	provider core.DriverName, command ports.ProcessSpec, owner core.ProcessIncarnation, executable string, startupInput bool, expectation *core.ResumeExpectation,
) (hookLaunchPrep, error) {
	// Fatal, with no native counterpart: Go's own launch coordinates.
	if c.store == nil || !filepath.IsAbs(root.Dir) ||
		binding.ID == "" || binding.IdentityID == "" || binding.PaneIncarnation == nil || !validHookIncarnation(owner) {
		return hookLaunchPrep{}, errors.New("invalid managed launch coordinates")
	}
	var unavailable error
	if !filepath.IsAbs(executable) || !invoke.IsExecutable(executable) {
		// Native run.rs:1314 core_executable::selected fails before any
		// driver's prepare_launch_hooks: the hooks-unavailable diagnostic
		// and the original command, for every driver.
		unavailable = errors.New(flavor.Binary + " callback executable is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return hookLaunchPrep{}, err
	}

	env := make([]string, 0, len(command.Env))
	for _, entry := range command.Env {
		if !strings.HasPrefix(entry, hookLaunchEnv+"=") {
			env = append(env, entry)
		}
	}
	// Like native, the provider inherits the invoking environment's core
	// selector instead of receiving one; its hooks name the launcher
	// explicitly. The data root keeps an isolated member's hooks on it.
	overlay := []string{home.EnvHome + "=" + root.Dir}
	var hooksInstalled, includeRules bool
	if unavailable == nil && (provider == core.DriverClaude || provider == core.DriverCodex) {
		if rules, ok := c.store.(interface {
			HasDigestHookRules(context.Context, core.IdentityID) (bool, error)
		}); ok {
			enabled, err := rules.HasDigestHookRules(ctx, binding.IdentityID)
			includeRules = err == nil && enabled
		}
	}
	switch provider {
	case core.DriverClaude:
		if unavailable != nil {
			break
		}
		launch := hookCoordinates{IdentityID: binding.IdentityID, BindingID: binding.ID, Owner: owner,
			StartupInput: startupInput && claude.StartsAtPrompt(ports.ProcessSpec{Args: withoutStartOptions(provider, command.Args)})}
		data, err := json.Marshal(launch)
		if err != nil {
			return hookLaunchPrep{}, err
		}
		composed, err := claude.AddDigestLaunchHooks(command, executable, core.HookCaptureLaunch{
			IdentityID: launch.IdentityID, BindingID: launch.BindingID, OwnerPID: owner.PID,
			OwnerStart: owner.StartIdentity, StartupInput: launch.StartupInput,
		}, includeRules)
		if err != nil {
			// Native run.rs prepare_launch_hooks: a composition failure keeps
			// the original command; only the launch intent below is fatal.
			unavailable = err
			break
		}
		command = composed
		hooksInstalled = true
		overlay = append(overlay, hookLaunchEnv+"="+string(data))
	case core.DriverCodex:
		if unavailable != nil {
			// Embedded mode is independent of hook composition.
			command = codex.PrepareManagedLaunch(command, expectation != nil)
			break
		}
		data, err := json.Marshal(hookCoordinates{IdentityID: binding.IdentityID, BindingID: binding.ID, Owner: owner})
		if err != nil {
			return hookLaunchPrep{}, err
		}
		overlay = append(overlay, hookLaunchEnv+"="+string(data))
		before := command.Args
		if expectation != nil {
			// Preserve the positional session before the embedded mode flag.
			composed, err := codex.ComposeEmbeddedObservers(command, executable, includeRules)
			if err != nil {
				// Native run.rs prepare_launch_hooks (codex.rs:690): the
				// original command, still with CodexLifecycle::prepare_launch.
				unavailable = err
				overlay = withoutHookCoordinates(overlay)
			}
			command = composed
			hooksInstalled = !slices.Equal(before, command.Args)
			command = codex.PrepareManagedLaunch(command, true)
		} else {
			command = codex.PrepareManagedLaunch(command, false)
			before = command.Args
			composed, err := codex.ComposeEmbeddedObservers(command, executable, includeRules)
			if err != nil {
				unavailable = err
				overlay = withoutHookCoordinates(overlay)
			}
			command = composed
			hooksInstalled = !slices.Equal(before, command.Args)
		}
	case "pi":
		if unavailable != nil {
			break
		}
		// A resumed Pi launches like a fresh one (native PiRuntime::resume
		// only changes the arguments); the intent carries the expectation.
		launch := hookCoordinates{IdentityID: binding.IdentityID, BindingID: binding.ID, Owner: owner,
			StartupInput: startupInput && pi.StartsAtPrompt(ports.ProcessSpec{Args: withoutStartOptions(provider, command.Args)})}
		data, err := json.Marshal(launch)
		if err != nil {
			return hookLaunchPrep{}, err
		}
		composed, err := pi.PrepareLaunchHooks(ctx, root, process.Runner{}, command, executable, launch.StartupInput, install.RenderPiExtension)
		if err != nil {
			unavailable = err
			break
		}
		command = composed
		hooksInstalled = true
		overlay = append(overlay, hookLaunchEnv+"="+string(data))
	case core.DriverAgy:
		// Native AgyLifecycle::prepare_launch (drivers/agy.rs:518-560) and
		// run.rs prepare_launch_hooks have no host gate: a fresh launch on any
		// approved host (an external herdr pane too) is prepared the same.
		if expectation != nil && (binding.Server.Host != "tmux" || expectation.IdentityID != binding.IdentityID ||
			expectation.Driver != provider || !drivers.ExactSession(expectation.ProviderSession) ||
			expectation.PendingAtMs != nil || expectation.AdmissionFence != nil ||
			expectation.Channel != nil && *expectation.Channel) {
			return hookLaunchPrep{}, errors.New("unsupported Antigravity launch coordinates")
		}
		hooksInstalled = expectation != nil && agy.LaunchHasStartObserver(command.Args)
		data, err := json.Marshal(hookCoordinates{IdentityID: binding.IdentityID, BindingID: binding.ID, Owner: owner})
		if err != nil {
			return hookLaunchPrep{}, err
		}
		overlay = append(overlay, hookLaunchEnv+"="+string(data))
		command.Args = agy.WithWritableStateDirectory(command.Args, root.Dir)
	case core.DriverGemini:
		// Plain launch only, with no initial Idle claim.
	default:
		return hookLaunchPrep{}, errors.New("unsupported managed launch provider")
	}
	command.Env = invoke.OverlayEnv(env, overlay)

	now := c.now()
	intent := hookLaunchIntent{Expected: binding, Owner: owner, Driver: provider,
		CreatedAtMs: uint64(now.UnixMilli()), ExpiresAtMs: uint64(now.Add(hookLaunchLifetime).UnixMilli()), Resume: expectation}
	var committed *hookLaunchIntent
	err := c.store.Write(ctx, func(tx ports.StoreTx) error {
		repo := tx.Bindings()
		if expectation != nil {
			if c.checked != nil {
				current, err := repo.ReadResume(binding.IdentityID)
				if err != nil {
					return err
				}
				if current != nil && c.checked.SameConversation(*current) {
					again := *expectation
					again.Fence = current.Fence
					intent.Resume = &again
				}
			}
			var err error
			committed, err = repo.BeginResumeLaunch(intent)
			return err
		}
		created, err := repo.CreateLaunchIntent(intent)
		if created {
			committed = &intent
		}
		return err
	})
	if err != nil {
		return hookLaunchPrep{}, err
	}
	if committed == nil {
		return hookLaunchPrep{}, hookLaunchConflict(expectation, false)
	}
	return hookLaunchPrep{Spec: command, Intent: committed, HooksInstalled: hooksInstalled, HooksUnavailable: unavailable}, nil
}

// admit sends one writer request for the independently verified foreground
// incarnation. The writer decides whether matching staged evidence is present.
func (c hookLaunchCoordinator) admit(ctx context.Context, intent *hookLaunchIntent, main core.ProcessIncarnation, leaseSession string, selectedChannel *bool) (*core.Binding, error) {
	if c.store == nil || intent == nil || !validHookIncarnation(main) {
		return nil, errHookLaunchChanged
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var binding *core.Binding
	err := c.store.Write(ctx, func(tx ports.StoreTx) error {
		// The child's own start may have been staged while this waited for the
		// writer. A time from before that would refuse it as a later one.
		now := uint64(c.now().UnixMilli())
		if now < intent.CreatedAtMs || now >= intent.ExpiresAtMs {
			return errHookLaunchChanged
		}
		if c.late {
			// A newer start in the same pane owns the member now.
			newest, err := tx.Bindings().FindStartingLaunch(intent.Expected.ID, now)
			if err != nil || newest == nil || *newest != intent.Owner {
				return err
			}
		}
		var err error
		binding, err = tx.Bindings().AdmitLaunch(ports.LaunchAdmission{
			Intent: *intent, Runtime: main, ObservedAtMs: now,
			LeaseSession: leaseSession, Channel: selectedChannel,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	if binding == nil {
		return nil, hookLaunchConflict(intent.Resume, true)
	}
	return binding, nil
}

func hookLaunchConflict(expectation *core.ResumeExpectation, childStarted bool) error {
	if expectation == nil {
		return errHookLaunchChanged
	}
	message := storage.ResumeChanged
	if childStarted {
		message = "The identity changed during resume. Inspect the pane before retrying."
	}
	return &core.RequestFailure{Code: "RUNTIME_CONFLICT", Status: 5, Reason: "resume_drift", Message: message}
}

func validHookIncarnation(process core.ProcessIncarnation) bool {
	return process.PID <= 2147483647 &&
		(runtime.Incarnation{PID: int(process.PID), Start: process.StartIdentity}).Valid()
}

// withoutHookCoordinates drops the launch's hook coordinates from an
// overlay, by key, for a launch whose session hooks are unavailable.
func withoutHookCoordinates(overlay []string) []string {
	return slices.DeleteFunc(slices.Clone(overlay), func(entry string) bool {
		return strings.HasPrefix(entry, hookLaunchEnv+"=")
	})
}
