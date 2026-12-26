package cli

import (
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

var extensionUpgradePlanOption = optionSpec{name: "plan"}

const extensionUpgradePlanLimit = 64 << 10

type extensionUpgradePlan struct {
	Products []extensionUpgradePlanRow     `json:"products"`
	Pending  []extensionUpgradePlanPending `json:"pending"`
}

type extensionUpgradePlanPending struct {
	Product  string `json:"product"`
	Version  string `json:"version"`
	Selected string `json:"selected"`
}

type extensionUpgradePlanRow struct {
	Product string                     `json:"product"`
	Status  string                     `json:"status"`
	Version string                     `json:"version,omitempty"`
	Reason  string                     `json:"reason,omitempty"`
	Hint    string                     `json:"hint,omitempty"`
	Message string                     `json:"message,omitempty"`
	Error   *extensionUpgradePlanError `json:"error,omitempty"`

	targetVersion string // Raw optional version on a failed plan row.
}

type extensionUpgradePlanError struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion,omitempty"`
}

// runExtensionUpgradeWorker implements native upgrade_all.rs::execute.
func (app application) runExtensionUpgradeWorker(ctx context.Context, inv invocation, stdout, stderr io.Writer) int {
	fail := func(code, message string) int {
		return publish(stdout, stderr, bindingFailure(code, message, 1), inv.json)
	}
	if !inv.has("plan") && !inv.has("yes") {
		return fail("USAGE_ERROR", "Expected --plan or --yes.")
	}
	current, err := install.InspectNativeInstallation(app.hookFlusherExecutable)
	if err != nil {
		code := "EXTENSION_INSTALLATION_INVALID"
		if inv.has("complete") {
			code = "EXTENSION_UPGRADE_FAILED"
		}
		return fail(code, err.Error()+" Inspect with: tmt extension ls")
	}
	if inv.has("complete") {
		return app.runCompleteExtensionUpgradeWorker(ctx, inv, current.Prefix(), stdout, stderr)
	}
	var progress io.Writer
	if inv.has("progress") {
		progress = stderr
		if inv.has("plan") {
			_, _ = io.WriteString(stderr, extensionProgressCapability)
		}
	}
	input, err := app.readExtensionUpgradeWorkerInput()
	// Native planning can reuse bytes read before an input error. Apply
	// refuses a read failure before interpreting even a complete document.
	if inv.has("yes") {
		if err != nil {
			return fail("EXTENSION_UPGRADE_FAILED", err.Error()+" Inspect with: tmt extension ls")
		}
		plan := decodeExtensionUpgradePlan(input)
		if plan == nil || len(plan.Products) != 0 {
			return fail("EXTENSION_UPGRADE_PLAN_INVALID", "Invalid extension upgrade plan; run tmt upgrade again.")
		}
		ctx, stop := interrupt.NotifyTermination(ctx)
		defer stop()
		report, status := app.applyExtensionUpgradePlan(ctx, current.Prefix(), plan.Pending, progress)
		if err := output.EncodeJSON(stdout, report, ""); err != nil {
			return fail("EXTENSION_UPGRADE_FAILED", err.Error())
		}
		return status
	}
	latest := app.extensionLatest
	if targets := decodeFrozenExtensionTargets(input); targets != nil {
		latest = targets.discover
	} else if latest == nil {
		latest = publishedReleaseSource().LatestExtensionVersion
	}
	plan := planInstalledExtensionUpgrades(ctx, current.Prefix(), latest)
	if err := output.EncodeJSON(stdout, plan, ""); err != nil {
		return publish(stdout, stderr, bindingFailure("EXTENSION_UPGRADE_FAILED", err.Error(), 1), false)
	}
	return 0
}

func (app application) readExtensionUpgradeWorkerInput() ([]byte, error) {
	if app.stdin == nil {
		return nil, nil
	}
	return io.ReadAll(io.LimitReader(app.stdin, extensionUpgradePlanLimit+1))
}

type extensionUpgradeInventoryEntry struct {
	product   string
	installed install.ExtensionInstallation
	selected  string
	newer     bool
	err       error
}

func readExtensionUpgradeInventory(prefix string) []extensionUpgradeInventoryEntry {
	entries := make([]extensionUpgradeInventoryEntry, 0, len(officialExtensions))
	for _, product := range officialExtensions {
		entries = append(entries, extensionUpgradeInventoryEntry{product: product.name,
			installed: install.ReadExtensionInstallation(prefix, product.name, Version)})
	}
	return entries
}

func planInstalledExtensionUpgrades(ctx context.Context, prefix string, latest extensionLatestVersion) extensionUpgradePlan {
	entries := readExtensionUpgradeInventory(prefix)
	discoverExtensionUpgradeEntries(ctx, entries, latest, nil)
	return installedExtensionPlan(entries, true)
}

// Missing products have their own alpha selection source in the complete plan.
// The installed-only path supplies none.
func discoverExtensionUpgradeEntries(ctx context.Context, entries []extensionUpgradeInventoryEntry,
	latest, missing extensionLatestVersion) {

	// Native starts at most four per-product bounded index reads after the
	// inventory snapshot. Their completion order cannot affect the document.
	var discovery sync.WaitGroup
	for i := range entries {
		entry := &entries[i]
		if entry.installed.Missing && missing != nil {
			discovery.Go(func() {
				entry.selected, entry.err = missing(ctx, entry.product, release.NativeAlpha)
			})
			continue
		}
		if entry.installed.Version == nil || entry.installed.Pinned != nil {
			continue
		}
		discovery.Go(func() {
			channel := release.NativeChannel(*entry.installed.Channel)
			entry.selected, entry.err = latest(ctx, entry.product, channel)
			if entry.err == nil {
				entry.newer, entry.err = install.ExtensionUpgradeVersionNewer(entry.selected, *entry.installed.Version)
			}
		})
	}
	discovery.Wait()
}

func installedExtensionPlan(entries []extensionUpgradeInventoryEntry, checked bool) extensionUpgradePlan {
	plan := extensionUpgradePlan{Products: []extensionUpgradePlanRow{}, Pending: []extensionUpgradePlanPending{}}
	for _, entry := range entries {
		if entry.installed.Missing {
			continue
		}
		row := extensionUpgradePlanRow{Product: entry.product}
		switch {
		case entry.installed.Version == nil:
			row.Status = "failed"
			row.Error = &extensionUpgradePlanError{Code: "EXTENSION_INSTALLATION_INVALID", Message: invalidExtensionPlanEntry(entry.product, entry.installed)}
		case entry.installed.Pinned != nil:
			row.Status = "skippedPinned"
			row.Version = *entry.installed.Version
			row.Hint = "tmt extension upgrade " + entry.product + " --unpin"
			row.Message = fmt.Sprintf("%s %s is pinned; nothing changed. Clear the pin with: %s", entry.product, row.Version, row.Hint)
		case !checked:
			row.Status, row.Reason = "notChecked", "cliPinned"
			row.Version = *entry.installed.Version
			row.Hint = "tmt extension upgrade " + entry.product
		case entry.err != nil:
			row.Status = "failed"
			row.Error = &extensionUpgradePlanError{Code: releaseFailureCode("EXTENSION_UPGRADE_FAILED", entry.err), Message: entry.err.Error() + " Inspect with: tmt extension ls"}
		case entry.newer:
			plan.Pending = append(plan.Pending, extensionUpgradePlanPending{Product: entry.product, Version: *entry.installed.Version, Selected: entry.selected})
			continue
		default:
			row.Status = "unchanged"
			row.Version = *entry.installed.Version
		}
		plan.Products = append(plan.Products, row)
	}
	return plan
}

func invalidExtensionPlanEntry(product string, installed install.ExtensionInstallation) string {
	if installed.Status == "partiallyRemoved" {
		return fmt.Sprintf("%s has an activation but missing command links. Finish removal with: tmt extension rm %s --yes", product, product)
	}
	detail := installed.Detail
	if installed.Status == "unmanaged" {
		detail = "No such file or directory (os error 2)"
	}
	return fmt.Sprintf("%s could not be verified: %s. Inspect with: tmt extension ls; repair with: tmt extension install %s --repair --yes", product, detail, product)
}

// Frozen targets are the only selection evidence used by plan_from_approved.
// The planner still observes every installed product at the exact prefix.
type frozenExtensionTargets map[string]string

func (targets frozenExtensionTargets) discover(_ context.Context, product string, _ release.NativeChannel) (string, error) {
	if version, ok := targets[product]; ok {
		return version, nil
	}
	return "", errors.New("Installation changed after approval.")
}

func decodeFrozenExtensionTargets(input []byte) frozenExtensionTargets {
	plan := decodeExtensionUpgradePlan(input)
	if plan == nil {
		return nil
	}
	return installedFrozenExtensionTargets(plan)
}

func installedFrozenExtensionTargets(plan *extensionUpgradePlan) frozenExtensionTargets {
	targets := make(frozenExtensionTargets, len(plan.Products)+len(plan.Pending))
	for _, row := range plan.Products {
		if row.Status == "unchanged" {
			targets[row.Product] = row.Version
		}
	}
	for _, pending := range plan.Pending {
		targets[pending.Product] = pending.Selected
	}
	return targets
}

func decodeExtensionUpgradePlan(input []byte) *extensionUpgradePlan {
	var doc map[string]jsontext.Value
	var products, pending []map[string]jsontext.Value
	// Native decodes into serde_json::Value, which keeps the last member
	// with a given key. Product IDs still must be unique across both arrays.
	duplicateKeys := jsontext.AllowDuplicateNames(true)
	if len(input) == 0 || len(input) > extensionUpgradePlanLimit ||
		jsonv2.Unmarshal(input, &doc, duplicateKeys) != nil || len(doc) != 2 ||
		doc["products"].Kind() != '[' || doc["pending"].Kind() != '[' ||
		jsonv2.Unmarshal(doc["products"], &products, duplicateKeys) != nil ||
		jsonv2.Unmarshal(doc["pending"], &pending, duplicateKeys) != nil ||
		len(products)+len(pending) > len(officialExtensions) {
		return nil
	}
	plan := extensionUpgradePlan{
		Products: make([]extensionUpgradePlanRow, 0, len(products)),
		Pending:  make([]extensionUpgradePlanPending, 0, len(pending)),
	}
	seen := make(map[string]bool)
	admit := func(name string) bool {
		if seen[name] || !slices.ContainsFunc(officialExtensions, func(product extensionProduct) bool { return product.name == name }) {
			return false
		}
		seen[name] = true
		return true
	}
	for _, row := range products {
		name := extensionPlanString(row["product"])
		status := extensionPlanString(row["status"])
		version, valid := validateExtensionUpgradeRow(row, status)
		if !admit(name) || !valid || status == "changed" {
			return nil
		}
		entry := extensionUpgradePlanRow{Product: name, Status: status, Version: version}
		if raw := row["version"]; status == "failed" && len(raw) != 0 && raw.Kind() != 'n' {
			if raw.Kind() == '"' {
				entry.targetVersion = strconv.Quote(extensionPlanString(raw))
			} else {
				entry.targetVersion = string(raw)
			}
		}
		plan.Products = append(plan.Products, entry)
	}
	for _, row := range pending {
		entry := extensionUpgradePlanPending{
			Product: extensionPlanString(row["product"]), Version: extensionPlanString(row["version"]),
			Selected: extensionPlanString(row["selected"]),
		}
		if len(row) != 3 || !admit(entry.Product) || !validExtensionProtocolVersion(entry.Version) ||
			!validExtensionProtocolVersion(entry.Selected) {
			return nil
		}
		plan.Pending = append(plan.Pending, entry)
	}
	return &plan
}

func validateExtensionUpgradeRow(row map[string]jsontext.Value, status string) (string, bool) {
	for key, value := range row {
		switch key {
		case "product", "status", "version", "error", "details", "reason":
		case "hint", "message":
			if value.Kind() != '"' {
				return "", false
			}
		default:
			return "", false
		}
	}
	reason, hasReason := row["reason"]
	if hasReason != (status == "notChecked") || hasReason && extensionPlanString(reason) != "cliPinned" {
		return "", false
	}
	switch status {
	case "failed":
		var failure map[string]jsontext.Value
		return "", jsonv2.Unmarshal(row["error"], &failure, jsontext.AllowDuplicateNames(true)) == nil &&
			failure["code"].Kind() == '"' && failure["message"].Kind() == '"'
	case "changed", "unchanged", "skippedPinned", "notChecked":
		version := extensionPlanString(row["version"])
		return version, validExtensionProtocolVersion(version)
	default:
		return "", false
	}
}

func extensionPlanString(value jsontext.Value) string {
	var decoded string
	if value.Kind() != '"' || jsonv2.Unmarshal(value, &decoded) != nil {
		return ""
	}
	return decoded
}

func validExtensionProtocolVersion(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '+':
		default:
			return false
		}
	}
	return true
}

type extensionUpgradeApplyReport struct {
	Products []extensionUpgradeApplyRow `json:"products"`
}

type extensionUpgradeApplyRow struct {
	Product string                       `json:"product"`
	Status  string                       `json:"status"`
	Version string                       `json:"version,omitempty"`
	Details *localExtensionInstallReport `json:"details,omitempty"`
	Error   *extensionUpgradePlanError   `json:"error,omitempty"`
}

type prefetchedExtensionUpgrade struct {
	archive     release.PrefetchedExtensionArchive
	predecessor *install.ExtensionUpgradePredecessor
}

func (app application) prefetchExtensionUpgrades(ctx context.Context, prefix string, pending []extensionUpgradePlanPending) map[string]prefetchedExtensionUpgrade {
	if len(pending) < 2 || ctx.Err() != nil {
		return nil
	}
	var requests []release.ExtensionArchiveRequest
	var predecessors []*install.ExtensionUpgradePredecessor
	for _, row := range pending {
		request, predecessor := install.InspectExtensionUpgradePrefetch(prefix, row.Product, row.Version, row.Selected)
		if predecessor != nil {
			requests = append(requests, request)
			predecessors = append(predecessors, predecessor)
		}
	}
	if len(requests) < 2 || ctx.Err() != nil {
		return nil
	}
	acquire := app.extensionAcquire
	if acquire == nil {
		acquire = defaultPublishedExtensionSource().AcquireExtension
	}
	archives := release.PrefetchExtensionArchives(ctx, acquire, requests)
	results := make(map[string]prefetchedExtensionUpgrade, len(archives))
	for i, archive := range archives {
		results[requests[i].Product] = prefetchedExtensionUpgrade{archive: archive, predecessor: predecessors[i]}
	}
	return results
}

func (app application) applyExtensionUpgradePlan(ctx context.Context, prefix string, pending []extensionUpgradePlanPending, progress io.Writer) (extensionUpgradeApplyReport, int) {
	report := extensionUpgradeApplyReport{Products: make([]extensionUpgradeApplyRow, 0, len(pending))}
	status := 0
	prefetched := app.prefetchExtensionUpgrades(ctx, prefix, pending)
	for _, row := range pending {
		cached, buffered := prefetched[row.Product]
		delete(prefetched, row.Product)
		sender := &extensionProgressSender{output: progress, product: row.Product}
		applied, _, err := app.applyInstalledExtensionUpgrade(ctx, prefix, row, cached, buffered, sender, sender.filtered(false), nil)
		if err != nil {
			status = 1
		}
		report.Products = append(report.Products, applied)
	}
	return report, status
}

// applyInstalledExtensionUpgrade upgrades one installed product. With a
// deferred slot, an admitted Remote restart is stored there instead of run,
// and a successful row's final progress line is returned unsent so it can
// follow that restart (complete.rs held_settle). observe is the caller's:
// a whole plan hands one that drops the replay of a download it already
// showed while that download ran.
func (app application) applyInstalledExtensionUpgrade(ctx context.Context, prefix string, row extensionUpgradePlanPending,
	cached prefetchedExtensionUpgrade, buffered bool, sender *extensionProgressSender, observe func(release.NativeProgress),
	deferred *func() string,
) (extensionUpgradeApplyRow, func(), error) {
	acquire := app.publishedExtensionAcquirer()
	if buffered {
		acquire = cached.archive.Acquire
	}
	var result install.PublishedExtensionUpgrade
	err := cached.archive.Err
	if err == nil {
		hooks := app.remoteUpgradeHooks()
		hooks.Deferred = deferred
		result, err = install.UpgradeSelectedPublishedExtension(ctx, row.Product, prefix, row.Version, row.Selected,
			Version, acquire, hooks, observe, cached.predecessor)
	}
	applied := extensionUpgradeApplyRow{Product: row.Product, Status: "unchanged"}
	var warning bool
	if err != nil {
		applied.Status = "failed"
		applied.Error = extensionUpgradeApplyError(row.Product, err, result.RestartHint)
	} else {
		applied.Version = result.Version
		if result.Changed {
			applied.Status = "changed"
		}
		details := localExtensionInstallReport{
			product: row.Product, executable: result.Executable, version: result.Version, upgrade: true, changed: result.Changed,
			publication: app.refreshExtensionSkills(prefix, row.Product, result.LocalExtensionInstallation), restartHint: result.RestartHint,
		}
		warning = details.publication.warning != nil
		if result.Changed {
			if hint := extensionUpgradeRestartHint(row.Product, result.Version); hint != "" {
				details.restartHint = hint
			}
		}
		applied.Details = &details
	}
	if err == nil && deferred != nil && *deferred != nil {
		return applied, func() { sender.settle(false, warning) }, nil
	}
	sender.settle(err != nil, warning)
	return applied, nil, err
}

func extensionUpgradeRestartHint(product, version string) string {
	switch product {
	case "ops":
		return fmt.Sprintf("If an Ops board is open, restart it to use ops %s.", version)
	case "page":
		return fmt.Sprintf("If tmt page serve is running, restart it to use page %s.", version)
	default:
		return ""
	}
}

func extensionUpgradeApplyError(product string, err error, restartHint string) *extensionUpgradePlanError {
	failure := describeExtensionUpgradeApplyError(product, err)
	failure.Suggestion = appendRemoteRestartHint(failure.Suggestion, restartHint)
	return failure
}

// extensionUpdateInterrupted is native's upgrade checkpoint
// (list_upgrade.rs :148, extension_install_command.rs interruptible) as its
// failure() publishes it (:211-219): the sentence with the Inspect suffix.
// The command name is the caller's family: the worker documents name "tmt"
// throughout, the entry names flavor.Binary.
func extensionUpdateInterrupted(binary string) string {
	return "Extension update interrupted before activation. Inspect with: " + binary + " extension ls"
}

func describeExtensionUpgradeApplyError(product string, err error) *extensionUpgradePlanError {
	const inspect = " Inspect with: tmt extension ls"
	var conflict *install.LocalExtensionSlotConflict
	var required *install.LocalExtensionCLIRequired
	// Native failure() names one exact repair command for a release that
	// fails verification, in a whole plan's rows too.
	if repair := extensionRepairRequired(err); repair != nil {
		return &extensionUpgradePlanError{Code: repair.Code, Message: repair.Message}
	}
	switch {
	case errors.Is(err, context.Canceled):
		return &extensionUpgradePlanError{Code: "EXTENSION_UPGRADE_FAILED", Message: extensionUpdateInterrupted("tmt")}
	case errors.Is(err, install.ErrExtensionUpgradePlanChanged):
		return &extensionUpgradePlanError{Code: "EXTENSION_UPGRADE_PLAN_INVALID", Message: fmt.Sprintf(
			"The %s installation changed after the upgrade preview. No new release was activated; run tmt upgrade again.", product)}
	case errors.Is(err, install.ErrExtensionNotInstalled):
		return &extensionUpgradePlanError{Code: "EXTENSION_INSTALLATION_INVALID", Message: "No such file or directory (os error 2)" + inspect}
	case errors.As(err, &conflict):
		return &extensionUpgradePlanError{Code: "EXTENSION_INSTALLATION_INVALID", Message: err.Error() + inspect}
	case errors.As(err, &required):
		return &extensionUpgradePlanError{Code: "EXTENSION_UPGRADE_FAILED", Message: err.Error(), Suggestion: "tmt upgrade"}
	default:
		return &extensionUpgradePlanError{Code: releaseFailureCode("EXTENSION_UPGRADE_FAILED", err), Message: err.Error() + inspect}
	}
}
