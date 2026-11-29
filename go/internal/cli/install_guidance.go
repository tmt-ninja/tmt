package cli

import (
	"fmt"
	"io"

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
	for _, item := range r.Installed {
		status := "Current"
		if item.Changed {
			status = "Installed"
		}
		if _, err := fmt.Fprintf(w, "%s shared skill '%s' at %s\n", status, item.Skill, item.Target); err != nil {
			return err
		}
	}
	return clistyle.WriteHint(w, outputTerminal(w),
		"reload or restart your agent to use the current skill; existing conversations can read "+flavor.Binary+" learn --skill")
}

func runInstallGuidance(root home.Root, inv invocation) output.Report {
	directory, explicit := inv.options["dir"]
	if explicit && inv.has("extension") {
		return bindingFailure("INVALID_ARGUMENT", "The --extension option cannot be combined with --dir.", 2)
	}
	if !explicit {
		return bindingFailure("NOT_PORTED", "Installation to provider defaults and Herdr is not yet available.", 2)
	}
	if len(inv.operands) != 0 || directory == "" {
		return bindingFailure("ERROR", "Skill installation failed: Use a non-empty --dir without a provider or all.", 1)
	}
	report, err := install.InstallGuidance(root, directory)
	if err != nil {
		return bindingFailure("ERROR", err.Error(), 1)
	}
	return guidanceInstallReport{report}
}
