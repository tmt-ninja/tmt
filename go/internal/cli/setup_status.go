package cli

import (
	"fmt"
	"io"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

var setupProviderNames = []string{"claude", "codex", "agy", "pi"}

func init() {
	command := grammar.child("setup")
	if command == nil {
		grammar.children = append(grammar.children, commandSpec{name: "setup"})
		command = &grammar.children[len(grammar.children)-1]
	}
	command.options = []string{"status", "remove", "usage", "no-usage", "yes"}
	command.operands = []operandSpec{optional("provider")}
	options = append(options,
		optionSpec{name: "status", help: "Show installed consumption collection status without changing anything"},
		optionSpec{name: "remove", help: "Remove the selected provider's unchanged TMT session hooks"},
		optionSpec{name: "usage", help: "Enable context and consumption collection (default for new installs)"},
		optionSpec{name: "no-usage", help: "Disable context and consumption collection and remember this choice"},
	)
}

type setupStatusReport struct {
	Integrations []install.SetupIntegration `json:"integrations"`
}

func (r setupStatusReport) JSON() any                  { return r }
func (r setupStatusReport) HumanStream() output.Stream { return output.Stdout }
func (r setupStatusReport) ExitStatus() int            { return 0 }

func (r setupStatusReport) Human(w io.Writer) error {
	for _, row := range r.Integrations {
		label := row.Diagnostic
		if row.Usage {
			label = row.Provider + ": consumption collection is on"
		}
		if _, err := fmt.Fprintln(w, label); err != nil {
			return err
		}
		if row.Mod != nil && row.Mod.WaitingForFirstSession {
			if _, err := fmt.Fprintln(w, row.Provider+": waiting for the first Claude session since setup"); err != nil {
				return err
			}
		}
	}
	return nil
}

func runSetupStatus(root home.Root, inv invocation) output.Report {
	provider := ""
	if len(inv.operands) != 0 {
		provider = inv.operands[0]
		if !slices.Contains(setupProviderNames, provider) {
			return bindingFailure("USAGE_ERROR", fmt.Sprintf(
				"error: invalid value '%s' for '[provider]'\n  [possible values: claude, codex, agy, pi]\n", provider), 1)
		}
	}
	if !inv.has("status") {
		return bindingFailure("SETUP_WRITES_DISABLED", "Setup writes are not enabled in this build. Use setup --status to inspect existing settings.", 2)
	}
	for _, name := range []string{"usage", "no-usage", "remove", "yes"} {
		if inv.has(name) {
			jsonOption := ""
			if inv.json {
				jsonOption = " --json"
			}
			return bindingFailure("USAGE_ERROR", fmt.Sprintf(
				"error: the argument '--status' cannot be used with '--%s'\n\nUsage: %s setup --status%s [provider]\n",
				name, flavor.Binary, jsonOption), 1)
		}
	}
	rows, err := install.ReadSetupStatus(root, provider)
	if err != nil {
		return bindingFailure("SETUP_ERROR", err.Error(), 1)
	}
	return setupStatusReport{Integrations: rows}
}
