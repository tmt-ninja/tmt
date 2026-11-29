package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

func init() {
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

type guidanceInstallReport struct{ install.GuidanceReport }

func (r guidanceInstallReport) JSON() any                  { return r.GuidanceReport }
func (r guidanceInstallReport) HumanStream() output.Stream { return output.Stdout }
func (r guidanceInstallReport) ExitStatus() int            { return 0 }
func (r guidanceInstallReport) Human(w io.Writer) error {
	pi := false
	for _, item := range r.Installed {
		status := "Current"
		if item.Changed {
			status = "Installed"
		}
		agent := item.Agent
		if agent == "" {
			agent = "shared"
		}
		pi = pi || agent == "pi"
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
	if pi {
		return clistyle.WriteHint(w, outputTerminal(w),
			"to install the Pi extension non-interactively, run "+flavor.Binary+" install pi --extension --yes")
	}
	return nil
}

func (app application) runInstallGuidance(ctx context.Context, root home.Root, inv invocation, stderr io.Writer) output.Report {
	directory, explicit := inv.options["dir"]
	provider := ""
	if len(inv.operands) != 0 {
		provider = strings.ToLower(inv.operands[0])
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
		if len(inv.operands) != 0 || directory == "" {
			return bindingFailure("ERROR", "Skill installation failed: Use a non-empty --dir without a provider or all.", 1)
		}
		report, err = install.InstallGuidance(root, directory)
	} else {
		if inv.has("extension") {
			if provider != "" && provider != "all" && provider != "pi" {
				return bindingFailure("INVALID_ARGUMENT", "Only Pi supports installing a user extension.", 2)
			}
			return bindingFailure("NOT_PORTED", "Installing the Pi user extension is not yet available.", 2)
		}
		report, err = install.InstallProviderGuidance(ctx, root, provider, inv.has("force"))
	}
	if err != nil {
		return bindingFailure("ERROR", err.Error(), 1)
	}
	return guidanceInstallReport{report}
}
