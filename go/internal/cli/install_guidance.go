package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

func registerInstallGuidanceGrammar() {
	command := grammar.child("install")
	if command == nil {
		grammar.children = append(grammar.children, commandSpec{name: "install"})
		command = &grammar.children[len(grammar.children)-1]
	}
	command.options = []string{"dir", "force", "yes", "extension"}
	command.operands = []operandSpec{optional("agent")}
	options = append(options, optionSpec{name: "dir", value: true, help: "Custom skills directory"},
		optionSpec{name: "extension", help: "Install or refresh the Pi user extension after consent"})
}

type guidanceInstallReport struct {
	install.GuidanceReport
	PiExtension *install.PiExtensionReport `json:"piExtension,omitempty"`
	evaluators  []string
}

func (r guidanceInstallReport) JSON() any {
	if r.PiExtension != nil && r.PiExtension.Status == "skipped" {
		r.PiExtension = nil
	}
	return r
}
func (r guidanceInstallReport) HumanStream() output.Stream { return output.Stdout }
func (r guidanceInstallReport) ExitStatus() int            { return 0 }
func (r guidanceInstallReport) Human(w io.Writer) error {
	for _, item := range r.Installed {
		status := "Current"
		if item.Changed {
			status = "Installed"
		}
		agent := item.Agent
		if agent == "" {
			agent = "shared"
		}
		if _, err := fmt.Fprintf(w, "%s %s skill '%s' at %s\n", status, agent, item.Skill, item.Target); err != nil {
			return err
		}
		for _, backup := range item.LegacyBackups {
			if _, err := fmt.Fprintf(w, "Recoverable backup: %s\n", backup); err != nil {
				return err
			}
		}
	}
	for _, warning := range r.Warnings {
		if _, err := fmt.Fprintf(w, "Warning: %s\n", warning); err != nil {
			return err
		}
	}
	if err := clistyle.WriteHint(w, outputTerminal(w),
		"reload or restart your agent to use the current skill; existing conversations can read "+flavor.Binary+" learn --skill"); err != nil {
		return err
	}
	if r.PickerHint != "" {
		if err := clistyle.WriteHint(w, outputTerminal(w), r.PickerHint); err != nil {
			return err
		}
	}
	if err := writeEvaluatorLines(w, outputTerminal(w), r.evaluators); err != nil {
		return err
	}
	if r.PiExtension == nil {
		return nil
	}
	return writePiInstallReport(w, *r.PiExtension)
}

func writePiInstallReport(w io.Writer, report install.PiExtensionReport) error {
	terminal := outputTerminal(w)
	switch report.Status {
	case "installed", "refreshed":
		verb := "Installed"
		if report.Status == "refreshed" {
			verb = "Refreshed"
		}
		if err := clistyle.WriteSuccess(w, terminal, verb+" Pi extension at "+report.Path); err != nil {
			return err
		}
	case "current":
		if _, err := fmt.Fprintln(w, "Pi extension is current at "+report.Path); err != nil {
			return err
		}
	case "blocked":
		return clistyle.WriteWarning(w, terminal, "Skipped Pi extension at "+filepath.Dir(report.Path)+": foreign directory left untouched", "")
	case "skipped":
		return clistyle.WriteHint(w, terminal, "to install the Pi extension non-interactively, run "+flavor.Binary+" install pi --extension --yes")
	default:
		return nil
	}
	return clistyle.WriteHint(w, terminal, "upgrading Pi takes effect after the next "+flavor.Binary+" upgrade or "+flavor.Binary+" install pi")
}

func isolatedSharedInstallFailure() *output.Failure {
	return bindingFailure("ISOLATED_INSTALLATION_REFUSED",
		"This command changes shared installation state. Use the merged tmt build.", 1)
}

func (app application) runInstallGuidance(ctx context.Context, root home.Root, inv invocation, stderr io.Writer) output.Report {
	directory, explicit := inv.options["dir"]
	// Native keeps the operand as typed: clap admits any case, the registry
	// and "all" compare without case, and only the exact word herdr selects
	// the back key (main.rs Invocation::Install).
	provider := ""
	if len(inv.operands) != 0 {
		provider = inv.operands[0]
	}
	if !flavor.NativeCompatible && !explicit {
		return isolatedSharedInstallFailure()
	}
	if provider == "herdr" {
		if explicit || inv.has("force") || inv.has("extension") {
			return bindingFailure("INVALID_ARGUMENT", "The Herdr back key takes only --yes.", 2)
		}
		return app.runHerdrKeysInstall(ctx, inv, stderr)
	}
	if explicit && inv.has("extension") {
		return bindingFailure("INVALID_ARGUMENT", "The --extension option cannot be combined with --dir.", 2)
	}
	var report install.GuidanceReport
	var err error
	if explicit {
		if flavor.NativeCompatible {
			report, err = install.InstallGuidance(root, directory)
		} else {
			report, err = install.InstallPrivateGuidance(root, directory)
		}
	} else {
		if inv.has("extension") && provider != "" && !strings.EqualFold(provider, "all") && !strings.EqualFold(provider, "pi") {
			return bindingFailure("INVALID_ARGUMENT", "Only Pi supports installing a user extension.", 2)
		}
		report, err = install.InstallProviderGuidance(ctx, root, provider, inv.has("force"))
	}
	if err != nil {
		return bindingFailure("ERROR", err.Error(), 1)
	}
	result := guidanceInstallReport{GuidanceReport: report}
	if !explicit && slices.ContainsFunc(report.Installed, func(item install.GuidePublication) bool {
		return item.Agent == "pi"
	}) {
		pi, err := install.PreparePiExtension(ctx)
		if err != nil {
			return bindingFailure("ERROR", err.Error(), 1)
		}
		extension, err := pi.Apply(func(path string) (string, error) {
			return app.consentPiInstall(inv, stderr, path)
		})
		var failure *output.Failure
		if errors.As(err, &failure) {
			return failure
		}
		if err != nil {
			return bindingFailure("ERROR", err.Error(), 1)
		}
		result.PiExtension = &extension
	}
	if !explicit && !inv.json {
		result.evaluators = detectedEvaluatorLines(ctx, invoke.Getenv("PATH"))
	}
	return result
}

func (app application) consentPiInstall(inv invocation, stderr io.Writer, path string) (string, error) {
	explicit := inv.has("extension")
	yes := inv.has("yes")
	diagnostics, _ := stderr.(*os.File)
	interactive := clistyle.DetectInteraction(inv.json, app.stdin, nil, diagnostics).Prompt() == clistyle.Interactive
	switch {
	case !explicit && (yes || !interactive):
		return "skipped", nil
	case explicit && yes:
		return "accepted", nil
	case !interactive:
		return "", bindingFailure("PI_EXTENSION_CONSENT_REQUIRED",
			"Installing the Pi extension needs explicit --extension --yes in non-interactive mode.", 1)
	}
	question := "Pi extension preview:\n  path: " + path +
		"\n  scope: lifecycle hooks and /tmt, /tmt-inbox commands for plain pi\nInstall the TMT Pi extension"
	accepted, err := askOrchWriteConsent(app.stdin, stderr, question, "Pi extension was not installed.")
	if err != nil {
		return "", err
	}
	if accepted {
		return "accepted", nil
	}
	return "declined", nil
}
