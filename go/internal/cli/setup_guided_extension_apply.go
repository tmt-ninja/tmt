package cli

import (
	"context"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// applyGuidedExtensionProduct settles one selected, consented product. The
// caller owns selection, dependency admission and consent.
func (app application) applyGuidedExtensionProduct(ctx context.Context, root home.Root, userHome, prefix, product string,
	observe func(release.NativeProgress),
) guidedSetupProductOutcome {
	if flavor.Trial {
		return guidedSetupProductOutcome{failure: bindingFailure("NATIVE_INSTALL_TRIAL_REFUSED", install.ErrTrialInstallation.Error(), 1)}
	}
	observed := install.ReadExtensionInstallation(prefix, product, Version)
	state := planGuidedExtensionRow(root, prefix, product, observed)
	if state.failure != nil {
		return guidedSetupProductOutcome{failure: state.failure}
	}
	installed := observed.SelectedRelease()
	if observed.Missing {
		if product == "page" {
			if outcome := app.guidedPageReplacement(ctx, prefix); outcome.failure != nil || outcome.notice != nil {
				return outcome
			}
		}
		if err := install.EnsureSkillPublicationRoots(root.Dir, userHome); err != nil {
			return guidedSetupProductOutcome{failure: bindingFailure("EXTENSION_SKILLS_FAILED", err.Error(), 1)}
		}
		var err error
		// Guided setup supplies no exact version. It uses the ordinary
		// installer, including its policy when a release appears meanwhile.
		// Native subscribes its interrupt for each installation alone
		// (extension_install_command.rs install_offered_at :374): the
		// interrupted row is told and later products are skipped.
		installing, stop := interrupt.NotifyTermination(ctx)
		installed, err = install.InstallPublishedExtensionObserved(installing, product, prefix, "", release.NativeAlpha, Version,
			app.publishedExtensionAcquirer(), app.remoteUpgradeHooks(), observe)
		stop()
		if product == "page" && errors.Is(err, release.ErrNativePointerMissing) {
			return guidedPageNotice("unpublished", pagesUnpublished)
		}
		if err != nil {
			return guidedSetupProductOutcome{failure: extensionInstallFailure("EXTENSION_INSTALL_FAILED", installed, err, false)}
		}
	}
	return finishGuidedExtensionProduct(root, userHome, prefix, product, installed, state.skillsCurrent)
}

func finishGuidedExtensionProduct(root home.Root, userHome, prefix, product string,
	installed install.LocalExtensionInstallation, skillsCurrent bool,
) guidedSetupProductOutcome {
	payload := orderedDocument{
		{"extension", product}, {"installed", true}, {"changed", installed.Changed},
		{"version", installed.Version}, {"executable", installed.Executable},
	}
	if skillsCurrent {
		return guidedSetupProductOutcome{payload: payload.set("skills", orderedDocument{{"status", "current"}})}
	}
	publication, err := publishExtensionSkills(prefix, product, root, userHome, installed, false)
	if err != nil {
		detail := install.ExtensionInstallation{Detail: err.Error()}
		failure := bindingFailure("EXTENSION_INSTALLATION_INVALID", invalidExtensionPlanEntry(product, detail), 1)
		return guidedSetupProductOutcome{failure: retainRemoteRestartHint(failure, installed.RestartHint)}
	}
	document := publication.document()
	if warning := publication.warning; warning != nil {
		document["warning"] = orderedDocument{{"code", warning.Code}, {"message", warning.Message}}
	}
	payload = payload.set("skills", orderCompleteFields(document, "status", "available", "published", "removed", "warning"))
	if product == "ops" {
		if hint := retiredSquadUpgradeHint(prefix); hint != "" {
			payload = payload.set("retiredSquadHint", hint)
		}
	}
	if installed.RestartHint != "" {
		payload = payload.set("restartHint", installed.RestartHint)
	}
	return guidedSetupProductOutcome{payload: payload}
}

func guidedPageNotice(status, reason string) guidedSetupProductOutcome {
	return guidedSetupProductOutcome{notice: &guidedSetupAppliedExtensionNotice{Extension: "page", Selected: true, Status: status, Reason: reason}}
}

func (app application) guidedPageReplacement(ctx context.Context, prefix string) guidedSetupProductOutcome {
	// Only upgrade can approve a replacement and transfer managed skills.
	old, err := install.PreviousPageExtension(prefix)
	if err != nil {
		return guidedSetupProductOutcome{failure: bindingFailure("EXTENSION_INSTALLATION_INVALID", err.Error(), 1)}
	}
	if old.Missing {
		return guidedSetupProductOutcome{}
	}
	if old.Pinned != nil {
		return guidedPageNotice("deferred", "Colab is pinned. Its installation was left unchanged.")
	}
	latest := app.extensionLatest
	if latest == nil {
		latest = defaultPublishedExtensionSource().LatestExtensionVersion
	}
	offer := pageReplacementOffer(ctx, old, install.ExtensionInstallation{Missing: true}, latest)
	switch offer["status"] {
	case "failed":
		return guidedSetupProductOutcome{failure: bindingFailure("EXTENSION_INSTALL_FAILED", offer["message"].(string), 1)}
	case "unpublished":
		return guidedPageNotice("unpublished", colabContinues)
	default:
		return guidedPageNotice("deferred", "Run tmt upgrade to replace Colab with Pages.")
	}
}
