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
	"runtime"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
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
	// A verified predecessor replaces the ordinary missing-page offer. If
	// publication already succeeded, finish that same release without fetching.
	old, oldErr := install.PreviousPageExtension(prefix)
	i := slices.IndexFunc(entries, func(e extensionUpgradeInventoryEntry) bool { return e.product == "page" })
	if i >= 0 && (oldErr != nil || !old.Missing) {
		page := entries[i].installed
		entries = slices.Delete(entries, i, i+1)
		switch {
		case oldErr != nil:
			result.missing = append(result.missing, failedPageReplacement(oldErr.Error()))
		case old.Pinned == nil:
			result.missing = append(result.missing, pageReplacementOffer(ctx, old, page, missing))
		}
	}
	discoverExtensionUpgradeEntries(ctx, entries, latest, missing)
	installed := installedExtensionPlan(entries, true)
	if old.Pinned != nil {
		installed.Products = append(installed.Products, extensionUpgradePlanRow{Product: "page", Status: "skippedPinned",
			Version: *old.Version, Message: "colab " + *old.Pinned + " is pinned. Its installation was left unchanged."})
	}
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
		if product == "page" && entry.installed.Missing && errors.Is(err, release.ErrNativePointerMissing) {
			row = unpublishedPageOffer("", release.NativeAlpha)
		} else if err != nil {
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

const pagesUnpublished = "Pages is not available yet. Run tmt upgrade after release."
const colabContinues = "Pages is not available yet. Colab stays until you upgrade after release."

func unpublishedPageOffer(previous string, channel release.NativeChannel) map[string]any {
	row := map[string]any{"product": "page", "action": "install", "channel": string(channel), "status": "unpublished", "selected": false, "message": pagesUnpublished, "hint": "tmt upgrade"}
	if previous != "" {
		row["action"], row["previous"], row["message"] = "replace", previous, colabContinues
	}
	return row
}

func failedPageReplacement(message string) map[string]any {
	return map[string]any{"product": "page", "action": "install", "status": "failed", "selected": false, "message": message, "hint": "tmt upgrade"}
}

func pageReplacementOffer(ctx context.Context, old, page install.ExtensionInstallation, latest extensionLatestVersion) map[string]any {
	channel := release.NativeChannel(*old.Channel)
	if channel != release.NativeAlpha && channel != release.NativeStable {
		return failedPageReplacement("The former installation needs a published channel before it can be replaced.")
	}
	row := map[string]any{"product": "page", "previous": *old.Version, "channel": string(channel), "status": "pending", "selected": true, "hint": "tmt upgrade"}
	if page.Missing {
		version, err := latest(ctx, "page", channel)
		if errors.Is(err, release.ErrNativePointerMissing) {
			return unpublishedPageOffer(*old.Version, channel)
		}
		if err != nil {
			return failedPageReplacement(err.Error())
		}
		row["action"], row["version"] = "replace", version
	} else {
		if page.Version == nil || page.Pinned != nil || *page.Channel != string(channel) {
			return failedPageReplacement("Check the existing page installation and channel. Both commands were left unchanged.")
		}
		row["action"], row["version"] = "resume", *page.Version
	}
	return row
}

func (p *completeExtensionUpgradePlan) frozenMissingVersion(_ context.Context, product string, _ release.NativeChannel) (string, error) {
	for _, row := range p.missing {
		if product == "page" && row["product"] == product && row["status"] == "unpublished" {
			return "", release.ErrNativePointerMissing
		}
		if row["product"] == product && (row["action"] == "install" || row["action"] == "replace") && row["status"] == "pending" {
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
	approved *completeExtensionUpgradePlan) ([]orderedDocument, bool, error) {
	if flavor.Trial {
		return nil, false, install.ErrTrialInstallation
	}
	rows := orderedCompleteOffers(approved.providers, approved.wire["providers"], "provider",
		"provider", "status", "selected", "skills", "hooks", "message", "hint")
	if !slices.ContainsFunc(rows, func(row orderedDocument) bool { return row.get("selected") == true }) {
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

func failedCompleteProvider(row orderedDocument, message string) orderedDocument {
	return orderedDocument{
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
		case "product", "action", "version", "channel", "previous", "status", "selected", "hint", "message":
		default:
			return false
		}
	}
	product, _ := row["product"].(string)
	if row["status"] == "unpublished" {
		previous, _ := row["previous"].(string)
		channel, _ := row["channel"].(string)
		if previous == "" && channel != "alpha" || previous != "" && (!validExtensionProtocolVersion(previous) || channel != "alpha" && channel != "stable") {
			return false
		}
		return maps.Equal(row, unpublishedPageOffer(previous, release.NativeChannel(channel)))
	}
	if row["action"] == "replace" || row["action"] == "resume" {
		previous, _ := row["previous"].(string)
		version, _ := row["version"].(string)
		return product == "page" && row["status"] == "pending" && validExtensionProtocolVersion(previous) &&
			validExtensionProtocolVersion(version) && (row["channel"] == "alpha" || row["channel"] == "stable")
	}
	if _, ok := row["previous"]; ok {
		return false
	}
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
			return equalCompleteScopeFields(a, b, "product", "action", "version", "status", "previous", "channel")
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

// completeApplyItem is complete.rs Item: an installed product to upgrade or
// an approved missing row.
type completeApplyItem struct {
	product string
	upgrade *extensionUpgradePlanPending
	offer   orderedDocument
}

// changes: whether applying this item may change its product.
func (item completeApplyItem) changes() bool {
	return item.upgrade != nil || item.offer.get("status") == "pending" && item.offer.get("selected") == true
}

// completeApplyRun is complete.rs Run: every item settles into its own row,
// an item waits only for a dependency in the same plan (Page for Remote),
// and the one deferred Remote restart runs after every item.
type completeApplyRun struct {
	app              application
	ctx              context.Context
	cancel           context.CancelFunc
	root             home.Root
	userHome, prefix string
	items            []completeApplyItem
	rows             []orderedDocument
	settled          []bool
	held             []int
	prefetched       map[int]prefetchedExtensionUpgrade
	senders          []*extensionProgressSender
	interrupted      bool
	// The per-item effects, as complete.rs Steps: tests replace the network
	// and the activation.
	prefetch func(item completeApplyItem) (release.ExtensionArchiveRequest, *install.ExtensionUpgradePredecessor, bool)
	download func(requests []release.ExtensionArchiveRequest, observe func(int, release.NativeProgress),
		ready func(int, release.PrefetchedExtensionArchive))
	upgrade func(row extensionUpgradePlanPending, cached prefetchedExtensionUpgrade, buffered bool,
		sender *extensionProgressSender, observe func(release.NativeProgress), deferred *func() string) (extensionUpgradeApplyRow, func(), error)
	install func(product, version string, fresh bool, installed install.ExtensionInstallation,
		cached prefetchedExtensionUpgrade, buffered bool, observe func(release.NativeProgress)) (map[string]any, bool, bool, error)

	restart       func() string
	remote        extensionUpgradeApplyRow
	remoteRow     int
	remoteFailure *extensionUpgradePlanError
	settleRemote  func()
}

func (app application) newCompleteApplyRun(ctx context.Context, cancel context.CancelFunc, root home.Root, userHome, prefix string,
	plan *completeExtensionUpgradePlan, progress io.Writer) *completeApplyRun {
	run := &completeApplyRun{app: app, ctx: ctx, cancel: cancel, root: root, userHome: userHome, prefix: prefix}
	// The download each item can take ahead of its activation (complete.rs
	// Item::prefetch): an installed product still at its approved version,
	// or a selected install of a product that is still missing.
	run.prefetch = func(item completeApplyItem) (release.ExtensionArchiveRequest, *install.ExtensionUpgradePredecessor, bool) {
		if item.upgrade != nil {
			request, predecessor := install.InspectExtensionUpgradePrefetch(prefix, item.product, item.upgrade.Version, item.upgrade.Selected)
			return request, predecessor, predecessor != nil
		}
		target, supported := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
		version, _ := item.offer.get("version").(string)
		if flavor.Trial || !supported || !item.changes() || item.offer.get("action") != "install" ||
			!install.ReadExtensionInstallation(prefix, item.product, Version).Missing {
			return release.ExtensionArchiveRequest{}, nil, false
		}
		return release.ExtensionArchiveRequest{Product: item.product, Version: version, Target: target, Channel: release.NativeAlpha}, nil, true
	}
	run.download = func(requests []release.ExtensionArchiveRequest, observe func(int, release.NativeProgress),
		ready func(int, release.PrefetchedExtensionArchive)) {
		release.PrefetchExtensionArchivesEach(ctx, app.publishedExtensionAcquirer(), requests, observe, ready)
	}
	run.upgrade = func(row extensionUpgradePlanPending, cached prefetchedExtensionUpgrade, buffered bool,
		sender *extensionProgressSender, observe func(release.NativeProgress), deferred *func() string) (extensionUpgradeApplyRow, func(), error) {
		return app.applyInstalledExtensionUpgrade(ctx, prefix, row, cached, buffered, sender, observe, deferred)
	}
	run.install = func(product, version string, fresh bool, installed install.ExtensionInstallation,
		cached prefetchedExtensionUpgrade, buffered bool, observe func(release.NativeProgress)) (map[string]any, bool, bool, error) {
		acquire := app.publishedExtensionAcquirer()
		if buffered {
			if cached.archive.Err != nil {
				return nil, false, false, cached.archive.Err
			}
			acquire = cached.archive.Acquire
		}
		return app.applyCompleteProductOffer(ctx, root, userHome, prefix, product, version, fresh, installed, acquire, observe)
	}
	for i := range plan.installed.Pending {
		run.items = append(run.items, completeApplyItem{product: plan.installed.Pending[i].Product, upgrade: &plan.installed.Pending[i]})
	}
	for _, offer := range orderedCompleteOffers(plan.missing, plan.wire["missing"], "product",
		"product", "action", "version", "channel", "previous", "status", "selected", "message", "hint") {
		product, _ := offer.get("product").(string)
		run.items = append(run.items, completeApplyItem{product: product, offer: offer})
	}
	run.rows = make([]orderedDocument, len(run.items))
	run.settled = make([]bool, len(run.items))
	run.prefetched = make(map[int]prefetchedExtensionUpgrade)
	var output io.Writer
	if progress != nil {
		output = &lockedProgressWriter{output: progress}
	}
	for _, item := range run.items {
		run.senders = append(run.senders, &extensionProgressSender{output: output, product: item.product})
	}
	return run
}

// ready applies an item now, or holds it while a dependency in this plan is
// unsettled, then applies every held item that no longer waits.
func (r *completeApplyRun) ready(index int) {
	if r.waits(index) {
		r.held = append(r.held, index)
		return
	}
	r.apply(index)
	for {
		position := slices.IndexFunc(r.held, func(held int) bool { return !r.waits(held) })
		if position < 0 {
			return
		}
		held := r.held[position]
		r.held = slices.Delete(r.held, position, position+1)
		r.apply(held)
	}
}

func (r *completeApplyRun) waits(index int) bool {
	if r.items[index].product != "page" {
		return false
	}
	for other, item := range r.items {
		if item.product == "remote" && item.changes() && !r.settled[other] {
			return true
		}
	}
	return false
}

func (r *completeApplyRun) apply(index int) {
	if item := r.items[index]; item.upgrade != nil {
		r.rows[index] = r.applyUpgrade(index, *item.upgrade)
	} else {
		r.rows[index] = r.applyOffer(index, item.offer)
	}
	// A block that showed a download but ended without a final line closes
	// as stopped, unless its line is held for the restart.
	if status := r.rows[index].get("status"); status != "changed" && status != "unchanged" &&
		(r.settleRemote == nil || r.remoteRow != index) {
		r.senders[index].closeOpen()
	}
	r.settled[index] = true
}

func (r *completeApplyRun) applyUpgrade(index int, row extensionUpgradePlanPending) orderedDocument {
	// An interrupt inside an earlier installer stops this item too
	// (complete.rs Run::apply: `self.interrupted |= checkpoint()`).
	r.interrupted = r.interrupted || r.ctx.Err() != nil
	if r.interrupted {
		return skippedCompleteProduct(row.Product, "Upgrade interrupted; no later item was changed.")
	}
	cached, buffered := r.prefetched[index]
	delete(r.prefetched, index)
	var deferred func() string
	// A download shown while it ran is not replayed by the activation
	// (complete.rs Run::apply, `streamed`): the step gets a filtered observer.
	sender := r.senders[index]
	applied, settle, err := r.upgrade(row, cached, buffered, sender, sender.filtered(buffered), &deferred)
	if deferred != nil {
		r.restart, r.remote, r.remoteRow, r.settleRemote = deferred, applied, index, settle
	}
	if err == nil {
		return completeInstalledUpgradeOutcome(applied)
	}
	r.interrupted = errors.Is(err, context.Canceled)
	failure := applied.Error
	var conflict *install.LocalExtensionSlotConflict
	if errors.As(err, &conflict) && install.FrozenExtensionPredecessorChanged(r.prefix, row.Product, row.Version) {
		failure = extensionUpgradeApplyError(row.Product, install.ErrExtensionUpgradePlanChanged, "")
	}
	if r.interrupted {
		r.cancel()
		failure.Message = extensionUpdateInterrupted("tmt")
	}
	if deferred != nil {
		r.remoteFailure = failure
	}
	return orderedDocument{
		{"product", row.Product}, {"status", applied.Status}, {"error", failure}, {"interrupted", r.interrupted},
	}
}

func (r *completeApplyRun) applyOffer(index int, row orderedDocument) orderedDocument {
	if row.get("status") != "pending" {
		return row
	}
	if row.get("selected") != true {
		row.requireConsent()
		return row
	}
	product := row.get("product").(string)
	r.interrupted = r.interrupted || r.ctx.Err() != nil
	if r.interrupted {
		return skippedCompleteProduct(product, "Upgrade interrupted; no later item was changed.")
	}
	if product == "page" && install.ReadExtensionInstallation(r.prefix, "remote", Version).Version == nil {
		return skippedCompleteProduct(product, "The page extension requires Remote. Remote is not ready.")
	}
	if action := row.get("action"); action == "replace" || action == "resume" {
		sender := r.senders[index]
		err := install.ReplacePageExtension(r.ctx, r.root, r.prefix, Version, row.get("previous").(string),
			row.get("version").(string), release.NativeChannel(row.get("channel").(string)), action == "resume",
			r.app.publishedExtensionAcquirer(), sender.filtered(false))
		sender.settle(err != nil, false)
		if err != nil {
			r.interrupted = r.ctx.Err() != nil
			return skippedCompleteProduct(product, err.Error()+" Run tmt upgrade again.")
		}
		return orderedDocument{{"product", product}, {"version", row.get("version")}, {"status", "changed"},
			{"details", orderedDocument{{"restartHint", "If the previous service is running, run tmt page stop, then tmt page serve --background."}}}}
	}
	installed := install.ReadExtensionInstallation(r.prefix, product, Version)
	version := row.get("version").(string)
	fresh := row.get("action") == "install"
	if fresh && !installed.Missing || !fresh && (installed.Version == nil || *installed.Version != version || installed.Pinned != nil) {
		row.set("status", "failed")
		return row.set("message", "Installation changed after approval; run tmt upgrade again.")
	}

	sender := r.senders[index]
	cached, buffered := r.prefetched[index]
	delete(r.prefetched, index)
	details, changed, warning, err := r.install(product, version, fresh, installed, cached, buffered, sender.filtered(buffered))
	sender.settle(err != nil, warning)
	if err != nil {
		r.interrupted = errors.Is(err, context.Canceled) || r.ctx.Err() != nil
		return orderedDocument{
			{"product", product}, {"status", "failed"},
			{"error", completeProductApplyError(err, fresh)},
			{"interrupted", r.interrupted},
		}
	}
	status := "unchanged"
	if changed {
		status = "changed"
	}
	row.set("status", status)
	return row.set("details", orderedCompleteInstallDetails(details))
}

// settle downloads every item it can at once and activates each one, on this
// goroutine, as soon as its own download is ready, subject to the hold; what
// has no download follows in plan order; then the deferred restart runs.
func (r *completeApplyRun) settle() {
	var requests []release.ExtensionArchiveRequest
	var requested []int
	predecessors := make(map[int]*install.ExtensionUpgradePredecessor)
	if !r.interrupted && r.ctx.Err() == nil {
		for index, item := range r.items {
			if request, predecessor, ok := r.prefetch(item); ok {
				requests, requested = append(requests, request), append(requested, index)
				predecessors[index] = predecessor
			}
		}
	}
	if len(requests) != 0 {
		r.download(requests, func(request int, progress release.NativeProgress) {
			r.senders[requested[request]].observe(progress)
		}, func(request int, archive release.PrefetchedExtensionArchive) {
			index := requested[request]
			r.prefetched[index] = prefetchedExtensionUpgrade{archive: archive, predecessor: predecessors[index]}
			r.ready(index)
		})
	}
	for index := range r.items {
		if !r.settled[index] && !slices.Contains(r.held, index) {
			r.ready(index)
		}
	}
	for len(r.held) != 0 {
		held := r.held[len(r.held)-1]
		r.held = r.held[:len(r.held)-1]
		r.apply(held)
	}
	r.runRestart()
}

// runRestart runs the one deferred Remote restart, also when a later item
// failed or was interrupted, and reports its hint on the Remote row; Remote's
// final progress line follows it.
func (r *completeApplyRun) runRestart() {
	if r.restart == nil {
		return
	}
	if hint := r.restart(); hint != "" {
		if r.remoteFailure != nil {
			r.remoteFailure.Suggestion = appendRemoteRestartHint(r.remoteFailure.Suggestion, hint)
		} else if r.remote.Details != nil {
			r.remote.Details.restartHint = hint
			r.rows[r.remoteRow] = completeInstalledUpgradeOutcome(r.remote)
		}
	}
	if r.settleRemote != nil {
		r.settleRemote()
	}
}

func completeProductApplyError(err error, fresh bool) extensionUpgradePlanError {
	// Native failure() names one exact repair command for a release that
	// fails verification, in a whole plan's rows too.
	if repair := extensionRepairRequired(err); repair != nil {
		return extensionUpgradePlanError{Code: repair.Code, Message: repair.Message}
	}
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

func skippedCompleteProduct(product, message string) orderedDocument {
	return orderedDocument{{"product", product}, {"status", "failed"}, {"message", message}, {"hint", "tmt upgrade"}}
}

func (app application) applyCompleteProductOffer(ctx context.Context, root home.Root, userHome, prefix, product, version string,
	fresh bool, installed install.ExtensionInstallation, acquire release.ExtensionArchiveAcquirer,
	observe func(release.NativeProgress)) (map[string]any, bool, bool, error) {
	selected := installed.SelectedRelease()
	if fresh {
		var err error
		selected, err = install.InstallApprovedMissingExtension(ctx, product, prefix, version, Version, acquire, observe)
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
			latest = publishedReleaseSource().LatestExtensionVersion
		}
		plan := prepareCompleteExtensionProducts(ctx, root, prefix, false, approved, latest)
		plan.providers = prepareCompleteExtensionProviders(root, prefix)
		wire, err = encodeCompleteExtensionUpgradePlan(plan)
	} else {
		userHome, homeErr := processHome()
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
	Products    []any             `json:"products"`
	Providers   []orderedDocument `json:"providers"`
	Interrupted bool              `json:"interrupted"`
}

func (result completeExtensionApplyResult) exitStatus() int {
	if result.Interrupted {
		return 130
	}
	if slices.ContainsFunc(result.Products, func(row any) bool { return completeProductField(row, "status") == "failed" }) ||
		slices.ContainsFunc(result.Providers, func(row orderedDocument) bool { return row.get("status") == "failed" }) {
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
	run := app.newCompleteApplyRun(ctx, cancel, root, userHome, prefix, plan, progress)
	run.interrupted = interrupted
	run.settle()
	for _, row := range run.rows {
		products = append(products, row)
	}
	return completeExtensionApplyResult{Products: products, Providers: providers, Interrupted: run.interrupted || ctx.Err() != nil}, nil
}

func completeInstalledUpgradeOutcome(applied extensionUpgradeApplyRow) orderedDocument {
	row := orderedDocument{{"product", applied.Product}, {"status", applied.Status}, {"version", applied.Version}}
	if applied.Details != nil {
		row = row.set("details", orderedCompleteInstallDetails(applied.Details.reportDocument()))
	}
	return row
}

func orderedCompleteInstallDetails(details map[string]any) orderedDocument {
	row := orderCompleteFields(details, "extension", "installed", "changed", "version", "skippedPinned", "executable",
		"skills", "affects", "restartHint")
	if skills, ok := details["skills"].(map[string]any); ok {
		row.set("skills", orderedExtensionInstallSkills(skills))
	}
	return row
}
