//go:build darwin || linux

package cli

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/pi"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native allowance_command.rs treats every outcome as an advisory. Claude
// is the only native lifecycle with an allowance publication implementation.
func (app application) runAllowance(ctx context.Context, provider string) int {
	if provider != "claude" || app.stdin == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	userHome, err := processHome()
	if err != nil {
		return 0
	}
	root, err := home.Resolve(invoke.LookupEnv, userHome)
	if err != nil {
		return 0
	}
	// Native allowance_command.rs:24-25: usage_consented discovers the root
	// (setup/mod.rs:179-182, rename included) right after the provider
	// lookup and before any input; a refusal is silent.
	root, failure := app.callbackRoot(root)
	if failure != nil {
		return 0
	}
	_ = claude.ReceiveAllowance(root, userHome, invoke.Getenv("CLAUDE_CONFIG_DIR"), func() ([]byte, error) {
		return process.ReadInputStdinFor(app.stdin, 4096, time.Until(deadline))
	}, func() uint64 {
		return uint64(time.Now().UnixMilli())
	})
	return 0
}

const usageSampleBudget = 1800 * time.Millisecond

type usageSampleRequest struct {
	Identity   core.IdentityID `json:"identityId"`
	Binding    core.BindingID  `json:"bindingId"`
	OwnerPID   uint64          `json:"ownerPid"`
	OwnerStart string          `json:"ownerStart"`
}

func (r usageSampleRequest) valid() bool {
	return core.ValidUUID(string(r.Identity)) && core.ValidUUID(string(r.Binding)) &&
		r.OwnerPID > 0 && core.ValidJSSafeInteger(r.OwnerPID) && len(r.OwnerStart) <= 256 &&
		strings.TrimSpace(r.OwnerStart) != "" && !strings.ContainsFunc(r.OwnerStart, unicode.IsControl)
}

// waitForegroundUsage observes the already admitted child without changing
// its wait result. Native interactive.rs schedules from the start of each
// observation and skips missed deadlines.
func waitForegroundUsage(ctx context.Context, exited <-chan error, root home.Root, executable string, request usageSampleRequest, stderr io.Writer) error {
	debug := invoke.Getenv("TMT_SAMPLE_DEBUG") == "1"
	if executable == "" || !request.valid() {
		if debug {
			_, _ = fmt.Fprintln(stderr, "tmt: sampler wait not admitted")
		}
		return <-exited
	}
	if debug {
		_, _ = fmt.Fprintln(stderr, "tmt: sampler wait admitted")
	}
	const cadence = 5 * time.Second
	timer := time.NewTimer(cadence)
	defer timer.Stop()
	for count := 0; ; count++ {
		select {
		case waited := <-exited:
			return waited
		case <-ctx.Done():
			return <-exited
		case <-timer.C:
		}
		// A concurrently reaped foreground takes priority over the tick.
		select {
		case waited := <-exited:
			return waited
		default:
		}
		started := time.Now()
		runForegroundUsageTick(ctx, root, executable, request, debug && count < 4, stderr)
		delay := time.Until(started.Add(cadence))
		if delay <= 0 {
			delay = cadence
		}
		timer.Reset(delay)
	}
}

func runForegroundUsageTick(ctx context.Context, root home.Root, executable string, request usageSampleRequest, debug bool, stderr io.Writer) {
	data, err := json.Marshal(request)
	if err != nil {
		return
	}
	debugValue := ""
	if debug {
		debugValue = "worker"
		_, _ = fmt.Fprintf(stderr, "tmt: sampler tick at %d\n", wallClock{}.NowMs())
	}
	env := invoke.OverlayEnv(os.Environ(), []string{home.EnvHome + "=" + root.Dir, "TMT_SAMPLE_DEBUG=" + debugValue})
	result, err := (process.Runner{}).Run(ctx, ports.ProcessSpec{
		Path: executable, Args: []string{"__consumption-sample"}, Env: env,
		Stdin: data, Timeout: 2 * time.Second, MaxOut: 4096,
	})
	if !debug {
		return
	}
	outcome := samplerOutcome(result, err)
	// A worker that aborts its group says why first, only when asked to.
	if err == nil && (result.Signal != 0 || result.ExitCode != 0) && len(result.Stdout) != 0 {
		outcome += ": " + string(result.Stdout)
	}
	_, _ = fmt.Fprintf(stderr, "tmt: sampler %s\n", outcome)
}

// samplerOutcome words one debug tick's worker result, native
// consumption_sample_command.rs tick (:76-91).
func samplerOutcome(result ports.Bounded, err error) string {
	// The kind is native CommandFailure's Debug form, from its one owner
	// (process.RunFailure, process.ExitFailure). Native adds "(cleanup
	// failed)" to the Display, not to the kind, so the line leaves it out.
	// An error that is not the runner's own (a cancelled caller, a refused
	// spec) is Io, as in adapters/host.
	if err != nil {
		if failure := process.RunFailure(err); failure != nil {
			return "worker " + failure.Kind
		}
		return "worker Io"
	}
	if result.Signal != 0 || result.ExitCode != 0 {
		return "worker " + process.ExitFailure(result).Kind
	}
	switch string(result.Stdout) {
	case "Skipped":
		return "skipped"
	case "CommitDeclined":
		return "commit declined"
	case "NoCounter":
		return "commit without a counter"
	case "CounterCommitted":
		return "counter committed"
	}
	return "worker exited without a report"
}

func (app application) runUsageSample(ctx context.Context, stdout io.Writer) int {
	if app.stdin == nil {
		return abortUsageSample()
	}
	ctx, cancel := context.WithTimeout(ctx, usageSampleBudget)
	defer cancel()
	deadline, _ := ctx.Deadline()
	const inputLimit = 4096
	raw, err := process.ReadInputStdinFor(app.stdin, inputLimit, time.Until(deadline))
	var request usageSampleRequest
	if err != nil || len(raw) > inputLimit ||
		json.Unmarshal(raw, &request, json.RejectUnknownMembers(true)) != nil || !request.valid() {
		return abortUsageSample()
	}
	// Native consumption_sample_command.rs:112-122: the request and its
	// owner are validated first, then the root is discovered (rename
	// included); a refusal aborts the owned group like any failure (:105-107).
	root, failure := adapterRoot()
	if failure == nil {
		root, failure = app.callbackRoot(root)
	}
	if failure != nil {
		return abortUsageSample()
	}
	outcome, err := app.sampleUsage(ctx, root, request, deadline)
	if err != nil {
		if invoke.Getenv("TMT_SAMPLE_DEBUG") == "worker" {
			_, _ = fmt.Fprint(stdout, err)
		}
		return abortUsageSample()
	}
	if invoke.Getenv("TMT_SAMPLE_DEBUG") == "worker" {
		_, _ = fmt.Fprint(stdout, outcome)
	}
	return 0
}

// The worker can leave a probe in flight on failure. Match native's owned
// group abort while the group leader is still alive and pins its numeric ID.
func abortUsageSample() int {
	_ = process.AbortSupervisedWorker()
	return 1
}

func (app application) sampleUsage(ctx context.Context, root home.Root, request usageSampleRequest, deadline time.Time) (string, error) {
	identity, target, err := readUsageSampleTarget(ctx, root, request)
	if err != nil || identity == nil || target == nil {
		return "Skipped", err
	}
	runner, err := process.SupervisedProbes()
	if err != nil {
		return "", err
	}
	collect := codex.CollectUsage
	switch target.Driver {
	case core.DriverClaude:
		collect = claude.CollectUsage
	case "pi":
		collect = pi.CollectUsage
	case "agy":
		collect = agy.CollectUsage
	case core.DriverCodex:
	default:
		return "Skipped", nil
	}
	probe := func(ctx context.Context, binding core.Binding) (core.EndpointProbe, error) {
		switch binding.Server.Host {
		case "tmux":
			client, err := app.tmux()
			if err != nil {
				return core.EndpointProbe{}, err
			}
			client.Process = runner
			return client.ProbeBinding(ctx, ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID})
		case "pty":
			state, err := pty.ReadTerminalStateWithRunner(ctx, root, *identity, binding, runner)
			return state.Probe, err
		default:
			return host.ProbeExternalBinding(ctx, root, runner, binding)
		}
	}
	now := uint64(wallClock{}.NowMs())
	sample, err := collect(ctx, root, runner, *identity, *target, probe, now)
	if err != nil || sample == nil {
		return "Skipped", err
	}
	wait := time.Until(deadline)
	if wait <= 100*time.Millisecond {
		return "", context.DeadlineExceeded
	}
	store, err := storage.OpenExistingCapture(ctx, root, wait)
	if err != nil || store == nil {
		return "CommitDeclined", err
	}
	committed, err := store.CommitRuntimeUsage(ctx, *sample)
	if err := errors.Join(err, store.Close()); err != nil {
		return "", err
	}
	switch {
	case !committed:
		return "CommitDeclined", nil
	case sample.Reading == nil:
		return "NoCounter", nil
	default:
		return "CounterCommitted", nil
	}
}

func readUsageSampleTarget(ctx context.Context, root home.Root, request usageSampleRequest) (_ *core.Identity, _ *core.RuntimeUsageTarget, returned error) {
	store, err := storage.OpenExistingCapture(ctx, root, 0)
	if err != nil || store == nil {
		return nil, nil, err
	}
	defer func() { returned = errors.Join(returned, store.Close()) }()
	target, err := store.ReadRuntimeUsageTarget(ctx, request.Identity)
	if err != nil || target == nil || target.Binding.ID != request.Binding ||
		*target.Binding.Session.LaunchOwner != (core.ProcessIncarnation{PID: request.OwnerPID, StartIdentity: request.OwnerStart}) {
		return nil, nil, err
	}
	var identity *core.Identity
	err = store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		identity, err = tx.Identities().FindByID(request.Identity)
		return err
	})
	return identity, target, err
}
