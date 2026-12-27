package cli

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

var defaultPublishedExtensionSource = publishedReleaseSource

func acquireDefaultPublishedExtension(ctx context.Context, product string, channel release.NativeChannel, exact, target string,
	observe func(release.NativeProgress), checks release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
	return defaultPublishedExtensionSource().AcquireExtension(ctx, product, channel, exact, target, observe, checks)
}

func (app application) publishedExtensionAcquirer() release.ExtensionArchiveAcquirer {
	if app.extensionAcquire != nil {
		return app.extensionAcquire
	}
	return acquireDefaultPublishedExtension
}

func (app application) remoteUpgradeHooks() *install.RemoteUpgradeHooks {
	runner := app.extensionRemoteRunner
	if runner == nil {
		runner = process.Runner{}
	}
	return &install.RemoteUpgradeHooks{Runner: runner, ResolveRoot: func() (home.Root, bool) {
		root, failure := adapterRoot()
		return root, failure == nil
	}}
}

func (app application) runExtensionInstall(ctx context.Context, inv invocation, stdout, stderr io.Writer) int {
	fail := func(code, message string, status int) int {
		return publish(stdout, stderr, bindingFailure(code, message, status), inv.json)
	}
	if flavor.Trial {
		return fail("NATIVE_INSTALL_TRIAL_REFUSED", install.ErrTrialInstallation.Error(), 1)
	}
	if !flavor.NativeCompatible && inv.has("skills") {
		return publish(stdout, stderr, isolatedSharedInstallFailure(), inv.json)
	}
	name := inv.operands[0]
	if !slices.ContainsFunc(officialExtensions, func(product extensionProduct) bool { return product.name == name }) {
		return fail("EXTENSION_UNKNOWN", fmt.Sprintf("Unknown extension '%s'. Official extensions: ops, remote, page, digest.", name), 1)
	}
	// Native installs its interrupt for every extension install
	// (extension_install_command.rs :248-250): Ctrl-C is noticed at the
	// next checkpoint and reported, not left to end the process.
	ctx, stop := interrupt.NotifyTermination(ctx)
	defer stop()
	repair := inv.has("repair")
	local := inv.has("archive") || inv.has("manifest")
	// An empty --to is native's to refuse after the question, in the
	// selection (install.rs passes it on), as extension upgrade's.
	if inv.has("to") && (repair || local) {
		return fail("USAGE_ERROR", "Select a valid exact published version with --to.", 1)
	}
	var channel release.NativeChannel
	if inv.has("channel") {
		channel = release.NativeChannel(strings.ToLower(inv.options["channel"]))
		if channel != release.NativeAlpha && channel != release.NativeStable {
			return fail("USAGE_ERROR", "Local extension installation requires the stable or alpha channel.", 1)
		}
	}
	prefix, failure := standaloneExtensionPrefix(inv, defaultInstallPrefix)
	if failure != nil {
		return publish(stdout, stderr, failure, inv.json)
	}
	if name == "page" && !repair {
		old, err := install.PreviousPageExtension(prefix)
		if err != nil {
			return fail("EXTENSION_INSTALLATION_INVALID", err.Error(), 1)
		}
		if !old.Missing {
			return fail("EXTENSION_INSTALL_FAILED", "Colab is already installed. "+pageReplacementHint(prefix), 1)
		}
	}
	var skillRoot home.Root
	var userHome string
	if inv.has("skills") {
		// Native refuses an explicit publication before anything activates
		// (extension_install_command.rs :339 refuse_split_roots), and its
		// global_dir is the path discovery: the default root's managed
		// move happens, or is refused, before the first write.
		var failure *output.Failure
		skillRoot, failure = app.activatedWorkerRoot(true, "INTERNAL_ERROR")
		if failure != nil {
			return publish(stdout, stderr, failure, inv.json)
		}
		var err error
		userHome, err = processHome()
		if err == nil {
			err = install.EnsureSkillPublicationRoots(skillRoot.Dir, userHome)
		}
		if err != nil {
			return fail("EXTENSION_SKILLS_FAILED", err.Error()+extensionInspectSuffix(), 1)
		}
	}
	question := "Install the verified " + name + " extension"
	if repair {
		question = "Repair the " + name + " extension; retain the damaged release"
	}
	accepted, failure := app.extensionWriteConsent(inv, stderr, question)
	if failure != nil {
		return publish(stdout, stderr, failure, inv.json)
	}
	if !accepted {
		return 0
	}
	// Native extension_install_command/install.rs refuses a platform with no
	// native artifact before it reads or writes the installation (#7273).
	if refusal := platformRefusal("EXTENSION_UNSUPPORTED"); refusal != nil && !repair {
		return publish(stdout, stderr, refusal, inv.json)
	}
	var result install.LocalExtensionInstallation
	var retained *string
	var err error
	code := "EXTENSION_INSTALL_FAILED"
	if repair {
		code = "EXTENSION_INSTALLATION_INVALID"
		var repaired install.ExtensionRepairResult
		if local {
			repaired, err = install.RepairLocalExtension(ctx, name, prefix, inv.options["archive"], inv.options["manifest"], Version)
		} else {
			repaired, err = install.RepairPublishedExtension(ctx, name, prefix, Version, app.publishedExtensionAcquirer())
		}
		result, retained = repaired.LocalExtensionInstallation, repaired.RetainedRelease
	} else if local {
		result, err = install.InstallLocalExtension(ctx, name, prefix, inv.options["archive"], inv.options["manifest"], channel, Version, app.remoteUpgradeHooks())
	} else {
		var selected *string
		if inv.has("to") {
			exact := inv.options["to"]
			selected = &exact
		}
		result, err = install.InstallPublishedExtension(ctx, name, prefix, selected, channel, Version, app.publishedExtensionAcquirer(), app.remoteUpgradeHooks())
	}
	if err != nil {
		if name == "page" && !repair && !local && !inv.has("to") && errors.Is(err, release.ErrNativePointerMissing) && install.ReadExtensionInstallation(prefix, name, Version).Missing {
			if inv.json {
				err = output.EncodeJSON(stdout, orderedDocument{{"extension", "page"}, {"installed", false}, {"changed", false}, {"status", "unpublished"}, {"message", pagesUnpublished}}, "")
			} else {
				err = clistyle.WriteHint(stdout, outputTerminal(stdout), pagesUnpublished)
			}
			if err != nil {
				return fail("EXTENSION_INSTALL_FAILED", err.Error(), 1)
			}
			return 0
		}
		return publish(stdout, stderr, extensionInstallFailure(code, result, err, repair), inv.json)
	}
	report := localExtensionInstallReport{product: name, executable: result.Executable, version: result.Version,
		skills: result.Skills, changed: result.Changed, repair: repair, retained: retained, restartHint: result.RestartHint}
	report.offer = firstExtensionInstallTmuxOffer(name, result.Fresh)
	if inv.has("skills") || !repair {
		report.retiredSquadHint = extensionRetiredSquadHint(name, prefix)
	}
	if inv.has("skills") {
		report.publication = settleExtensionSkills(prefix, name, skillRoot, userHome, result, false)
	} else if flavor.NativeCompatible && len(result.Skills) != 0 {
		report.hint = "Publish its agent skills with: " + flavor.Binary + " extension install " + name + " --skills --yes"
	}
	return publish(stdout, stderr, report, inv.json)
}

func firstExtensionInstallTmuxOffer(product string, fresh bool) string {
	if _, present := invoke.LookupEnv("TMUX"); fresh && product == "ops" && present {
		return "On tmux, Ops can add prefix keys: S opens the board, B opens it beside your pane, G goes back to it after a jump. See what would be written: " + flavor.Binary + " ops hotkeys install --print"
	}
	return ""
}

func standaloneExtensionPrefix(inv invocation, defaultPrefix func() (string, error)) (string, *output.Failure) {
	if !flavor.NativeCompatible {
		explicit := inv.options["prefix"]
		if explicit == "" {
			return "", bindingFailure("ISOLATED_EXTENSION_PREFIX_REQUIRED",
				"Choose an explicit --prefix outside the native installation.", 1)
		}
		native, err := defaultPrefix()
		if err != nil {
			return "", bindingFailure("ISOLATED_EXTENSION_PREFIX_REFUSED", err.Error(), 1)
		}
		prefix, err := install.IsolatedExtensionPrefix(explicit, native)
		if err != nil {
			return "", bindingFailure("ISOLATED_EXTENSION_PREFIX_REFUSED", err.Error(), 1)
		}
		return prefix, nil
	}
	if inv.has("prefix") {
		return inv.options["prefix"], nil
	}
	prefix, err := defaultPrefix()
	if err != nil {
		return "", bindingFailure("EXTENSION_INSTALL_FAILED", err.Error(), 1)
	}
	return prefix, nil
}

// extensionRepairRequired is native extension_install_command.rs failure()
// (:199-210) for a RepairRequired cause: one exact repair command, no
// 'Inspect with:'.
func extensionRepairRequired(err error) *output.Failure {
	required := install.RepairRequiredFrom(err)
	if required == nil {
		return nil
	}
	command := extensionCommand(extensionRepairArgv(required.Product, required.Prefix, required.RequiresArchive))
	return bindingFailure("EXTENSION_REPAIR_REQUIRED", fmt.Sprintf(
		"Managed %s release %s failed verification: %s No files were changed. Repair this release with: %s",
		required.Product, required.Version, required.Detail, command), 1)
}

func extensionInstallFailure(code string, result install.LocalExtensionInstallation, err error, repair bool) *output.Failure {
	var required *install.LocalExtensionCLIRequired
	if errors.As(err, &required) {
		failure := bindingFailure(code, err.Error(), 1)
		failure.Suggestion = flavor.Binary + " upgrade"
		return failure
	}
	if failure := extensionRepairRequired(err); failure != nil {
		return failure
	}
	status, message := 1, err.Error()
	if errors.Is(err, context.Canceled) {
		// Native's checkpoint sentence (extension_install_command.rs
		// :248-256; install.rs :50, repair.rs :17), not the context's.
		status, message = 130, "Extension installation interrupted before activation."
		if repair {
			message = "Extension repair interrupted before activation."
		}
	}
	var occupied *install.LocalExtensionSlotConflict
	if result.Executable == "" && errors.As(err, &occupied) {
		code = "EXTENSION_INSTALLATION_INVALID"
	}
	code = releaseFailureCode(code, err)
	failure := bindingFailure(code, message+" Inspect with: "+flavor.Binary+" extension ls", status)
	return retainRemoteRestartHint(failure, result.RestartHint)
}

type extensionSkillPublication struct {
	available []string
	published []install.OwnedPublication
	removed   []string
	skipped   bool
	warning   *output.Failure
}

func newExtensionSkillPublication(available []string) *extensionSkillPublication {
	return &extensionSkillPublication{available: append([]string{}, available...), published: []install.OwnedPublication{}, removed: []string{}}
}

// refreshExtensionSkills is native skills.rs settle_skills after an upgrade:
// the activated release's skills are read first (refreshSkillsInOrder), then
// settled against the discovered root
// (settle_publication :166, ConfigPaths::discover), so the default root's
// managed move happens, or is refused, before the owners are read or
// written; a refusal is the publication's warning, not the upgrade's failure.
func (app application) refreshExtensionSkills(prefix, product string, installed install.LocalExtensionInstallation) *extensionSkillPublication {
	return refreshSkillsInOrder(installed.Skills,
		func() error { return installed.WithActiveSkills(prefix, product, func([]install.OwnedSkill) {}) },
		func() (home.Root, *output.Failure) { return app.activatedWorkerRoot(true, "INTERNAL_ERROR") },
		func(root home.Root) *extensionSkillPublication {
			userHome, err := processHome()
			if err != nil {
				result := newExtensionSkillPublication(installed.Skills)
				result.warning = bindingFailure("EXTENSION_SKILLS_FAILED", err.Error()+extensionInspectSuffix(), 1)
				return result
			}
			return settleExtensionSkills(prefix, product, root, userHome, installed, true)
		})
}

// refreshSkillsInOrder is native settle_publication's order (skills.rs
// :151-152, :166): the release's skills are read first, and a release that
// cannot be read is the publication's warning before any root is
// discovered or moved; then the discovery, whose refusal is the warning;
// then the settlement.
func refreshSkillsInOrder(available []string, readRelease func() error, discover func() (home.Root, *output.Failure),
	settle func(home.Root) *extensionSkillPublication) *extensionSkillPublication {
	if err := readRelease(); err != nil {
		result := newExtensionSkillPublication(available)
		result.warning = releaseSkillsFailure(err)
		return result
	}
	root, failure := discover()
	if failure != nil {
		result := newExtensionSkillPublication(available)
		result.warning = failure
		return result
	}
	return settle(root)
}

func settleExtensionSkills(prefix, product string, root home.Root, userHome string,
	installed install.LocalExtensionInstallation, refreshOwned bool) *extensionSkillPublication {
	result, err := publishExtensionSkills(prefix, product, root, userHome, installed, refreshOwned)
	if err != nil {
		result.warning = releaseSkillsFailure(err)
	}
	return result
}

// releaseSkillsFailure is native failure("EXTENSION_INSTALLATION_INVALID",
// error) for a release whose skills cannot be read (skills.rs :151-152).
// That read goes through the receipt, so failure() can answer its two
// earlier cases (:200-210): a release that needs a newer CLI says so with
// no suffix, a release that fails verification names its repair.
func releaseSkillsFailure(err error) *output.Failure {
	var required *install.LocalExtensionCLIRequired
	if errors.As(err, &required) {
		failure := bindingFailure("EXTENSION_INSTALLATION_INVALID", err.Error(), 1)
		failure.Suggestion = flavor.Binary + " upgrade"
		return failure
	}
	if repair := extensionRepairRequired(err); repair != nil {
		return repair
	}
	return bindingFailure("EXTENSION_INSTALLATION_INVALID", err.Error()+extensionInspectSuffix(), 1)
}

// extensionInspectSuffix is what native's failure() appends to a cause it
// publishes (extension_install_command.rs :211-219).
func extensionInspectSuffix() string {
	return " Inspect with: " + flavor.Binary + " extension ls"
}

// publishExtensionSkills distinguishes losing the selected receipt from a
// skill publication warning on a verified release.
func publishExtensionSkills(prefix, product string, root home.Root, userHome string,
	installed install.LocalExtensionInstallation, refreshOwned bool) (*extensionSkillPublication, error) {
	result := newExtensionSkillPublication(installed.Skills)
	owners, err := skills.ReadOwners(root.Dir)
	if err != nil {
		result.warning = bindingFailure("EXTENSION_SKILLS_FAILED", err.Error()+extensionInspectSuffix(), 1)
		return result, nil
	}
	if refreshOwned {
		result.skipped = true
		for _, record := range owners {
			if record.Owner == product {
				result.skipped = false
				break
			}
		}
		if result.skipped {
			return result, nil
		}
	}
	err = installed.WithPublishedActiveSkills(prefix, product, root, userHome,
		func(bundle []install.OwnedSkill, published []install.OwnedPublication, err error) {
			result.available = result.available[:0]
			for _, skill := range bundle {
				result.available = append(result.available, skill.Name)
			}
			if published != nil {
				result.published = published
			}
			if err != nil {
				result.warning = bindingFailure("EXTENSION_SKILLS_FAILED",
					fmt.Sprintf("%s is installed, but its agent skills were not published: %s", product, err), 1)
				return
			}

			var dropped []string
			for _, name := range installed.PreviousSkills {
				if owners[name].Owner == product && !slices.Contains(result.available, name) {
					dropped = append(dropped, name)
				}
			}
			if len(dropped) != 0 {
				removal, err := install.RemoveOwnedSkills(root, product, &dropped)
				result.removed = removal.Removed
				if err != nil {
					result.warning = bindingFailure("EXTENSION_SKILLS_FAILED", err.Error()+extensionInspectSuffix(), 1)
				}
			}
		})
	return result, err
}

func (r *extensionSkillPublication) document() map[string]any {
	document := map[string]any{"status": "current", "available": r.available, "published": r.published, "removed": r.removed}
	if r.skipped {
		document["status"] = "skipped"
	}
	if r.warning != nil {
		document["status"] = "warning"
		document["warning"] = map[string]any{"code": r.warning.Code, "message": r.warning.Message}
	}
	return document
}

func (r *extensionSkillPublication) human(w io.Writer) error {
	if r == nil {
		return nil
	}
	// Native published_lines: every line is a success, paths below HOME
	// read from ~, and a folder that somebody changed or made is named with its kept copy.
	userHome, _ := processHome()
	for _, item := range r.published {
		verb := "Kept current"
		if item.Changed {
			verb = "Published"
		}
		line := fmt.Sprintf("%s agent skill %s at %s", verb, item.Name, clistyle.HomePath(item.Target, userHome))
		if item.Backup != nil {
			line += fmt.Sprintf(" (your changed copy is kept in %s)", clistyle.HomePath(*item.Backup, userHome))
		}
		if err := clistyle.WriteSuccess(w, outputTerminal(w), line); err != nil {
			return err
		}
	}
	for _, target := range r.removed {
		if _, err := fmt.Fprintf(w, "Removed retired agent skill %s\n", target); err != nil {
			return err
		}
	}
	if r.warning != nil {
		_, err := fmt.Fprintln(w, "Warning: "+r.warning.Message)
		return err
	}
	return nil
}

func (app application) extensionWriteConsent(inv invocation, stderr io.Writer, question string) (bool, *output.Failure) {
	if inv.has("yes") {
		return true, nil
	}
	if !app.extensionConsentInteractive(inv, stderr) {
		return false, bindingFailure("EXTENSION_CONSENT_REQUIRED", question+" requires explicit --yes; no changes were made.", 1)
	}
	accepted, err := askOrchWriteConsent(app.stdin, stderr, question, "No changes made.")
	if err != nil {
		return false, bindingFailure("EXTENSION_IO_ERROR", "Could not ask for consent.", 1)
	}
	return accepted, nil
}

func (app application) extensionConsentInteractive(inv invocation, stderr io.Writer) bool {
	diagnostic, _ := stderr.(*os.File)
	return app.stdin != nil && diagnostic != nil &&
		clistyle.DetectInteraction(inv.json, app.stdin, nil, diagnostic).Prompt() == clistyle.Interactive
}

func (app application) runExtensionRemove(ctx context.Context, inv invocation, stdout, stderr io.Writer) int {
	fail := func(code, message string) int {
		return publish(stdout, stderr, bindingFailure(code, message, 1), inv.json)
	}
	if flavor.Trial {
		return fail("NATIVE_INSTALL_TRIAL_REFUSED", install.ErrTrialInstallation.Error())
	}
	name := inv.operands[0]
	if !slices.ContainsFunc(officialExtensions, func(product extensionProduct) bool { return product.name == name }) {
		return fail("EXTENSION_UNKNOWN", fmt.Sprintf("Unknown extension '%s'. Official extensions: ops, remote, page, digest.", name))
	}
	var prefix string
	if !flavor.NativeCompatible {
		var failure *output.Failure
		prefix, failure = standaloneExtensionPrefix(inv, defaultInstallPrefix)
		if failure != nil {
			return publish(stdout, stderr, failure, inv.json)
		}
	}
	// As native, the refusal without --yes names everything the question
	// does, including the agent skills the extension owns.
	question := "Remove the " + name + " extension's commands (releases and data are kept)"
	if flavor.NativeCompatible {
		var failure *output.Failure
		prefix, failure = extensionRemovePrefix(inv, defaultInstallPrefix)
		if failure != nil {
			return publish(stdout, stderr, failure, inv.json)
		}
	}
	var root home.Root
	var owners map[string]skills.OwnerRecord
	if flavor.NativeCompatible {
		// Native discovers its paths here (extension_install_command.rs
		// Uninstall :503, skills.rs global_dir :18-22): the default root's
		// managed move happens, or is refused, before anything is read or
		// written, and the refusal passes through as it is.
		var failure *output.Failure
		root, failure = app.activatedWorkerRoot(true, "INTERNAL_ERROR")
		if failure != nil {
			return publish(stdout, stderr, failure, inv.json)
		}
		var err error
		owners, err = skills.ReadOwners(root.Dir)
		if err != nil {
			return publish(stdout, stderr, extensionCommandFailure("EXTENSION_SKILLS_FAILED", err), inv.json)
		}
	}
	affects := extensionAffects(prefix, name, "")
	question += extensionAffectsWarning(affects) + extensionOwnedSkillsWarning(owners, name)
	accepted, failure := app.extensionWriteConsent(inv, stderr, question)
	if failure != nil {
		return publish(stdout, stderr, failure, inv.json)
	}
	if !accepted {
		return 0
	}
	changed, err := install.DeactivateExtension(ctx, name, prefix)
	if err != nil {
		return publish(stdout, stderr, extensionCommandFailure("EXTENSION_UNINSTALL_FAILED", err), inv.json)
	}
	removed := install.OwnedRemoval{Removed: []string{}, Kept: []string{}}
	if flavor.NativeCompatible {
		removed, err = install.RemoveOwnedSkills(root, name, nil)
		if err != nil {
			return fail("EXTENSION_SKILLS_FAILED", fmt.Sprintf("Removed the %s extension's commands, but not all of its agent skills: %s", name, err))
		}
	}
	report := extensionRemoveReport{name: name, prefix: prefix, changed: changed || len(removed.Removed) != 0,
		skills: removed, affects: affects}
	return publish(stdout, stderr, report, inv.json)
}

// extensionRemovePrefix is the prefix of native's Uninstall arm. Its shared
// prefix() helper (extension_install_command.rs :155-162) reports a default
// prefix that cannot be found as EXTENSION_INSTALL_FAILED for every command.
func extensionRemovePrefix(inv invocation, defaultPrefix func() (string, error)) (string, *output.Failure) {
	if inv.has("prefix") {
		return inv.options["prefix"], nil
	}
	prefix, err := defaultPrefix()
	if err != nil {
		return "", bindingFailure("EXTENSION_INSTALL_FAILED", err.Error(), 1)
	}
	return prefix, nil
}

// extensionCommandFailure is native failure() (:199-221) outside the install
// path, where no CLI requirement arises (admit_cli is the install path's
// alone, uses.rs :79-91): a damaged release names its repair, as removal
// reads the current receipt too (native_install/remove.rs :91-93); any
// other error gets the inspection advice, and an interrupt exits 130.
func extensionCommandFailure(code string, err error) *output.Failure {
	if failure := extensionRepairRequired(err); failure != nil {
		return failure
	}
	status := 1
	if errors.Is(err, context.Canceled) {
		status = 130
	}
	return bindingFailure(code, err.Error()+" Inspect with: "+flavor.Binary+" extension ls", status)
}

// extensionOwnedSkillsWarning lists each skill's targets in turn, as native
// joins owned_by's map (owned.rs :946-961: names in order, each name's
// targets sorted and unique; extension_install_command.rs :513-521).
func extensionOwnedSkillsWarning(owners map[string]skills.OwnerRecord, owner string) string {
	var names, targets []string
	for _, name := range slices.Sorted(maps.Keys(owners)) {
		record := owners[name]
		if record.Owner == owner {
			names = append(names, name)
			// A Vec<PathBuf> sorted and deduplicated: by components.
			own := slices.Clone(record.Targets)
			slices.SortStableFunc(own, core.ComparePaths)
			targets = append(targets, slices.CompactFunc(own, func(a, b string) bool { return core.ComparePaths(a, b) == 0 })...)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return " and its agent skills " + strings.Join(names, ", ") + " from " + strings.Join(targets, ", ")
}

type extensionRemoveReport struct {
	name, prefix string
	changed      bool
	skills       install.OwnedRemoval
	affects      []install.ExtensionAffectedUse
}

func (r extensionRemoveReport) ExitStatus() int            { return 0 }
func (r extensionRemoveReport) HumanStream() output.Stream { return output.Stdout }
func (r extensionRemoveReport) JSON() any {
	document := orderedDocument{
		{"extension", r.name}, {"installed", false}, {"changed", r.changed},
		{"skillsRemoved", r.skills.Removed}, {"skillsKept", r.skills.Kept}, {"kept", []string{"releases", "hookConsent"}},
	}
	if len(r.affects) != 0 {
		document = document.set("affects", r.affects)
	}
	return extensionReportDocument(document)
}

func (r extensionRemoveReport) Human(w io.Writer) error {
	if r.changed {
		if err := clistyle.WriteSuccess(w, outputTerminal(w), fmt.Sprintf("Removed the %s extension's commands.", r.name)); err != nil {
			return err
		}
	} else if _, err := fmt.Fprintf(w, "%s was not installed; its commands were already gone.\n", r.name); err != nil {
		return err
	}
	for _, target := range r.skills.Removed {
		if _, err := fmt.Fprintf(w, "Removed agent skill %s\n", target); err != nil {
			return err
		}
	}
	for _, target := range r.skills.Kept {
		if _, err := fmt.Fprintf(w, "Left %s alone: it no longer points at the %s skill\n", target, r.name); err != nil {
			return err
		}
	}
	releases := filepath.Join(r.prefix, "lib", "tmt-"+r.name, "releases")
	_, err := fmt.Fprintf(w, "Kept:\n  - releases in %s; delete that folder to reclaim space\n  - lifecycle hook consent; withdraw it with: %s extension hooks disable %s\n",
		releases, flavor.Binary, r.name)
	return err
}

const pageRestartHint = "If the previous service is running, run tmt page stop, then tmt page serve --background."

func pageReplacementHint(prefix string) string {
	command := flavor.Binary + " extension upgrade page "
	suffix := " --yes"
	if custom := nonDefaultExtensionPrefix(prefix); custom != "" {
		suffix += " --prefix " + core.CommandWord(custom)
	}
	return "To pin Pages, run " + command + "--to VERSION" + suffix + ". To follow the channel, run " + command + "--unpin" + suffix + "."
}

func (app application) runExtensionUpgrade(ctx context.Context, inv invocation, stdout, stderr io.Writer) int {
	fail := func(code, message string, status int) int {
		return publish(stdout, stderr, bindingFailure(code, message, status), inv.json)
	}
	if flavor.Trial {
		return fail("NATIVE_UPGRADE_TRIAL_REFUSED", install.ErrTrialInstallation.Error(), 1)
	}
	name := inv.operands[0]
	if !slices.ContainsFunc(officialExtensions, func(product extensionProduct) bool { return product.name == name }) {
		return fail("EXTENSION_UNKNOWN", fmt.Sprintf("Unknown extension '%s'. Official extensions: ops, remote, page, digest.", name), 1)
	}
	unpin := inv.has("unpin")
	// Native takes any --to, the empty one included, and refuses it in the
	// adapter's selection after the question (list_upgrade.rs :20-58).
	var selected *string
	exact := inv.options["to"]
	if inv.has("to") {
		selected = &exact
	}
	prefix, failure := standaloneExtensionPrefix(inv, defaultInstallPrefix)
	if failure != nil {
		return publish(stdout, stderr, failure, inv.json)
	}
	var replacement *install.PageReplacement
	if name == "page" {
		old, err := install.PreviousPageExtension(prefix)
		if err != nil {
			return fail("EXTENSION_INSTALLATION_INVALID", err.Error(), 1)
		}
		if !old.Missing {
			if unpin && selected != nil || !unpin && exact == "" {
				return fail("USAGE_ERROR", pageReplacementHint(prefix), 1)
			}
			replacement = &install.PageReplacement{Previous: *old.Version, PreviousPin: old.Pinned, Channel: release.NativeChannel(*old.Channel),
				Version: exact, Pin: selected != nil}
		}
	}
	installed, err := install.InspectExtensionUpgradePresence(prefix, name)
	switch {
	case errors.Is(err, install.ErrExtensionCommandMissing):
		return fail("EXTENSION_INSTALLATION_INVALID", fmt.Sprintf(
			"%s has an activation but no command link. Finish removal with: %s extension rm %s --yes", name, flavor.Binary, name), 1)
	case err != nil:
		return fail("EXTENSION_INSTALLATION_INVALID", err.Error()+" Inspect with: "+flavor.Binary+" extension ls", 1)
	case !installed && replacement == nil:
		return fail("EXTENSION_NOT_INSTALLED", fmt.Sprintf("%s is not installed. Install it with: %s extension install %s", name, flavor.Binary, name), 1)
	}
	var affects []install.ExtensionAffectedUse
	if exact != "" {
		affects = extensionAffects(prefix, name, exact)
	}
	question := "Update the " + name + " extension"
	if replacement != nil {
		question = "Replace Colab with Pages"
	}
	accepted, failure := app.extensionWriteConsent(inv, stderr, question+extensionAffectsWarning(affects))
	if failure != nil {
		return publish(stdout, stderr, failure, inv.json)
	}
	if !accepted {
		return 0
	}
	if err := ctx.Err(); err != nil {
		return fail("EXTENSION_UPGRADE_FAILED", extensionUpdateInterrupted(flavor.Binary), 130)
	}
	channel := release.NativeChannel(strings.ToLower(inv.options["channel"]))
	if inv.has("channel") && channel != release.NativeAlpha && channel != release.NativeStable {
		return fail("USAGE_ERROR", "Published release channel required.", 1)
	}
	var result install.PublishedExtensionUpgrade
	if replacement != nil {
		if channel != "" && channel != replacement.Channel {
			return fail("USAGE_ERROR", "Replace Colab on its installed channel.", 1)
		}
		if install.ReadExtensionInstallation(prefix, "remote", Version).Version == nil {
			return fail("EXTENSION_UPGRADE_FAILED", "The page extension requires Remote. Remote is not ready.", 1)
		}
		root, failure := app.activatedWorkerRoot(true, "EXTENSION_UPGRADE_FAILED")
		if failure != nil {
			return publish(stdout, stderr, failure, inv.json)
		}
		replacement.Resume = installed
		result, err = replacement.Apply(ctx, root, prefix, Version, app.publishedExtensionAcquirer(), nil)
		if err == nil {
			result.RestartHint = pageRestartHint
		}
	} else {
		result, err = install.UpgradePublishedExtension(ctx, name, prefix, selected, channel, unpin, Version, app.publishedExtensionAcquirer(), app.remoteUpgradeHooks())
	}
	if err != nil {
		if errors.Is(err, install.ErrExtensionNotInstalled) {
			return fail("EXTENSION_NOT_INSTALLED", fmt.Sprintf("%s is not installed. Install it with: %s extension install %s", name, flavor.Binary, name), 1)
		}
		var occupied *install.LocalExtensionSlotConflict
		code := releaseFailureCode("EXTENSION_UPGRADE_FAILED", err)
		if errors.As(err, &occupied) {
			code = "EXTENSION_INSTALLATION_INVALID"
		}
		var required *install.LocalExtensionCLIRequired
		if errors.As(err, &required) {
			failure := bindingFailure(code, err.Error(), 1)
			failure.Suggestion = flavor.Binary + " upgrade"
			return publish(stdout, stderr, failure, inv.json)
		}
		if errors.Is(err, context.Canceled) {
			return fail(code, extensionUpdateInterrupted(flavor.Binary), 130)
		}
		if failure := extensionRepairRequired(err); failure != nil {
			return publish(stdout, stderr, retainRemoteRestartHint(failure, result.RestartHint), inv.json)
		}
		failure := bindingFailure(code, err.Error()+" Inspect with: "+flavor.Binary+" extension ls", 1)
		return publish(stdout, stderr, retainRemoteRestartHint(failure, result.RestartHint), inv.json)
	}
	report := localExtensionInstallReport{product: name, executable: result.Executable, version: result.Version,
		upgrade: true, changed: result.Changed, pinnedUpgrade: result.SkippedPinned, affects: affects, restartHint: result.RestartHint}
	if replacement == nil && flavor.NativeCompatible && !result.SkippedPinned {
		report.publication = app.refreshExtensionSkills(prefix, name, result.LocalExtensionInstallation)
	}
	if !result.SkippedPinned {
		report.retiredSquadHint = extensionRetiredSquadHint(name, prefix)
	}
	return publish(stdout, stderr, report, inv.json)
}

func retainRemoteRestartHint(failure *output.Failure, hint string) *output.Failure {
	failure.Suggestion = appendRemoteRestartHint(failure.Suggestion, hint)
	return failure
}

func appendRemoteRestartHint(suggestion, hint string) string {
	if hint == "" {
		return suggestion
	}
	if suggestion == "" {
		return hint
	}
	return suggestion + " " + hint
}

func extensionAffects(prefix, target, replacement string) []install.ExtensionAffectedUse {
	var affects []install.ExtensionAffectedUse
	for _, owner := range officialExtensions {
		affects = append(affects, install.AffectedExtensionUses(prefix, owner.name, target, replacement)...)
	}
	return affects
}

func extensionAffectsWarning(affects []install.ExtensionAffectedUse) string {
	if len(affects) == 0 {
		return ""
	}
	names := make([]string, 0, len(affects))
	for _, use := range affects {
		names = append(names, use.Extension+"'s "+use.Label)
	}
	return ". This stops " + strings.Join(names, ", ") + " from working"
}

type localExtensionInstallReport struct {
	changed, repair, upgrade, pinnedUpgrade   bool
	retained                                  *string
	product, executable, version, offer, hint string
	skills                                    []string
	affects                                   []install.ExtensionAffectedUse
	publication                               *extensionSkillPublication
	retiredSquadHint, restartHint             string
}

// extensionRetiredSquadHint is native settle_skills' last step
// (extension_install_command/skills.rs:131-136): an Ops install or upgrade
// that settles its skills reports a retired Squad beside it, untouched.
func extensionRetiredSquadHint(product, prefix string) string {
	if product != "ops" {
		return ""
	}
	return retiredSquadUpgradeHint(prefix)
}

func (r localExtensionInstallReport) ExitStatus() int            { return 0 }
func (r localExtensionInstallReport) HumanStream() output.Stream { return output.Stdout }
func (r localExtensionInstallReport) JSON() any                  { return r }

// MarshalJSON preserves native field order through the CLI's JSON encoder.
func (r localExtensionInstallReport) MarshalJSON() ([]byte, error) {
	document := r.reportDocument()
	row := orderCompleteFields(document, "extension", "installed", "changed", "version", "skippedPinned",
		"executable", "retainedRelease", "skills", "retiredSquadHint", "restartHint", "affects")
	if skills, ok := document["skills"].(map[string]any); ok {
		row = row.set("skills", orderedExtensionInstallSkills(skills))
	}
	return extensionReportDocument(row).MarshalJSON()
}

// extensionReportDocument preserves native field order through the CLI's JSON encoder.
type extensionReportDocument orderedDocument

func (r extensionReportDocument) MarshalJSON() ([]byte, error) {
	return jsonv2.Marshal(orderedDocument(r), jsonv2.FormatNilSliceAsNull(true), jsonv2.FormatNilMapAsNull(true))
}

func (r localExtensionInstallReport) reportDocument() map[string]any {
	document := r.installationDocument()
	if r.retiredSquadHint != "" {
		document["retiredSquadHint"] = r.retiredSquadHint
	}
	if r.restartHint != "" {
		document["restartHint"] = r.restartHint
	}
	return document
}

func orderedExtensionInstallSkills(skills map[string]any) orderedDocument {
	fields := orderCompleteFields(skills, "status", "available", "published", "removed", "warning", "hint")
	if warning, ok := skills["warning"].(map[string]any); ok {
		fields = fields.set("warning", orderCompleteFields(warning, "code", "message"))
	}
	return fields
}

func (r localExtensionInstallReport) installationDocument() map[string]any {
	if r.upgrade {
		document := map[string]any{"extension": r.product, "installed": true, "changed": r.changed,
			"version": r.version, "executable": r.executable, "skippedPinned": r.pinnedUpgrade}
		if len(r.affects) != 0 {
			document["affects"] = r.affects
		}
		if r.publication != nil {
			document["skills"] = r.publication.document()
		}
		return document
	}
	document := map[string]any{"extension": r.product, "installed": true, "changed": r.changed, "version": r.version,
		"executable": r.executable}
	if r.repair {
		document["retainedRelease"] = r.retained
	}
	if r.publication != nil {
		document["skills"] = r.publication.document()
	} else if !r.repair {
		skills := map[string]any{"status": "skipped", "available": r.skills, "published": []string{}, "removed": []string{}}
		if r.hint != "" {
			skills["hint"] = r.hint
		}
		document["skills"] = skills
	}
	return document
}

func (r localExtensionInstallReport) Human(w io.Writer) error {
	if err := r.writeInstallation(w); err != nil {
		return err
	}
	if r.retiredSquadHint != "" {
		if _, err := fmt.Fprintln(w, r.retiredSquadHint); err != nil {
			return err
		}
	}
	if r.restartHint != "" {
		_, err := fmt.Fprintln(w, r.restartHint)
		return err
	}
	return nil
}

func (r localExtensionInstallReport) writeInstallation(w io.Writer) error {
	if r.pinnedUpgrade {
		_, err := fmt.Fprintf(w, "%s %s is pinned; nothing changed. Clear the pin with: %s extension upgrade %s --unpin\n",
			r.product, r.version, flavor.Binary, r.product)
		return err
	}
	if r.upgrade {
		if r.changed {
			if err := clistyle.WriteSuccess(w, outputTerminal(w), fmt.Sprintf("Updated %s to %s.", r.product, r.version)); err != nil {
				return err
			}
		} else if _, err := fmt.Fprintf(w, "%s %s is current.\n", r.product, r.version); err != nil {
			return err
		}
		return r.publication.human(w)
	}
	if r.repair {
		if !r.changed {
			if _, err := fmt.Fprintf(w, "%s %s is already verified.\n", r.product, r.version); err != nil {
				return err
			}
		} else if err := clistyle.WriteSuccess(w, outputTerminal(w), fmt.Sprintf("Repaired %s %s.", r.product, r.version)); err != nil {
			return err
		}
		if r.retained != nil {
			// Native repair.rs :47-51: the path reads from ~ below HOME.
			userHome, _ := processHome()
			if _, err := fmt.Fprintf(w, "Kept damaged release at %s\n", clistyle.HomePath(*r.retained, userHome)); err != nil {
				return err
			}
		}
		return r.publication.human(w)
	}
	if r.changed {
		text := fmt.Sprintf("Installed %s %s at %s.", r.product, r.version, r.executable)
		if err := clistyle.WriteSuccess(w, outputTerminal(w), text); err != nil {
			return err
		}
	} else if _, err := fmt.Fprintf(w, "%s %s is already installed.\n", r.product, r.version); err != nil {
		return err
	}
	for _, line := range []string{r.offer, r.hint} {
		if line != "" {
			if _, err := fmt.Fprintln(w, line); err != nil {
				return err
			}
		}
	}
	return r.publication.human(w)
}
