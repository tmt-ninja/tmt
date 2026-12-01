package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const extensionUpgradeChildBudget = 180 * time.Second

var errInvalidExtensionUpgradeReport = errors.New("The installed executable returned an invalid extension upgrade report.")
var errExtensionUpgradeTargetsChanged = errors.New("The installed extensions or selected targets changed after the upgrade preview. No extension was changed.")

type extensionUpgradeChildPlan struct {
	active   install.NativeInstallation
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
		args := []string{"__native-upgrade-extensions", "--json", "--plan"}
		if progress {
			args = append(args, "--progress")
		}
		return runExtensionUpgradeChild(ctx, runner, active, ports.ProcessSpec{
			Args: args, Env: env, Stdin: approved, Timeout: extensionUpgradeChildBudget,
		})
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
	return extensionUpgradeChildPlan{active: active, plan: plan, document: bytes.Clone(out.Stdout), progress: progress}, nil
}

// applyExtensionUpgradeChildPlan takes an already-consented plan. The
// revalidation result supplies the exact executable and the pending order.
// A failed or uncertain worker invocation is returned without replay.
func applyExtensionUpgradeChildPlan(ctx context.Context, runner ports.Process, env []string, approved []byte,
	revalidated extensionUpgradeChildPlan) ([]byte, error) {
	if flavor.Trial {
		return nil, install.ErrTrialInstallation
	}
	frozen := decodeExtensionUpgradePlan(approved)
	if frozen == nil || revalidated.plan == nil {
		return nil, errInvalidExtensionUpgradeReport
	}
	if !maps.Equal(extensionUpgradePlanTargets(frozen), extensionUpgradePlanTargets(revalidated.plan)) {
		return nil, errExtensionUpgradeTargetsChanged
	}
	pending := revalidated.plan.Pending
	if len(pending) == 0 {
		return []byte("{\"products\":[]}\n"), nil
	}
	input, err := json.Marshal(extensionUpgradePlan{Products: []extensionUpgradePlanRow{}, Pending: pending})
	if err != nil {
		return nil, err
	}
	budget := extensionUpgradeChildBudget
	for _, row := range pending {
		if row.Product == "remote" {
			budget += install.RemoteUpgradeRestartBound
			break
		}
	}
	spec := ports.ProcessSpec{
		Args: []string{"__native-upgrade-extensions", "--json", "--yes"}, Env: env, Stdin: input, Timeout: budget,
	}
	var progress extensionProgressDecoder
	if revalidated.progress {
		spec.Args = append(spec.Args, "--progress")
		spec.MaxStderr = extensionProgressLimit
		spec.ObserveStderr = func(chunk []byte) {
			progress.feed(chunk, func(extensionProgressRecord) {})
		}
	}
	out, err := runExtensionUpgradeChild(ctx, runner, revalidated.active, spec)
	if err != nil {
		return nil, err
	}
	// The successful runner joins the stderr reader before returning.
	if revalidated.progress && (!progress.complete() || progress.received != len(out.Stderr)) ||
		!validExtensionUpgradeChildResult(out, pending, revalidated.progress) {
		return nil, errInvalidExtensionUpgradeReport
	}
	return bytes.Clone(out.Stdout), nil
}

type extensionUpgradeTarget struct {
	status, version, selected string
}

func extensionUpgradePlanTargets(plan *extensionUpgradePlan) map[string]extensionUpgradeTarget {
	targets := make(map[string]extensionUpgradeTarget, len(plan.Products)+len(plan.Pending))
	for _, row := range plan.Products {
		version := row.Version
		if row.Status == "failed" {
			version = row.targetVersion
		}
		targets[row.Product] = extensionUpgradeTarget{status: row.Status, version: version}
	}
	for _, row := range plan.Pending {
		targets[row.Product] = extensionUpgradeTarget{status: "pending", version: row.Version, selected: row.Selected}
	}
	return targets
}

func validExtensionUpgradeChildResult(out ports.Bounded, pending []extensionUpgradePlanPending, observed bool) bool {
	var doc map[string]jsontext.Value
	var rows []map[string]jsontext.Value
	duplicateKeys := jsontext.AllowDuplicateNames(true)
	if (out.ExitCode != 0 && out.ExitCode != 1) || !observed && len(out.Stderr) != 0 ||
		jsonv2.Unmarshal(out.Stdout, &doc, duplicateKeys) != nil || len(doc) != 1 ||
		doc["products"].Kind() != '[' || jsonv2.Unmarshal(doc["products"], &rows, duplicateKeys) != nil ||
		len(rows) != len(pending) {
		return false
	}
	selected := make(map[string]string, len(pending))
	for _, row := range pending {
		selected[row.Product] = row.Selected
	}
	failed := false
	for _, row := range rows {
		product := extensionPlanString(row["product"])
		status := extensionPlanString(row["status"])
		expected, seen := selected[product]
		version, valid := validateExtensionUpgradeRow(row, status)
		if !seen || !valid || status != "failed" && status != "skippedPinned" && version != expected {
			return false
		}
		delete(selected, product)
		failed = failed || status == "failed"
	}
	return failed == (out.ExitCode == 1)
}

func runExtensionUpgradeChild(ctx context.Context, runner ports.Process, active install.NativeInstallation,
	spec ports.ProcessSpec) (ports.Bounded, error) {
	if err := ctx.Err(); err != nil {
		return ports.Bounded{}, err
	}
	if err := active.ConfirmActive(); err != nil {
		return ports.Bounded{}, err
	}
	spec.Path = active.Executable()
	spec.Stdin = bytes.Clone(spec.Stdin)
	spec.MaxOut = extensionUpgradePlanLimit
	out, err := runner.Run(ctx, spec)
	if err != nil {
		return ports.Bounded{}, err
	}
	if err := ctx.Err(); err != nil {
		return ports.Bounded{}, err
	}
	stderrLimit := spec.MaxStderr
	if stderrLimit == 0 {
		stderrLimit = spec.MaxOut
	}
	if out.Truncated || len(out.Stdout) > spec.MaxOut || len(out.Stderr) > stderrLimit {
		return ports.Bounded{}, errInvalidExtensionUpgradeReport
	}
	return out, nil
}
