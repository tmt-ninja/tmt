package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

const guidedSetupConsentRefusal = "Review setup interactively, or pass --yes to apply the plan; nothing was changed."

type guidedSetupCommand struct {
	root       home.Root
	userHome   string
	prefix     string
	searchPath string
	agents     install.GuidedSetupHooks
	extensions guidedExtensionPlan
}

func readGuidedSetupCommand(root home.Root, userHome string, inv invocation) (guidedSetupCommand, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return guidedSetupCommand{}, err
	}
	searchPath := invoke.Getenv("PATH")
	var requested *bool
	if inv.has("usage") || inv.has("no-usage") {
		requested = new(inv.has("usage"))
	}
	agents, err := install.PlanGuidedSetupHooks(root, userHome, cwd, filepath.SplitList(searchPath), invoke.Getenv, requested)
	if err != nil {
		return guidedSetupCommand{}, err
	}
	prefix := filepath.Join(userHome, ".local")
	return guidedSetupCommand{
		root: root, userHome: userHome, prefix: prefix, searchPath: searchPath,
		agents: agents, extensions: readGuidedExtensionPlan(root, prefix),
	}, nil
}

type guidedSetupStep uint8

const (
	guidedSetupFinished guidedSetupStep = iota
	guidedSetupSelect
	guidedSetupAdopt
	guidedSetupAsk
	guidedSetupApply
)

type guidedSetupDecision struct {
	next   guidedSetupStep
	status int
}

// begin handles the read-only part of native guided setup. It returns the next
// effect or completes a write-free report or refusal.
func (c guidedSetupCommand) begin(ctx context.Context, inv invocation, screen upgradeTerminal, stdout, stderr io.Writer) guidedSetupDecision {
	if !inv.json {
		if !inv.has("yes") && screen.interaction.View() == clistyle.Interactive {
			if err := writeGuidedSetupAgentsPreview(stdout, screen.style, c.userHome, c.agents); err != nil {
				return guidedSetupReportFailure(inv, stdout, stderr, err)
			}
			if err := writeGuidedExtensionHeading(stdout, screen.style, c.extensions); err != nil {
				return guidedSetupReportFailure(inv, stdout, stderr, err)
			}
			return guidedSetupDecision{next: guidedSetupSelect}
		}
		if err := writeGuidedSetupPreview(stdout, screen.style, c.userHome, c.agents, c.extensions); err != nil {
			return guidedSetupReportFailure(inv, stdout, stderr, err)
		}
	}
	return c.afterSelection(ctx, inv, screen, stdout, stderr)
}

func (c guidedSetupCommand) afterSelection(ctx context.Context, inv invocation, screen upgradeTerminal, stdout, stderr io.Writer) guidedSetupDecision {
	if guidedSetupAgentsCurrent(c.agents) && c.extensions.current() {
		if len(c.agents.Files) != 0 {
			return guidedSetupDecision{next: guidedSetupAdopt}
		}
		if err := c.writeCurrent(ctx, inv, screen.style, stdout); err != nil {
			return guidedSetupReportFailure(inv, stdout, stderr, err)
		}
		return guidedSetupDecision{next: guidedSetupFinished}
	}
	if inv.has("yes") {
		return guidedSetupDecision{next: guidedSetupApply}
	}
	if screen.interaction.Prompt() == clistyle.Interactive {
		return guidedSetupDecision{next: guidedSetupAsk}
	}
	failure := bindingFailure("SETUP_CONSENT_REQUIRED", guidedSetupConsentRefusal, 1)
	return guidedSetupDecision{next: guidedSetupFinished, status: publish(stdout, stderr, failure, inv.json)}
}

func guidedSetupAgentsCurrent(plan install.GuidedSetupHooks) bool {
	return len(plan.OwnedSkills) == 0 && (plan.Allowance == nil || plan.Allowance.Step == install.GuidedAllowanceBlocked) &&
		!slices.ContainsFunc(plan.CoreSkills, func(skill install.GuidedCoreSkill) bool {
			return skill.State != install.GuidedCoreSkillCurrent
		}) && !slices.ContainsFunc(plan.Files, func(hook install.SetupPlan) bool {
		return hook.Preview().Changed
	}) && !slices.ContainsFunc(plan.PerLaunch, func(launch install.GuidedSetupLaunch) bool {
		return launch.Plan.Preview().Changed
	})
}

func (c guidedSetupCommand) guidance(ctx context.Context) []extensionAction {
	agent := ""
	for _, detection := range c.agents.Detections {
		if detection.State == install.GuidedSetupProviderPresent {
			agent = detection.Provider
			break
		}
	}
	return readExtensionListing(ctx, c.prefix, "", c.searchPath, agent, nil).Guidance.Actions
}

func (c guidedSetupCommand) writeCurrent(ctx context.Context, inv invocation, terminal clistyle.Terminal, stdout io.Writer) error {
	guidance := c.guidance(ctx)
	if inv.json {
		return writeGuidedSetupJSON(stdout, guidedSetupCurrentDocument(c.agents, c.extensions, guidance))
	}
	if err := clistyle.WriteSuccess(stdout, terminal, "Everything is set up"); err != nil {
		return err
	}
	if err := writeGuidedSetupBackupWarnings(stdout, terminal, c.agents.Files); err != nil {
		return err
	}
	return writeGuidedSetupNext(stdout, terminal, guidance)
}

func writeGuidedSetupJSON(w io.Writer, document any) error {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(document)
}

func writeGuidedSetupBackupWarnings(w io.Writer, terminal clistyle.Terminal, files []install.SetupPlan) error {
	for _, hook := range files {
		if warning := hook.BackupWarning(); warning != "" {
			if err := clistyle.WriteWarning(w, terminal, warning, ""); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeGuidedSetupNext(w io.Writer, terminal clistyle.Terminal, actions []extensionAction) error {
	if len(actions) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(w, terminal.Paint(clistyle.TokenTitle, "Next:")); err != nil {
		return err
	}
	for _, action := range actions {
		if _, err := fmt.Fprintln(w, "  "+clistyle.Escape(extensionCommand(action.Args)+"  — "+action.Description)); err != nil {
			return err
		}
	}
	return nil
}

func guidedSetupReportFailure(inv invocation, stdout, stderr io.Writer, err error) guidedSetupDecision {
	failure := bindingFailure("SETUP_ERROR", err.Error(), 1)
	return guidedSetupDecision{next: guidedSetupFinished, status: publish(stdout, stderr, failure, inv.json)}
}
