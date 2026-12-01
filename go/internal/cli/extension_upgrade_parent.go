package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const extensionUpgradeChildBudget = 180 * time.Second

var errInvalidExtensionUpgradeReport = errors.New("The installed executable returned an invalid extension upgrade report.")

type extensionUpgradeChildPlan struct {
	plan     *extensionUpgradePlan
	document []byte // Preserve the validated worker presentation fields.
	progress bool
}

// readExtensionUpgradeChildPlan follows native extensions.rs::plan_child.
// The activated child supplies the inventory and target selections. Only a
// clean parser exit 2 allows a second, legacy read-only call to the same child.
func readExtensionUpgradeChildPlan(ctx context.Context, runner ports.Process, active install.NativeInstallation,
	env []string, approved []byte) (extensionUpgradeChildPlan, error) {
	if flavor.Trial {
		return extensionUpgradeChildPlan{}, install.ErrTrialInstallation
	}
	if len(approved) != 0 && decodeExtensionUpgradePlan(approved) == nil {
		return extensionUpgradeChildPlan{}, errInvalidExtensionUpgradeReport
	}
	run := func(progress bool) (ports.Bounded, error) {
		if err := ctx.Err(); err != nil {
			return ports.Bounded{}, err
		}
		if err := active.ConfirmActive(); err != nil {
			return ports.Bounded{}, err
		}
		args := []string{"__native-upgrade-extensions", "--json", "--plan"}
		if progress {
			args = append(args, "--progress")
		}
		out, err := runner.Run(ctx, ports.ProcessSpec{
			Path: active.Executable(), Args: args, Env: env, Stdin: bytes.Clone(approved),
			Timeout: extensionUpgradeChildBudget, MaxOut: extensionUpgradePlanLimit,
		})
		if err != nil {
			return ports.Bounded{}, err
		}
		if err := ctx.Err(); err != nil {
			return ports.Bounded{}, err
		}
		if out.Truncated || len(out.Stdout) > extensionUpgradePlanLimit || len(out.Stderr) > extensionUpgradePlanLimit {
			return ports.Bounded{}, errInvalidExtensionUpgradeReport
		}
		return out, nil
	}

	progress := true
	out, err := run(progress)
	if err == nil && out.ExitCode == 2 {
		progress = false
		out, err = run(progress)
	}
	if err != nil {
		return extensionUpgradeChildPlan{}, err
	}
	switch out.ExitCode {
	case 0:
	case 1:
		return extensionUpgradeChildPlan{}, errInvalidExtensionUpgradeReport
	default:
		return extensionUpgradeChildPlan{}, fmt.Errorf("Extension planning worker exited with status %d.", out.ExitCode)
	}
	wantStderr := ""
	if progress {
		wantStderr = extensionProgressCapability
	}
	plan := decodeExtensionUpgradePlan(out.Stdout)
	if plan == nil || string(out.Stderr) != wantStderr {
		return extensionUpgradeChildPlan{}, errInvalidExtensionUpgradeReport
	}
	return extensionUpgradeChildPlan{plan: plan, document: bytes.Clone(out.Stdout), progress: progress}, nil
}
