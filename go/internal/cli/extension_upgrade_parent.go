package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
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

var errCompleteUpgradeScopeChanged = errors.New("The installed components, provider scopes or selected targets changed after approval. Run tmt upgrade again.")
var errCompleteUpgradeUnconfirmed = errors.New("The activated CLI did not confirm whole-upgrade planning; inspect the installation before retrying.")

type completeExtensionChildPlan struct {
	active   install.NativeInstallation
	document []byte // The caller's exact approved v2 document, including selections.
	legacy   *extensionUpgradeChildPlan
}

// revalidateCompleteExtensionChildPlan only probes. A finished parser exit 2
// permits installed-only planning on the same receipt-bound executable.
func revalidateCompleteExtensionChildPlan(ctx context.Context, runner ports.Process, active install.NativeInstallation,
	env []string, approved *completeExtensionUpgradePlan) (completeExtensionChildPlan, error) {
	if flavor.Trial {
		return completeExtensionChildPlan{}, install.ErrTrialInstallation
	}
	if approved == nil || approved.installed == nil {
		return completeExtensionChildPlan{}, errInvalidExtensionUpgradeReport
	}
	input, err := encodeCompleteExtensionUpgradePlan(approved)
	if err != nil {
		return completeExtensionChildPlan{}, err
	}
	// Compare the encoded scope and carry its original selections forward,
	// even when the worker returns different presentation defaults.
	frozen := decodeCompleteExtensionUpgradePlan(input)
	out, err := runExtensionUpgradeChild(ctx, runner, active, ports.ProcessSpec{
		Args: []string{"__native-upgrade-extensions", "--json", "--plan", "--progress", "--complete"},
		Env:  env, Stdin: input, Timeout: extensionUpgradeBudget(frozen.installed.Pending),
	})
	if err != nil {
		return completeExtensionChildPlan{}, err
	}
	result := completeExtensionChildPlan{active: active, document: input}
	switch {
	case out.ExitCode == 2:
		installed, err := jsonv2.Marshal(frozen.installedDocument())
		if err != nil {
			return completeExtensionChildPlan{}, err
		}
		legacy, err := readExtensionUpgradeChildPlan(ctx, runner, active, env, installed)
		if err != nil {
			return completeExtensionChildPlan{}, err
		}
		approvedTargets := extensionUpgradePlanTargets(frozen.installed)
		if !maps.Equal(approvedTargets, extensionUpgradePlanTargets(legacy.plan)) {
			return completeExtensionChildPlan{}, errExtensionUpgradeTargetsChanged
		}
		result.legacy = &legacy
	case out.ExitCode != 0 || string(out.Stderr) != completeExtensionUpgradeCapability:
		return completeExtensionChildPlan{}, errCompleteUpgradeUnconfirmed
	default:
		current := decodeCompleteExtensionUpgradePlan(out.Stdout)
		if current == nil || !frozen.sameScope(current) {
			return completeExtensionChildPlan{}, errCompleteUpgradeScopeChanged
		}
	}
	if err := active.ConfirmActive(); err != nil {
		return completeExtensionChildPlan{}, err
	}
	return result, nil
}

func extensionUpgradeBudget(pending []extensionUpgradePlanPending) time.Duration {
	for _, row := range pending {
		if row.Product == "remote" {
			return extensionUpgradeChildBudget + install.RemoteUpgradeRestartBound
		}
	}
	return extensionUpgradeChildBudget
}

// applyExtensionUpgradeChildPlan takes an already-consented plan. The
// revalidation result supplies the exact executable and the pending order.
// A failed or uncertain worker invocation is returned without replay.
func applyExtensionUpgradeChildPlan(ctx context.Context, runner ports.Process, env []string, approved []byte,
	revalidated extensionUpgradeChildPlan, display *upgradeProgress) ([]byte, error) {
	defer display.close()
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
	spec := ports.ProcessSpec{
		Args: []string{"__native-upgrade-extensions", "--json", "--yes"}, Env: env, Stdin: input,
		Timeout: extensionUpgradeBudget(pending),
	}
	var progress extensionProgressDecoder
	if revalidated.progress {
		spec.Args = append(spec.Args, "--progress")
		spec.MaxStderr = extensionProgressLimit
		spec.ObserveStderr = func(chunk []byte) {
			progress.feed(chunk, display.observeExtension)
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

var errCompleteApplyUnconfirmed = errors.New("The apply outcome is unconfirmed; effects may have completed. Inspect before retrying. No apply was replayed.")
var errCompleteApplyProgress = errors.New("Invalid progress report; inspect before retrying. No apply was replayed.")
var errCompleteApplyReport = errors.New("Invalid apply report; inspect before retrying. No apply was replayed.")

type completeExtensionChildOutcome struct {
	Products    []json.RawMessage `json:"products"`
	Providers   []json.RawMessage `json:"providers"`
	Interrupted bool              `json:"interrupted"`
}

// applyCompleteExtensionChildPlan runs the already-approved, revalidated v2
// selection once. Negotiation and any legacy apply decision stay with the caller.
func applyCompleteExtensionChildPlan(ctx context.Context, runner ports.Process, env []string,
	revalidated completeExtensionChildPlan, display *upgradeProgress) (completeExtensionChildOutcome, error) {
	defer display.close()
	if flavor.Trial {
		return completeExtensionChildOutcome{}, install.ErrTrialInstallation
	}
	approved := decodeCompleteExtensionUpgradePlan(revalidated.document)
	if approved == nil || revalidated.legacy != nil {
		return completeExtensionChildOutcome{}, errInvalidExtensionUpgradeReport
	}
	var progress extensionProgressDecoder
	out, err := runExtensionUpgradeChild(ctx, runner, revalidated.active, ports.ProcessSpec{
		Args: []string{"__native-upgrade-extensions", "--json", "--yes", "--progress", "--complete"},
		Env:  env, Stdin: revalidated.document, Timeout: extensionUpgradeBudget(approved.installed.Pending),
		MaxStderr: extensionProgressLimit,
		ObserveStderr: func(chunk []byte) {
			progress.feed(chunk, func(record extensionProgressRecord) {
				verb := "Upgrading"
				if slices.ContainsFunc(approved.missing, func(row map[string]any) bool {
					return row["product"] == record.Product && row["action"] == "install"
				}) {
					verb = "Installing"
				}
				display.observeExtensionWithVerb(record, verb)
			})
		},
	})
	if err != nil {
		return completeExtensionChildOutcome{}, fmt.Errorf("%w: %w", errCompleteApplyUnconfirmed, err)
	}
	if out.ExitCode != 0 && out.ExitCode != 1 && out.ExitCode != 130 {
		return completeExtensionChildOutcome{}, errCompleteApplyUnconfirmed
	}
	// A completed Run joins the progress observer. An uncertain Run returns
	// above without inspecting its decoder, which may still have a callback.
	if !progress.complete() || progress.received != len(out.Stderr) {
		return completeExtensionChildOutcome{}, errCompleteApplyProgress
	}
	result, valid := parseCompleteExtensionChildResult(out.Stdout, out.ExitCode, approved)
	if !valid {
		return completeExtensionChildOutcome{}, errCompleteApplyReport
	}
	return result, nil
}

// parseCompleteExtensionChildResult follows native complete.rs::parse_results.
// Rows retain their worker representation after the approval checks.
func parseCompleteExtensionChildResult(body []byte, status int, approved *completeExtensionUpgradePlan) (completeExtensionChildOutcome, bool) {
	var result completeExtensionChildOutcome
	var doc map[string]jsontext.Value
	duplicates := jsontext.AllowDuplicateNames(true)
	if len(body) > extensionUpgradePlanLimit || !completePlanDepthAllowed(body) ||
		jsonv2.Unmarshal(body, &doc, duplicates) != nil || len(doc) != 3 ||
		doc["products"].Kind() != '[' || doc["providers"].Kind() != '[' ||
		(doc["interrupted"].Kind() != 't' && doc["interrupted"].Kind() != 'f') ||
		jsonv2.Unmarshal(doc["products"], &result.Products, duplicates) != nil ||
		jsonv2.Unmarshal(doc["providers"], &result.Providers, duplicates) != nil {
		return completeExtensionChildOutcome{}, false
	}
	result.Interrupted = doc["interrupted"].Kind() == 't'

	products := make(map[string]string, len(approved.installed.Products)+len(approved.installed.Pending)+len(approved.missing))
	for _, row := range approved.installed.Products {
		products[row.Product] = ""
	}
	for _, row := range approved.installed.Pending {
		products[row.Product] = row.Selected
	}
	for _, row := range approved.missing {
		version, _ := row["version"].(string)
		if row["selected"] != true {
			version = ""
		}
		products[row["product"].(string)] = version
	}
	if len(products) != len(result.Products) || len(approved.providers) != len(result.Providers) {
		return completeExtensionChildOutcome{}, false
	}

	failed := false
	for _, raw := range result.Products {
		var row map[string]jsontext.Value
		if jsonv2.Unmarshal(raw, &row, duplicates) != nil || row["product"].Kind() != '"' {
			return completeExtensionChildOutcome{}, false
		}
		name := extensionPlanString(row["product"])
		version, expected := products[name]
		if !expected {
			return completeExtensionChildOutcome{}, false
		}
		delete(products, name)
		switch extensionPlanString(row["status"]) {
		case "changed":
			if version == "" || extensionPlanString(row["version"]) != version {
				return completeExtensionChildOutcome{}, false
			}
		case "unchanged", "skippedPinned", "consentRequired":
		case "failed":
			failed = true
		default:
			return completeExtensionChildOutcome{}, false
		}
	}

	providers := make(map[string]bool, len(approved.providers))
	for _, row := range approved.providers {
		providers[row["provider"].(string)] = row["selected"] == true
	}
	for _, raw := range result.Providers {
		var row map[string]jsontext.Value
		if jsonv2.Unmarshal(raw, &row, duplicates) != nil || row["provider"].Kind() != '"' {
			return completeExtensionChildOutcome{}, false
		}
		name := extensionPlanString(row["provider"])
		selected, expected := providers[name]
		if !expected {
			return completeExtensionChildOutcome{}, false
		}
		delete(providers, name)
		switch extensionPlanString(row["status"]) {
		case "changed":
			if !selected {
				return completeExtensionChildOutcome{}, false
			}
		case "consentRequired", "needsApproval", "skipped":
		case "failed":
			failed = true
		default:
			return completeExtensionChildOutcome{}, false
		}
	}

	expectedStatus := 0
	switch {
	case result.Interrupted:
		expectedStatus = 130
	case failed:
		expectedStatus = 1
	}
	if status != expectedStatus {
		return completeExtensionChildOutcome{}, false
	}
	return result, true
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

// finishInstalledExtensionUpgrade keeps installed products advisory. Revalidation
// and the single apply run only through the newly elected Core.
func finishInstalledExtensionUpgrade(ctx context.Context, runner ports.Process, env []string, executable string,
	frozen extensionUpgradeChildPlan, previewErr error, consent bool, stdout, stderr io.Writer, asJSON bool) []json.RawMessage {
	phaseFailure := func(err error) []json.RawMessage {
		return []json.RawMessage{extensionUpgradePhaseFailure("extensions", err)}
	}
	if previewErr != nil {
		return phaseFailure(previewErr)
	}
	if !consent || len(frozen.plan.Pending) == 0 {
		rows := extensionUpgradeProductRows(frozen.document)
		for _, row := range frozen.plan.Pending {
			body, _ := json.Marshal(map[string]string{
				"product": row.Product, "status": "consentRequired", "version": row.Version,
				"availableVersion": row.Selected, "hint": flavor.Binary + " upgrade --yes",
			})
			rows = append(rows, body)
		}
		return rows
	}
	active, err := install.InspectNativeInstallation(executable)
	if err != nil {
		return phaseFailure(err)
	}
	if active.Prefix() != frozen.active.Prefix() {
		return phaseFailure(errExtensionUpgradeTargetsChanged)
	}
	revalidated, err := readExtensionUpgradeChildPlan(ctx, runner, active, env, frozen.document)
	if err != nil {
		return phaseFailure(err)
	}
	if !maps.Equal(extensionUpgradePlanTargets(frozen.plan), extensionUpgradePlanTargets(revalidated.plan)) {
		return phaseFailure(errExtensionUpgradeTargetsChanged)
	}
	rows := extensionUpgradeProductRows(revalidated.document)
	if !revalidated.progress && !asJSON {
		diagnostic, _ := stderr.(*os.File)
		interaction := clistyle.DetectInteraction(false, nil, nil, diagnostic)
		if interaction.Stderr && slices.ContainsFunc(revalidated.plan.Pending, func(row extensionUpgradePlanPending) bool {
			return row.Product == "remote"
		}) {
			_, _ = fmt.Fprintln(stderr, "Upgrading Remote…")
		}
	}
	body, err := applyExtensionUpgradeChildPlan(ctx, runner, env, frozen.document, revalidated, newExtensionUpgradeProgress(stdout, asJSON))
	if err != nil {
		for _, row := range revalidated.plan.Pending {
			rows = append(rows, extensionUpgradePhaseFailure(row.Product, err))
		}
		return rows
	}
	return append(rows, extensionUpgradeProductRows(body)...)
}

// finishCompleteExtensionUpgrade owns the noninteractive post-activation
// phase. Only the read-only protocol probe may select the installed-only path.
func finishCompleteExtensionUpgrade(ctx context.Context, runner ports.Process, env []string, executable, prefix string,
	approved *completeExtensionUpgradePlan, consent bool, stdout io.Writer, asJSON bool) completeExtensionChildOutcome {
	if ctx.Err() != nil {
		return failedCompleteUpgrade(approved, "Upgrade interrupted before extension apply; no later item was changed.", true)
	}
	if !consent || !completeUpgradeHasActions(approved) {
		return completeUpgradeWithoutConsent(approved)
	}
	active, err := install.InspectNativeInstallation(executable)
	if err != nil {
		return failedCompleteUpgrade(approved, errCompleteUpgradeUnconfirmed.Error(), false)
	}
	if active.Prefix() != prefix {
		return failedCompleteUpgrade(approved, errCompleteUpgradeScopeChanged.Error(), false)
	}
	revalidated, err := revalidateCompleteExtensionChildPlan(ctx, runner, active, env, approved)
	if err != nil {
		message := errCompleteUpgradeUnconfirmed.Error()
		if errors.Is(err, errCompleteUpgradeScopeChanged) {
			message = errCompleteUpgradeScopeChanged.Error()
		}
		return failedCompleteUpgrade(approved, message, ctx.Err() != nil)
	}
	if revalidated.legacy != nil {
		return finishCompleteUpgradeLegacy(ctx, runner, env, approved, *revalidated.legacy, stdout, asJSON)
	}
	result, err := applyCompleteExtensionChildPlan(ctx, runner, env, revalidated, newExtensionUpgradeProgress(stdout, asJSON))
	if err != nil {
		message := errCompleteApplyUnconfirmed.Error()
		for _, outcome := range []error{errCompleteApplyProgress, errCompleteApplyReport} {
			if errors.Is(err, outcome) {
				message = outcome.Error()
			}
		}
		return failedCompleteUpgrade(approved, message, ctx.Err() != nil)
	}
	result.Interrupted = result.Interrupted || ctx.Err() != nil
	return result
}

func completeUpgradeHasActions(approved *completeExtensionUpgradePlan) bool {
	selected := func(row map[string]any) bool { return row["status"] == "pending" && row["selected"] == true }
	return len(approved.installed.Pending) != 0 ||
		slices.ContainsFunc(approved.missing, selected) || slices.ContainsFunc(approved.providers, selected)
}

func finishCompleteUpgradeLegacy(ctx context.Context, runner ports.Process, env []string,
	approved *completeExtensionUpgradePlan, legacy extensionUpgradeChildPlan, stdout io.Writer, asJSON bool) completeExtensionChildOutcome {
	products := extensionUpgradeProductRows(legacy.document)
	input, err := jsonv2.Marshal(approved.installedDocument())
	if err == nil {
		var body []byte
		body, err = applyExtensionUpgradeChildPlan(ctx, runner, env, input, legacy, newExtensionUpgradeProgress(stdout, asJSON))
		if err == nil {
			products = append(products, extensionUpgradeProductRows(body)...)
		}
	}
	if err != nil {
		for _, row := range legacy.plan.Pending {
			products = append(products, extensionUpgradePhaseFailure(row.Product, err))
		}
	}
	missing, providers := approved.orderedOffers()
	for _, row := range missing {
		row.requireConsent()
		row = row.set("message", "This CLI does not support missing-item upgrade plans; rerun from a newer CLI.")
		products = append(products, completeUpgradeRow(row))
	}
	for _, row := range providers {
		row.requireConsent()
	}
	return completeExtensionChildOutcome{Products: products, Providers: completeUpgradeRows(providers), Interrupted: ctx.Err() != nil}
}

func completeUpgradeWithoutConsent(approved *completeExtensionUpgradePlan) completeExtensionChildOutcome {
	result := approved.withoutConsent()
	return completeExtensionChildOutcome{Products: completeUpgradeRows(result.Products), Providers: completeUpgradeRows(result.Providers)}
}

func failedCompleteUpgrade(approved *completeExtensionUpgradePlan, message string, interrupted bool) completeExtensionChildOutcome {
	products, missing, providers := approved.orderedRows()
	for _, pending := range approved.installed.Pending {
		products = append(products, skippedCompleteProduct(pending.Product, message))
	}
	products = approved.excludeMissingProducts(products)
	for _, row := range missing {
		row.set("status", "failed")
		products = append(products, row.set("message", message))
	}
	for i, row := range providers {
		status := "consentRequired"
		if row.get("selected") == true {
			status = "failed"
		}
		row.set("status", status)
		providers[i] = row.set("message", message)
	}
	return completeExtensionChildOutcome{Products: completeUpgradeRows(products), Providers: completeUpgradeRows(providers), Interrupted: interrupted}
}

func completeUpgradeRows[T any](rows []T) []json.RawMessage {
	result := make([]json.RawMessage, len(rows))
	for i, row := range rows {
		result[i] = completeUpgradeRow(row)
	}
	return result
}

func completeUpgradeRow(row any) json.RawMessage {
	// These rows come only from validated wire data or the local plan.
	data, err := jsonv2.Marshal(row)
	if err != nil {
		return extensionUpgradePhaseFailure("extensions", err)
	}
	return data
}

func extensionUpgradeProductRows(document []byte) []json.RawMessage {
	var report struct{ Products []json.RawMessage }
	// Both planning and application validate the document before returning it.
	_ = json.Unmarshal(document, &report)
	return report.Products
}

func extensionUpgradePhaseFailure(product string, err error) json.RawMessage {
	command := flavor.Binary + " upgrade"
	body, _ := json.Marshal(extensionUpgradePlanRow{
		Product: product, Status: "failed", Hint: command,
		Error: &extensionUpgradePlanError{
			Code:    "EXTENSION_UPGRADE_FAILED",
			Message: fmt.Sprintf("The installed executable could not complete extension upgrades: %v Run %s again; no fallback to the previous executable was attempted.", err, command),
		},
	})
	return body
}
