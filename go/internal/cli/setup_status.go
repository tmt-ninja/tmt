package cli

import (
	"fmt"
	"io"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

var setupProviderNames = []string{"claude", "codex", "agy", "pi"}

func registerSetupStatusGrammar() {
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
	// The parser refuses an unknown provider and --status with a write
	// option (clap InvalidValue and ArgumentConflict).
	provider := ""
	if len(inv.operands) != 0 {
		provider = inv.operands[0]
	}
	if !inv.has("status") {
		return bindingFailure("SETUP_WRITES_DISABLED", "Setup writes are not enabled in this build. Use setup --status to inspect existing settings.", 2)
	}
	rows, err := install.ReadSetupStatus(root, provider)
	if err != nil {
		return bindingFailure("SETUP_ERROR", err.Error(), 1)
	}
	return setupStatusReport{Integrations: rows}
}
