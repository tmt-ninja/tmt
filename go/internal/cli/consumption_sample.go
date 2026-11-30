//go:build darwin || linux

package cli

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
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
	userHome, err := invoke.UserHomeDir()
	if err != nil {
		return 0
	}
	root, err := home.Resolve(invoke.LookupEnv, userHome)
	if err != nil {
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
	root, failure := adapterRoot()
	if failure != nil {
		return abortUsageSample()
	}
	outcome, err := app.sampleUsage(ctx, root, request, deadline)
	if err != nil {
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
