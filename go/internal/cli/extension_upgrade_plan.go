package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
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
	Hint    string                     `json:"hint,omitempty"`
	Message string                     `json:"message,omitempty"`
	Error   *extensionUpgradePlanError `json:"error,omitempty"`
}

type extensionUpgradePlanError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// runExtensionUpgradePlan implements the empty-input planning arm of native
// upgrade_all.rs::execute. The command always emits a JSON plan on success.
func (app application) runExtensionUpgradePlan(ctx context.Context, inv invocation, stdout, stderr io.Writer) int {
	fail := func(code, message string) int {
		return publish(stdout, stderr, bindingFailure(code, message, 1), inv.json)
	}
	if !inv.has("plan") {
		return fail("USAGE_ERROR", "Missing required option '--plan'.")
	}
	current, err := install.InspectNativeInstallation(app.hookFlusherExecutable)
	if err != nil {
		return fail("EXTENSION_INSTALLATION_INVALID", err.Error()+" Inspect with: tmt extension ls")
	}
	if app.stdin != nil {
		input, err := io.ReadAll(io.LimitReader(app.stdin, extensionUpgradePlanLimit+1))
		if err != nil || len(input) != 0 {
			return fail("EXTENSION_UPGRADE_PLAN_INVALID", "Invalid extension upgrade plan; run tmt upgrade again.")
		}
	}
	latest := app.extensionLatest
	if latest == nil {
		latest = release.NewNativeSource().LatestExtensionVersion
	}
	plan := planInstalledExtensionUpgrades(ctx, current.Prefix(), latest)
	encoder := json.NewEncoder(stdout)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(plan); err != nil {
		return publish(stdout, stderr, bindingFailure("EXTENSION_UPGRADE_FAILED", err.Error(), 1), false)
	}
	return 0
}

func planInstalledExtensionUpgrades(ctx context.Context, prefix string, latest extensionLatestVersion) extensionUpgradePlan {
	type entry struct {
		product   string
		installed install.ExtensionInstallation
		selected  string
		err       error
	}
	entries := make([]entry, 0, len(officialExtensions))
	for _, product := range officialExtensions {
		entries = append(entries, entry{product: product.name,
			installed: install.ReadExtensionInstallation(prefix, product.name, Version)})
	}

	// Native starts at most four per-product bounded index reads after the
	// inventory snapshot. Their completion order cannot affect the document.
	var discovery sync.WaitGroup
	for i := range entries {
		entry := &entries[i]
		if entry.installed.Version == nil || entry.installed.Pinned != nil {
			continue
		}
		discovery.Go(func() {
			channel := release.NativeChannel(*entry.installed.Channel)
			entry.selected, entry.err = latest(ctx, entry.product, channel)
		})
	}
	discovery.Wait()

	plan := extensionUpgradePlan{Products: []extensionUpgradePlanRow{}, Pending: []extensionUpgradePlanPending{}}
	for _, entry := range entries {
		if entry.installed.Missing {
			continue
		}
		row := extensionUpgradePlanRow{Product: entry.product}
		switch {
		case entry.installed.Version == nil:
			row.Status = "failed"
			row.Error = &extensionUpgradePlanError{"EXTENSION_INSTALLATION_INVALID", invalidExtensionPlanEntry(entry.product, entry.installed)}
		case entry.installed.Pinned != nil:
			row.Status = "skippedPinned"
			row.Version = *entry.installed.Version
			row.Hint = "tmt extension upgrade " + entry.product + " --unpin"
			row.Message = fmt.Sprintf("%s %s is pinned; nothing changed. Clear the pin with: %s", entry.product, row.Version, row.Hint)
		case entry.err != nil:
			row.Status = "failed"
			row.Error = &extensionUpgradePlanError{"EXTENSION_UPGRADE_FAILED", entry.err.Error() + " Inspect with: tmt extension ls"}
		case install.ExtensionVersionNewer(entry.selected, *entry.installed.Version):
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
