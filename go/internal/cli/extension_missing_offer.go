package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"runtime"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type missingExtensionOffer struct {
	prefix   string
	command  string
	accepted bool
}

type missingExtensionOfferUI struct {
	input          io.Reader
	stdout, stderr io.Writer
	terminal       clistyle.Terminal
	userHome       string
}

func (s callerSelector) mayOfferMissingExtension(ctx context.Context, interaction clistyle.Interaction, pid int, help bool) bool {
	return flavor.NativeCompatible && !flavor.Trial && !help && s.mayPromptUpgrade(ctx, interaction, pid)
}

// prepareMissingExtensionOffer presents one offer after the caller has been
// admitted. The command is display text and is never executed by this flow.
func (ui missingExtensionOfferUI) prepareMissingExtensionOffer(
	ctx context.Context, product string, original []string, target string,
	preview func(context.Context, string, string) (release.NativeExtensionPreview, error),
	resolvePrefix func() (string, error),
) (missingExtensionOffer, *output.Failure) {
	words := make([]string, len(original))
	for i, word := range original {
		if !utf8.ValidString(word) || strings.ContainsFunc(word, unicode.IsControl) {
			return missingExtensionOffer{}, missingOfficialExtension(product)
		}
		words[i] = core.CommandWord(word)
	}

	version, size := "version unknown", "size unknown"
	if target != "" {
		if metadata, err := preview(ctx, product, target); err == nil {
			version = metadata.Version
			size = clistyle.FormatBytes(metadata.ArchiveBytes)
		} else if product == "page" && errors.Is(err, release.ErrNativePointerMissing) {
			if err := clistyle.WriteHint(ui.stdout, ui.terminal, pagesUnpublished); err != nil {
				return missingExtensionOffer{}, missingExtensionIOFailure()
			}
			return missingExtensionOffer{}, nil
		}
	}
	prefix, err := resolvePrefix()
	if err != nil {
		return missingExtensionOffer{}, bindingFailure("EXTENSION_INSTALL_FAILED", err.Error(), 1)
	}
	if err := ui.writeQuestion(product, version, size, prefix); err != nil {
		return missingExtensionOffer{}, missingExtensionIOFailure()
	}
	accepted, err := ui.ask()
	if err != nil {
		return missingExtensionOffer{}, missingExtensionIOFailure()
	}
	return missingExtensionOffer{prefix: prefix, command: flavor.Binary + " " + strings.Join(words, " "), accepted: accepted}, nil
}

func (ui missingExtensionOfferUI) writeQuestion(product, version, size, prefix string) error {
	decision := clistyle.MarkDecision
	_, err := fmt.Fprintf(ui.stdout, "\n  %s %s comes from the official %s extension, which is not installed.\n\n    %s %s\n    %s\n\n",
		ui.terminal.Paint(decision.Token(), decision.Glyph(clistyle.CurrentGlyphs())),
		ui.terminal.Paint(clistyle.TokenLiteral, flavor.Binary+" "+product),
		ui.terminal.Paint(clistyle.TokenLiteral, product),
		product, version,
		ui.terminal.Paint(clistyle.TokenDim, "verified release · "+
			clistyle.Escape(clistyle.HomePath(prefix, ui.userHome))+" · "+size+" · bundled agent skills included"))
	return err
}

func (ui missingExtensionOfferUI) ask() (bool, error) {
	if err := process.WriteQuestion(ui.input, ui.stderr, "  Install it now? [Y/n] "); err != nil {
		return false, err
	}
	if buffer, ok := ui.stderr.(interface{ Flush() error }); ok {
		if err := buffer.Flush(); err != nil {
			return false, err
		}
	}
	accepted, err := readConsentAnswer(ui.input, true)
	if err == nil && !accepted {
		_, err = io.WriteString(ui.stderr, "  No changes made.\n")
	}
	return accepted, err
}

func missingExtensionIOFailure() *output.Failure {
	return bindingFailure("EXTENSION_IO_ERROR", "Could not present extension installation.", 1)
}

// missingOfficialExtensionContext recovers display flags from the original
// argv using Core's option arities. The unresolved tail has no subcommands.
func missingOfficialExtensionContext(args []string) (json, help bool) {
	root := []*commandSpec{&grammar}
	for i := 0; i < len(args); i++ {
		token := args[i]
		if token == "--" {
			break
		}
		if long, ok := strings.CutPrefix(token, "--"); ok {
			name, _, inline := strings.Cut(long, "=")
			option := findOption(root, name, 0)
			if option == nil || inline {
				continue
			}
			if option.value {
				if i+1 < len(args) && (option.hyphen || args[i+1] == "-" || !strings.HasPrefix(args[i+1], "-")) {
					i++
				}
			} else {
				json = json || option.name == "json"
				help = help || option.name == "help"
			}
		} else if short, ok := strings.CutPrefix(token, "-"); ok {
			for offset, ch := range short {
				option := findOption(root, "", ch)
				if option == nil {
					continue
				}
				if option.value {
					if offset+utf8.RuneLen(ch) == len(short) && i+1 < len(args) {
						i++
					}
					break
				}
				json = json || option.name == "json"
				help = help || option.name == "help"
			}
		}
	}
	return json, help
}

func (app application) runMissingOfficialExtension(ctx context.Context, product string, original []string,
	help bool, stdout, stderr io.Writer, resolvePrefix func() (string, error),
) int {
	asJSON, requestedHelp := missingOfficialExtensionContext(original)
	screen := app.upgradeScreen(invocation{json: asJSON}, stdout, stderr)
	if !app.caller.mayOfferMissingExtension(ctx, screen.interaction, os.Getpid(), help || requestedHelp) {
		return publish(stdout, stderr, missingOfficialExtension(product), asJSON)
	}
	preview := app.extensionPreview
	if preview == nil {
		preview = func(ctx context.Context, product, target string) (release.NativeExtensionPreview, error) {
			return defaultPublishedExtensionSource().PreviewExtension(ctx, product, target)
		}
	}
	target, _ := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	userHome, _ := processHome()
	ui := missingExtensionOfferUI{input: screen.input, stdout: stdout, stderr: stderr, terminal: screen.style, userHome: userHome}
	offer, failure := ui.prepareMissingExtensionOffer(ctx, product, original, target, preview, resolvePrefix)
	if failure != nil {
		return publish(stdout, stderr, failure, false)
	}
	if !offer.accepted {
		return 0
	}
	if failure := app.installOfferedExtension(ctx, product, target, offer, ui); failure != nil {
		return publish(stdout, stderr, failure, false)
	}
	return 0
}

func (app application) installOfferedExtension(ctx context.Context, product, target string,
	offer missingExtensionOffer, ui missingExtensionOfferUI,
) *output.Failure {
	const verb = "Installing"
	view := newExtensionUpgradeProgress(ui.stdout, false)
	complete := func(failed, warning bool) {
		view.settleProduct(product, verb, failed, warning)
		view.close()
	}
	if refusal := platformRefusal("EXTENSION_UNSUPPORTED"); refusal != nil || target == "" {
		complete(true, false)
		if refusal == nil {
			refusal = bindingFailure("EXTENSION_UNSUPPORTED", fmt.Sprintf("No %s artifact supports this platform.", product), 1)
		}
		return refusal
	}
	// The preview is advisory. The ordinary installer selects the release and
	// keeps the selected installation's channel if one is already present.
	// Native subscribes its interrupt for the installation alone (the
	// offer runs the ordinary installer, extension_install_command
	// install.rs :50): Ctrl-C is reported at the next checkpoint, and
	// outside the installation it keeps its default action.
	installing, stop := interrupt.NotifyTermination(ctx)
	installed, err := install.InstallPublishedExtensionObserved(installing, product, offer.prefix, "", "", Version,
		app.publishedExtensionAcquirer(), app.remoteUpgradeHooks(),
		func(event release.NativeProgress) { view.observeProduct(product, verb, event) })
	stop()
	if err != nil {
		complete(true, false)
		return extensionInstallFailure("EXTENSION_INSTALL_FAILED", installed, err, false)
	}
	publication, err := settleOfferedExtensionSkills(offer.prefix, product, ui.userHome, installed)
	if err != nil {
		complete(true, false)
		return retainRemoteRestartHint(bindingFailure("EXTENSION_INSTALLATION_INVALID", err.Error(), 1), installed.RestartHint)
	}
	complete(false, publication.warning != nil)
	if err := ui.writeInstalled(product, offer, installed, publication); err != nil {
		return missingExtensionIOFailure()
	}
	return nil
}

func settleOfferedExtensionSkills(prefix, product, userHome string, installed install.LocalExtensionInstallation) (*extensionSkillPublication, error) {
	root, failure := adapterRoot()
	var publication *extensionSkillPublication
	if failure == nil {
		var err error
		publication, err = publishExtensionSkills(prefix, product, root, userHome, installed, false)
		if err != nil || publication.warning == nil {
			return publication, err
		}
	} else {
		publication = newExtensionSkillPublication(installed.Skills)
		publication.warning = failure
	}
	// A skill warning can occur before the publisher acquires its lock.
	// Verify the exact receipt before reporting a successful install.
	return publication, installed.WithActiveSkills(prefix, product, func([]install.OwnedSkill) {})
}

func (ui missingExtensionOfferUI) writeInstalled(product string, offer missingExtensionOffer,
	installed install.LocalExtensionInstallation, publication *extensionSkillPublication,
) error {
	var notices []string
	if notice := firstExtensionInstallTmuxOffer(product, installed.Fresh); notice != "" {
		notices = append(notices, notice)
	}
	for _, path := range publication.removed {
		notices = append(notices, "Removed retired agent skill "+path)
	}
	if publication.warning != nil {
		notices = append(notices, "Warning: "+publication.warning.Message)
	}
	if product == "ops" {
		if hint := retiredSquadUpgradeHint(offer.prefix); hint != "" {
			notices = append(notices, hint)
		}
	}
	if installed.RestartHint != "" {
		notices = append(notices, installed.RestartHint)
	}
	for _, notice := range notices {
		for line := range strings.Lines(notice) {
			line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
			if _, err := fmt.Fprintln(ui.stdout, clistyle.Escape(line)); err != nil {
				return err
			}
		}
	}

	skills := "bundled skills settled"
	if publication.warning != nil {
		skills = "skills need attention"
	} else {
		agents := make(map[string]struct{})
		for _, item := range publication.published {
			if item.Agent != nil {
				agents[*item.Agent] = struct{}{}
			}
		}
		if len(agents) > 0 {
			skills = "skills for " + strings.Join(slices.Sorted(maps.Keys(agents)), ", ")
		}
	}
	if err := clistyle.WriteSuccess(ui.stdout, ui.terminal,
		fmt.Sprintf("%s %s installed   verified · %s", product, installed.Version, skills)); err != nil {
		return err
	}
	_, err := fmt.Fprintf(ui.stdout, "\n  Run it again: %s\n", ui.terminal.Paint(clistyle.TokenLiteral, offer.command))
	return err
}
