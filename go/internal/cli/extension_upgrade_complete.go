package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

type completeExtensionUpgradePlan struct {
	installed      *extensionUpgradePlan
	failedVersions map[string]any
	missing        []map[string]any
	providers      []map[string]any
	wire           map[string]jsontext.Value // Original order and opaque diagnostics from an approved plan.
}

// prepareCompleteExtensionProducts combines the installed and missing offers
// from a single exact prefix inventory. Pinned and approved plans are offline.
func prepareCompleteExtensionProducts(ctx context.Context, root home.Root, prefix string, pinned bool,
	approved *completeExtensionUpgradePlan, latest extensionLatestVersion) *completeExtensionUpgradePlan {
	entries := readExtensionUpgradeInventory(prefix)
	result := &completeExtensionUpgradePlan{missing: []map[string]any{}, providers: []map[string]any{}}
	if pinned {
		installed := installedExtensionPlan(entries, false)
		result.installed = &installed
		return result
	}
	missing := latest
	if approved != nil {
		latest = installedFrozenExtensionTargets(approved.installed).discover
		missing = approved.frozenMissingVersion
	}
	discoverExtensionUpgradeEntries(ctx, entries, latest, missing)
	installed := installedExtensionPlan(entries, true)
	result.installed = &installed
	targets := extensionUpgradePlanTargets(result.installed)
	for _, entry := range entries {
		product := entry.product
		row := map[string]any{
			"product": product, "action": "install",
			"hint": "tmt extension install " + product + " --yes --prefix " + core.CommandWord(prefix),
		}
		var err error
		switch {
		case entry.installed.Missing:
			err = entry.err
			row["channel"], row["version"] = "alpha", entry.selected
		case targets[product].status == "unchanged":
			var current bool
			if releaseErr := entry.installed.WithActiveSkills(prefix, product, func(bundle []install.OwnedSkill) {
				current, err = install.OwnedSkillsCurrent(root, product, bundle)
			}); releaseErr != nil {
				err = errors.New(invalidExtensionPlanEntry(product, install.ExtensionInstallation{Detail: releaseErr.Error()}))
			}
			if current {
				continue
			}
			row["action"], row["version"] = "skills", *entry.installed.Version
		default:
			continue
		}
		if err != nil {
			delete(row, "version")
			delete(row, "channel")
			row["action"], row["status"], row["selected"], row["message"] = "install", "failed", false, err.Error()
		} else {
			row["status"], row["selected"] = "pending", true
		}
		result.missing = append(result.missing, row)
	}
	return result
}

func (p *completeExtensionUpgradePlan) frozenMissingVersion(_ context.Context, product string, _ release.NativeChannel) (string, error) {
	for _, row := range p.missing {
		if row["product"] == product && row["action"] == "install" && row["status"] == "pending" {
			return row["version"].(string), nil
		}
	}
	return "", errors.New("Installation changed after approval; run tmt upgrade again.")
}

// prepareCompleteExtensionProviders projects only frozen scope and diagnostics.
// It shares the setup planner's bounded readers and digest computation.
func prepareCompleteExtensionProviders(root home.Root, prefix string) []map[string]any {
	offers, err := install.ReadSetupUpgradeOffers(root, prefix)
	if err != nil {
		return []map[string]any{{"provider": "providers", "status": "needsApproval", "selected": false,
			"message": err.Error(), "hint": "tmt setup"}}
	}
	rows := make([]map[string]any, 0, len(offers))
	for _, offer := range offers {
		rows = append(rows, completeExtensionProviderRow(offer))
	}
	return rows
}

func completeExtensionProviderRow(offer install.SetupUpgradeOffer) map[string]any {
	pending := offer.Status == "pending"
	row := map[string]any{"provider": offer.Provider, "status": offer.Status, "selected": pending, "hint": offer.Hint}
	if pending {
		guidance := make([]any, 0, len(offer.Skills))
		for _, skill := range offer.Skills {
			guidance = append(guidance, map[string]any{"name": skill.Name, "path": skill.Path})
		}
		hooks := make([]any, 0, len(offer.Hooks))
		for _, hook := range offer.Hooks {
			var before any
			if hook.Before != nil {
				before = *hook.Before
			}
			hooks = append(hooks, map[string]any{"path": hook.Path, "launcher": hook.Launcher,
				"before": before, "after": hook.After, "events": hook.Events, "usage": hook.Usage})
		}
		row["skills"], row["hooks"] = guidance, hooks
	} else {
		row["message"] = offer.Message
	}
	return row
}

// applyCompleteProviderOffers follows guided/upgrade.rs::apply. An independent
// snapshot supplies every write plan before an approved scope is published.
func applyCompleteProviderOffers(ctx context.Context, root home.Root, prefix string,
	approved *completeExtensionUpgradePlan) ([]orderedCompleteObject, bool, error) {
	if flavor.Trial {
		return nil, false, install.ErrTrialInstallation
	}
	rows := orderedCompleteOffers(approved.providers, approved.wire["providers"], "provider",
		"provider", "status", "selected", "skills", "hooks", "message", "hint")
	if !slices.ContainsFunc(rows, func(row orderedCompleteObject) bool { return row.get("selected") == true }) {
		for _, row := range rows {
			row.requireConsent()
		}
		return rows, false, nil
	}
	current, err := install.ReadSetupUpgradePlans(root, prefix)
	if err != nil {
		for i, row := range rows {
			rows[i] = failedCompleteProvider(row, err.Error())
		}
		return rows, false, nil
	}

	interrupted := false
	for i, row := range rows {
		if row.get("selected") != true || row.get("status") != "pending" {
			row.requireConsent()
			continue
		}
		interrupted = interrupted || ctx.Err() != nil
		if interrupted {
			rows[i] = failedCompleteProvider(row, "Setup interrupted; no later provider was changed.")
			continue
		}
		index := slices.IndexFunc(current, func(plan install.SetupUpgradePlan) bool {
			return plan.Offer.Provider == row.get("provider")
		})
		if index < 0 || !equalCompleteScopeFields(approved.providers[i], completeExtensionProviderRow(current[index].Offer),
			"provider", "status", "skills", "hooks") {
			rows[i] = failedCompleteProvider(row, "Provider scope changed after approval; review setup again.")
			continue
		}
		frozen := current[index]
		current = slices.Delete(current, index, index+1)
		if err := frozen.Apply(ctx); err != nil {
			interrupted = errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
			rows[i] = failedCompleteProvider(row, err.Error())
			continue
		}
		row.set("status", "changed")
	}
	return rows, interrupted || ctx.Err() != nil, nil
}

func failedCompleteProvider(row orderedCompleteObject, message string) orderedCompleteObject {
	return orderedCompleteObject{
		{"provider", row.get("provider")}, {"status", "failed"}, {"selected", row.get("selected")},
		{"message", message}, {"hint", row.get("hint")},
	}
}

// decodeCompleteExtensionUpgradePlan follows upgrade_all/complete.rs::Plan::parse.
// The installed part keeps its legacy decoder and v2 adds bounded offer rows.
func decodeCompleteExtensionUpgradePlan(input []byte) *completeExtensionUpgradePlan {
	var raw map[string]jsontext.Value
	if len(input) == 0 || len(input) > extensionUpgradePlanLimit ||
		jsonv2.Unmarshal(input, &raw, jsontext.AllowDuplicateNames(true)) != nil || len(raw) != 4 ||
		!completePlanDepthAllowed(input) {
		return nil
	}
	installed := decodeExtensionUpgradePlan(raw["installed"])
	if installed == nil {
		return nil
	}
	var doc map[string]any
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.UseNumber()
	if decoder.Decode(&doc) != nil {
		return nil
	}
	if doc["version"] != json.Number("2") {
		return nil
	}
	normalizeCompleteScopeValue(doc)
	missing, ok := completePlanRows(doc["missing"], len(officialExtensions), "product", validCompleteMissingRow)
	if !ok {
		return nil
	}
	providers, ok := completePlanRows(doc["providers"], 16, "provider", validCompleteProviderRow)
	if !ok {
		return nil
	}
	failedVersions := make(map[string]any)
	// The installed decoder has already checked products and their rows.
	for _, value := range doc["installed"].(map[string]any)["products"].([]any) {
		row := value.(map[string]any)
		if row["status"] == "failed" && row["version"] != nil {
			failedVersions[row["product"].(string)] = row["version"]
		}
	}
	return &completeExtensionUpgradePlan{
		installed: installed, failedVersions: failedVersions, missing: missing, providers: providers, wire: raw,
	}
}

func completePlanRows(value any, limit int, key string, valid func(map[string]any) bool) ([]map[string]any, bool) {
	rows, ok := value.([]any)
	if !ok || len(rows) > limit {
		return nil, false
	}
	seen := make(map[string]bool, len(rows))
	result := make([]map[string]any, 0, len(rows))
	for _, value := range rows {
		row, ok := value.(map[string]any)
		name, named := row[key].(string)
		_, selected := row["selected"].(bool)
		_, hint := row["hint"].(string)
		if !ok || !named || seen[name] || !selected || !hint || !valid(row) {
			return nil, false
		}
		seen[name] = true
		result = append(result, row)
	}
	return result, true
}

func validCompleteMissingRow(row map[string]any) bool {
	for key := range row {
		switch key {
		case "product", "action", "version", "channel", "status", "selected", "hint", "message":
		default:
			return false
		}
	}
	product, _ := row["product"].(string)
	if !slices.ContainsFunc(officialExtensions, func(candidate extensionProduct) bool { return candidate.name == product }) ||
		row["action"] != "install" && row["action"] != "skills" {
		return false
	}
	switch row["status"] {
	case "pending":
		version, _ := row["version"].(string)
		return validExtensionProtocolVersion(version) && (row["action"] == "skills" || row["channel"] == "alpha")
	case "failed":
		_, message := row["message"].(string)
		return message && row["selected"] == false
	default:
		return false
	}
}

func validCompleteProviderRow(row map[string]any) bool {
	for key := range row {
		switch key {
		case "provider", "status", "selected", "skills", "hooks", "hint", "message":
		default:
			return false
		}
	}
	switch row["status"] {
	case "pending":
		name, _ := row["provider"].(string)
		names := drivers.NativeExecutables()
		_, skills := row["skills"].([]any)
		_, hooks := row["hooks"].([]any)
		// Registry::find folds ASCII only. Duplicate names are tested separately
		// against the exact spelling, as in the native decoder.
		return skills && hooks && strings.IndexFunc(name, func(r rune) bool { return r > 127 }) == -1 &&
			slices.Contains(names[:], strings.ToLower(name))
	case "needsApproval", "skipped":
		_, message := row["message"].(string)
		return message && row["selected"] == false
	default:
		return false
	}
}

// serde_json rejects the 128th nested container even in a value later
// replaced by a duplicate key. Check the stream before using the decoded map.
func completePlanDepthAllowed(input []byte) bool {
	decoder := jsontext.NewDecoder(bytes.NewReader(input), jsontext.AllowDuplicateNames(true))
	for {
		if _, err := decoder.ReadToken(); err != nil || decoder.StackDepth() >= 128 {
			return false
		}
		if decoder.StackDepth() == 0 {
			return true
		}
	}
}

// Native enables serde_json arbitrary_precision. It preserves numeric
// spellings except negative integer zero and the exponent marker and sign.
func normalizeCompleteScopeValue(value any) any {
	switch value := value.(type) {
	case map[string]any:
		for key, field := range value {
			value[key] = normalizeCompleteScopeValue(field)
		}
	case []any:
		for i, field := range value {
			value[i] = normalizeCompleteScopeValue(field)
		}
	case json.Number:
		text := string(value)
		if text == "-0" {
			return json.Number("0")
		}
		if exponent := strings.IndexAny(text, "eE"); exponent >= 0 {
			tail := text[exponent+1:]
			if tail[0] != '+' && tail[0] != '-' {
				tail = "+" + tail
			}
			return json.Number(text[:exponent] + "e" + tail)
		}
	}
	return value
}

// sameScope follows native Plan::same_scope. Selection and diagnostic wording
// are presentation, while exact targets and provider scope are authorization.
func (p *completeExtensionUpgradePlan) sameScope(other *completeExtensionUpgradePlan) bool {
	return maps.EqualFunc(extensionUpgradePlanTargets(p.installed), extensionUpgradePlanTargets(other.installed),
		func(a, b extensionUpgradeTarget) bool {
			return a.status == b.status && a.selected == b.selected && (a.status == "failed" || a.version == b.version)
		}) &&
		maps.EqualFunc(p.failedVersions, other.failedVersions, reflect.DeepEqual) &&
		slices.EqualFunc(p.missing, other.missing, func(a, b map[string]any) bool {
			return equalCompleteScopeFields(a, b, "product", "action", "version", "status")
		}) &&
		slices.EqualFunc(p.providers, other.providers, func(a, b map[string]any) bool {
			return equalCompleteScopeFields(a, b, "provider", "status", "skills", "hooks")
		})
}

func equalCompleteScopeFields(a, b map[string]any, fields ...string) bool {
	for _, field := range fields {
		if !reflect.DeepEqual(a[field], b[field]) {
			return false
		}
	}
	return true
}

// applyCompleteProductOffers settles the missing/skill offer part of
// complete.rs::apply_with, after whole-plan approval and revalidation.
// The complete worker will own ordering relative to providers and installed upgrades.
func (app application) applyCompleteProductOffers(ctx context.Context, root home.Root, userHome, prefix string,
	plan *completeExtensionUpgradePlan, progress io.Writer) ([]orderedCompleteObject, bool, error) {
	if flavor.Trial {
		return nil, false, install.ErrTrialInstallation
	}
	offers := orderedCompleteOffers(plan.missing, plan.wire["missing"], "product",
		"product", "action", "version", "channel", "status", "selected", "message", "hint")
	interrupted := false
	for i, row := range offers {
		if row.get("status") != "pending" {
			continue
		}
		if row.get("selected") != true {
			row.requireConsent()
			continue
		}
		product := row.get("product").(string)
		interrupted = interrupted || ctx.Err() != nil
		if interrupted {
			offers[i] = skippedCompleteProduct(product, "Upgrade interrupted; no later item was changed.")
			continue
		}
		if product == "colab" && install.ReadExtensionInstallation(prefix, "remote", Version).Version == nil {
			offers[i] = skippedCompleteProduct(product, "Remote is not ready; Colab needs Remote.")
			continue
		}
		installed := install.ReadExtensionInstallation(prefix, product, Version)
		version := row.get("version").(string)
		fresh := row.get("action") == "install"
		if fresh && !installed.Missing || !fresh && (installed.Version == nil || *installed.Version != version || installed.Pinned != nil) {
			row.set("status", "failed")
			offers[i] = row.set("message", "Installation changed after approval; run tmt upgrade again.")
			continue
		}

		sender := extensionProgressSender{output: progress, product: product}
		var observe func(release.NativeProgress)
		if progress != nil {
			observe = sender.observe
		}
		details, changed, warning, err := app.applyCompleteProductOffer(ctx, root, userHome, prefix, product, version, fresh, installed, observe)
		sender.settle(err != nil, warning)
		if err != nil {
			interrupted = errors.Is(err, context.Canceled) || ctx.Err() != nil
			offers[i] = orderedCompleteObject{
				{"product", product}, {"status", "failed"},
				{"error", completeProductApplyError(err, fresh)},
				{"interrupted", interrupted},
			}
			continue
		}
		status := "unchanged"
		if changed {
			status = "changed"
		}
		row.set("status", status)
		offers[i] = row.set("details", orderedCompleteInstallDetails(details))
	}
	return offers, interrupted || ctx.Err() != nil, nil
}

func completeProductApplyError(err error, fresh bool) extensionUpgradePlanError {
	failure := extensionUpgradePlanError{Code: "EXTENSION_INSTALLATION_INVALID"}
	if fresh {
		failure.Code = "EXTENSION_INSTALL_FAILED"
	}
	var required *install.LocalExtensionCLIRequired
	switch {
	case errors.As(err, &required):
		failure.Message, failure.Suggestion = err.Error(), "tmt upgrade"
	case errors.Is(err, context.Canceled) && fresh:
		failure.Message = "Extension installation interrupted before activation. Inspect with: tmt extension ls"
	default:
		failure.Message = err.Error() + " Inspect with: tmt extension ls"
	}
	return failure
}

func skippedCompleteProduct(product, message string) orderedCompleteObject {
	return orderedCompleteObject{{"product", product}, {"status", "failed"}, {"message", message}, {"hint", "tmt upgrade"}}
}

func (app application) applyCompleteProductOffer(ctx context.Context, root home.Root, userHome, prefix, product, version string,
	fresh bool, installed install.ExtensionInstallation, observe func(release.NativeProgress)) (map[string]any, bool, bool, error) {
	selected := installed.SelectedRelease()
	if fresh {
		var err error
		selected, err = install.InstallApprovedMissingExtension(ctx, product, prefix, version, Version, app.publishedExtensionAcquirer(), observe)
		if err != nil {
			return nil, false, false, err
		}
	} else {
		var current bool
		var skillErr error
		if err := installed.WithActiveSkills(prefix, product, func(bundle []install.OwnedSkill) {
			current, skillErr = install.OwnedSkillsCurrent(root, product, bundle)
		}); err != nil {
			return nil, false, false, err
		}
		if skillErr != nil {
			return nil, false, false, skillErr
		}
		if current {
			details := localExtensionInstallReport{product: product, executable: selected.Executable, version: selected.Version}
			doc := details.installationDocument()
			doc["skills"] = map[string]any{"status": "current"}
			return doc, false, false, nil
		}
	}
	if err := ctx.Err(); err != nil && !selected.Changed {
		return nil, false, false, err
	}
	publication := settleExtensionSkills(prefix, product, root, userHome, selected, false)
	details := localExtensionInstallReport{product: product, executable: selected.Executable, version: selected.Version,
		changed: selected.Changed, publication: publication}
	return details.installationDocument(), selected.Changed, publication.warning != nil, nil
}

const completeExtensionUpgradeCapability = "{\"upgradePlan\":2}\n"

// runCompleteExtensionUpgradeWorker mirrors complete.rs::execute. The legacy
// worker remains the entry point when the caller does not request --complete.
func (app application) runCompleteExtensionUpgradeWorker(ctx context.Context, inv invocation, prefix string, stdout, stderr io.Writer) int {
	fail := func(code, message string) int {
		return publish(stdout, stderr, bindingFailure(code, message, 1), inv.json)
	}
	if inv.has("plan") {
		if _, err := io.WriteString(stderr, completeExtensionUpgradeCapability); err != nil {
			return fail("EXTENSION_UPGRADE_FAILED", err.Error()+" Inspect with: tmt extension ls")
		}
	}
	input, readErr := app.readExtensionUpgradeWorkerInput()
	approved := decodeCompleteExtensionUpgradePlan(input)
	if inv.has("yes") {
		if readErr != nil {
			return fail("EXTENSION_UPGRADE_FAILED", readErr.Error()+" Inspect with: tmt extension ls")
		}
		if approved == nil {
			return fail("EXTENSION_UPGRADE_PLAN_INVALID", "Invalid whole-upgrade plan; run tmt upgrade again.")
		}
	}

	root, failure := adapterRoot()
	if failure != nil {
		return publish(stdout, stderr, failure, inv.json)
	}
	var status int
	var wire []byte
	var err error
	if inv.has("plan") {
		latest := app.extensionLatest
		if approved == nil && latest == nil {
			latest = release.NewNativeSource().LatestExtensionVersion
		}
		plan := prepareCompleteExtensionProducts(ctx, root, prefix, false, approved, latest)
		plan.providers = prepareCompleteExtensionProviders(root, prefix)
		wire, err = encodeCompleteExtensionUpgradePlan(plan)
	} else {
		userHome, homeErr := invoke.UserHomeDir()
		if homeErr != nil {
			return fail("HOME_UNKNOWN", homeErr.Error())
		}
		var progress io.Writer
		if inv.has("progress") {
			progress = stderr
		}
		ctx, stop := interrupt.NotifyTermination(ctx)
		defer stop()
		var result completeExtensionApplyResult
		result, err = app.applyCompleteExtensionUpgradePlan(ctx, root, userHome, prefix, approved, progress)
		if err == nil {
			status = result.exitStatus()
			wire, err = jsonv2.Marshal(result)
		}
	}
	if err == nil {
		_, err = stdout.Write(append(wire, '\n'))
	}
	if err != nil {
		return fail("EXTENSION_UPGRADE_FAILED", err.Error()+" Inspect with: tmt extension ls")
	}
	return status
}

type completeExtensionApplyResult struct {
	Products    []any                   `json:"products"`
	Providers   []orderedCompleteObject `json:"providers"`
	Interrupted bool                    `json:"interrupted"`
}

func (result completeExtensionApplyResult) exitStatus() int {
	if result.Interrupted {
		return 130
	}
	if slices.ContainsFunc(result.Products, func(row any) bool { return completeProductField(row, "status") == "failed" }) ||
		slices.ContainsFunc(result.Providers, func(row orderedCompleteObject) bool { return row.get("status") == "failed" }) {
		return 1
	}
	return 0
}

func (app application) applyCompleteExtensionUpgradePlan(ctx context.Context, root home.Root, userHome, prefix string,
	plan *completeExtensionUpgradePlan, progress io.Writer) (completeExtensionApplyResult, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	products := plan.excludeMissingProducts(plan.orderedInstalledRows())
	providers, interrupted, err := applyCompleteProviderOffers(ctx, root, prefix, plan)
	if err != nil {
		return completeExtensionApplyResult{}, err
	}
	if interrupted {
		cancel()
	}
	prefetched := app.prefetchExtensionUpgrades(ctx, prefix, plan.installed.Pending)
	for _, row := range plan.installed.Pending {
		if ctx.Err() != nil {
			products = append(products, skippedCompleteProduct(row.Product, "Upgrade interrupted; no later item was changed."))
			continue
		}
		cached, buffered := prefetched[row.Product]
		delete(prefetched, row.Product)
		applied, err := app.applyInstalledExtensionUpgrade(ctx, prefix, row, cached, buffered, progress)
		outcome := orderedCompleteObject{{"product", row.Product}, {"status", applied.Status}}
		if err != nil {
			interrupted = errors.Is(err, context.Canceled)
			failure := applied.Error
			var conflict *install.LocalExtensionSlotConflict
			if errors.As(err, &conflict) && install.FrozenExtensionPredecessorChanged(prefix, row.Product, row.Version) {
				failure = extensionUpgradeApplyError(row.Product, install.ErrExtensionUpgradePlanChanged, "")
			}
			if interrupted {
				cancel()
				if errors.Is(err, context.Canceled) {
					failure.Message = "Extension update interrupted before activation. Inspect with: tmt extension ls"
				}
			}
			outcome = append(outcome, orderedCompleteField{"error", failure}, orderedCompleteField{"interrupted", interrupted})
		} else {
			outcome = append(outcome, orderedCompleteField{"version", applied.Version},
				orderedCompleteField{"details", orderedCompleteInstallDetails(applied.Details.(map[string]any))})
		}
		products = append(products, outcome)
	}
	missing, interrupted, err := app.applyCompleteProductOffers(ctx, root, userHome, prefix, plan, progress)
	if err != nil {
		return completeExtensionApplyResult{}, err
	}
	for _, row := range missing {
		products = append(products, row)
	}
	return completeExtensionApplyResult{Products: products, Providers: providers, Interrupted: interrupted}, nil
}

func orderedCompleteInstallDetails(details map[string]any) orderedCompleteObject {
	row := orderCompleteFields(details, "extension", "installed", "changed", "version", "skippedPinned", "executable",
		"skills", "affects", "restartHint")
	if skills, ok := details["skills"].(map[string]any); ok {
		fields := orderCompleteFields(skills, "status", "available", "published", "removed", "warning", "hint")
		if warning, ok := skills["warning"].(map[string]any); ok {
			fields.set("warning", orderCompleteFields(warning, "code", "message"))
		}
		row.set("skills", fields)
	}
	return row
}
