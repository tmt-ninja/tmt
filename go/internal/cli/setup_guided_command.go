package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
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

func (app application) runGuidedSetup(ctx context.Context, root home.Root, userHome string, inv invocation, stdout, stderr io.Writer) int {
	fail := func(err error) int { return guidedSetupReportFailure(inv, stdout, stderr, err).status }
	command, err := readGuidedSetupCommand(root, userHome, inv)
	if err != nil {
		return fail(err)
	}
	screen := app.upgradeScreen(inv, stdout, stderr)
	decision := command.begin(ctx, inv, screen, stdout, stderr)
	if decision.next == guidedSetupSelect {
		accepted, err := command.extensions.choose(screen, stdout)
		if err != nil {
			return fail(err)
		}
		if !accepted {
			if _, err := fmt.Fprintln(stdout, "No changes made."); err != nil {
				return fail(err)
			}
			return 0
		}
		decision = command.afterSelection(ctx, inv, screen, stdout, stderr)
	}
	switch decision.next {
	case guidedSetupFinished:
		return decision.status
	case guidedSetupAdopt:
		if err := command.agents.AdoptCurrentHooks(); err != nil {
			return fail(err)
		}
		if err := command.writeCurrent(ctx, inv, screen.style, stdout); err != nil {
			return fail(err)
		}
		return 0
	case guidedSetupAsk:
		accepted, err := askGuidedSetupConsent(screen.input, stdout, stderr)
		if err != nil {
			return fail(err)
		}
		if !accepted {
			return 0
		}
	}
	status, err := app.applyGuidedSetup(ctx, command, inv, screen.style, stdout)
	if err != nil {
		return fail(err)
	}
	return status
}

func (p guidedExtensionPlan) choose(screen upgradeTerminal, stdout io.Writer) (bool, error) {
	labels := make([]string, 0, len(p))
	for _, row := range p {
		labels = append(labels, fmt.Sprintf("%-7s %s", row.label(), row.description()))
	}
	return chooseInstallOffers(screen, stdout, labels, func(i int) string {
		if p[i].selected {
			return "x"
		}
		return " "
	}, func(i int) string {
		return p.toggle(p[i].product)
	})
}

func askGuidedSetupConsent(input io.Reader, stdout, stderr io.Writer) (bool, error) {
	if buffer, ok := stdout.(interface{ Flush() error }); ok {
		if err := buffer.Flush(); err != nil {
			return false, err
		}
	}
	if err := process.WriteQuestion(input, stderr, "Apply all of this? [y/N] "); err != nil {
		return false, err
	}
	if buffer, ok := stderr.(interface{ Flush() error }); ok {
		if err := buffer.Flush(); err != nil {
			return false, err
		}
	}
	approved, err := readConsentAnswer(input, false)
	if err != nil || approved {
		return approved, err
	}
	_, err = fmt.Fprintln(stderr, "No changes made.")
	return false, err
}

func (app application) applyGuidedSetup(ctx context.Context, command guidedSetupCommand, inv invocation, terminal clistyle.Terminal, stdout io.Writer) (int, error) {
	agents := command.agents.ApplyAgents()
	agentOutcome := guidedSetupAgentOutcome{skipped: agents.Skipped}
	for _, err := range agents.Errors {
		agentOutcome.errors = append(agentOutcome.errors, guidedSetupError{Code: "SETUP_ERROR", Message: err.Error()})
	}
	var writeProduct func(string, string, string, guidedSetupProductOutcome) error
	if !inv.json {
		if err := writeGuidedAgentResults(stdout, terminal, command.userHome, agents); err != nil {
			agentOutcome = guidedSetupAgentOutcome{errors: []guidedSetupError{{Code: "SETUP_ERROR", Message: err.Error()}}}
		}
		writeProduct = func(product, status, reason string, outcome guidedSetupProductOutcome) error {
			return writeGuidedProductResult(stdout, terminal, product, status, reason, outcome)
		}
	}
	report, status, err := collectGuidedSetupWithProgress(command.agents, command.extensions, agentOutcome, stdout,
		func(product string, observe func(release.NativeProgress)) guidedSetupProductOutcome {
			return app.applyGuidedExtensionProduct(ctx, command.root, command.userHome, command.prefix, product, observe)
		}, writeProduct)
	if err != nil {
		return 1, err
	}
	guidance := command.guidance(ctx, report.confirmed)
	if report.deferPage {
		guidance = withoutPageInstall(guidance)
	}
	if inv.json {
		report.Guidance.Actions = append([]extensionAction{}, guidance...)
		return status, writeGuidedSetupJSON(stdout, report)
	}
	for _, failure := range report.AgentErrors {
		if err := clistyle.WriteWarning(stdout, terminal, failure.Message, ""); err != nil {
			return 1, err
		}
	}
	if err := clistyle.WriteHint(stdout, terminal, fmt.Sprintf("%d extension(s) ready; reload your agents so they read the new skills", report.ready)); err != nil {
		return 1, err
	}
	if report.Error != nil {
		if err := clistyle.WriteWarning(stdout, terminal, "Completed items were kept. Rerun: tmt setup --yes", ""); err != nil {
			return 1, err
		}
	}
	if err := writeGuidedSetupBackupWarnings(stdout, terminal, command.agents.Files); err != nil {
		return 1, err
	}
	if err := writeEvaluatorLines(stdout, terminal, detectedEvaluatorLines(command.searchPath)); err != nil {
		return 1, err
	}
	return status, writeGuidedSetupNext(stdout, terminal, guidance)
}

// collectGuidedSetupWithProgress gives each human product a separate view.
// A nil row writer selects the quiet JSON path.
func collectGuidedSetupWithProgress(plan install.GuidedSetupHooks, extensions guidedExtensionPlan, agents guidedSetupAgentOutcome,
	stdout io.Writer, resolve func(string, func(release.NativeProgress)) guidedSetupProductOutcome,
	write func(string, string, string, guidedSetupProductOutcome) error,
) (guidedSetupAppliedReport, int, error) {
	if write == nil {
		return collectGuidedSetupApplied(plan, extensions, agents, nil,
			func(product string) guidedSetupProductOutcome { return resolve(product, nil) }, nil)
	}
	var view *upgradeProgress
	defer func() { view.close() }()
	openView := func() *upgradeProgress {
		if view == nil {
			view = newExtensionUpgradeProgress(stdout, false)
		}
		return view
	}
	return collectGuidedSetupApplied(plan, extensions, agents, nil,
		func(product string) guidedSetupProductOutcome {
			return resolve(product, func(event release.NativeProgress) {
				openView().observeProduct(product, "Set up", event)
			})
		}, func(product, status, reason string, outcome guidedSetupProductOutcome) error {
			if outcome.failure != nil {
				openView().settleProduct(product, "Set up", true, false)
			} else if outcome.payload.get("changed") == true {
				openView().settleProduct(product, "Set up", false, status == "needs_attention")
			}
			view.close()
			view = nil
			return write(product, status, reason, outcome)
		})
}

func writeGuidedAgentResults(w io.Writer, terminal clistyle.Terminal, userHome string, report install.GuidedSetupAgentReport) error {
	for _, line := range report.Done {
		if err := clistyle.WriteSuccess(w, terminal, line); err != nil {
			return err
		}
	}
	for _, line := range report.Notes {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	for _, path := range report.Skipped {
		if err := clistyle.WriteWarning(w, terminal, fmt.Sprintf("Left %s as it is; it changed after planning", clistyle.HomePath(path, userHome)), ""); err != nil {
			return err
		}
	}
	return nil
}

func writeGuidedProductResult(w io.Writer, terminal clistyle.Terminal, product, status, reason string, outcome guidedSetupProductOutcome) error {
	line := product + ": " + strings.ReplaceAll(status, "_", " ")
	switch status {
	case "unpublished", "deferred":
		return clistyle.WriteHint(w, terminal, reason)
	case "current", "installed":
		if err := clistyle.WriteSuccess(w, terminal, line); err != nil {
			return err
		}
	default:
		if outcome.failure != nil {
			reason = outcome.failure.Message
		} else if reason == "" {
			skills, _ := outcome.payload.get("skills").(orderedDocument)
			warning, _ := skills.get("warning").(orderedDocument)
			reason, _ = warning.get("message").(string)
		}
		if reason == "" {
			reason = "Rerun: tmt setup --yes"
		}
		if err := clistyle.WriteWarning(w, terminal, line+": "+reason, ""); err != nil {
			return err
		}
	}
	for _, field := range []string{"restartHint", "retiredSquadHint"} {
		if hint, ok := outcome.payload.get(field).(string); ok {
			if err := clistyle.WriteHint(w, terminal, hint); err != nil {
				return err
			}
		}
	}
	return nil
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

func (c guidedSetupCommand) guidance(ctx context.Context, confirmed map[string]string) []extensionAction {
	agent := ""
	for _, detection := range c.agents.Detections {
		if detection.State == install.GuidedSetupProviderPresent {
			agent = detection.Provider
			break
		}
	}
	return readExtensionListing(ctx, c.prefix, "", c.searchPath, agent, nil, confirmed).Guidance.Actions
}

func (c guidedSetupCommand) writeCurrent(ctx context.Context, inv invocation, terminal clistyle.Terminal, stdout io.Writer) error {
	guidance := c.guidance(ctx, nil)
	if inv.json {
		return writeGuidedSetupJSON(stdout, guidedSetupCurrentDocument(c.agents, c.extensions, guidance))
	}
	if err := clistyle.WriteSuccess(stdout, terminal, "Everything is set up"); err != nil {
		return err
	}
	if err := writeGuidedSetupBackupWarnings(stdout, terminal, c.agents.Files); err != nil {
		return err
	}
	if err := writeEvaluatorLines(stdout, terminal, detectedEvaluatorLines(c.searchPath)); err != nil {
		return err
	}
	return writeGuidedSetupNext(stdout, terminal, guidance)
}

func writeGuidedSetupJSON(w io.Writer, document any) error {
	return output.EncodeJSON(w, document, "")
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
