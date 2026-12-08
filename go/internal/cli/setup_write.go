package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const setupUsageNote = "Usage and recent responses: after each turn, TMT reads token counts and keeps this agent's answers on this computer (up to 1,000 per agent, 16 KiB each, for 7 days). Use --no-usage to stop collecting."
const setupAnswersNote = "Chat answers: after each turn, TMT keeps this agent's answers on this computer (up to 1,000 per agent, 16 KiB each, for 7 days). No usage data is read or stored."

func (app application) runSetup(ctx context.Context, root home.Root, userHome string, inv invocation, stdout, stderr io.Writer) int {
	if !inv.has("status") && len(inv.operands) == 0 {
		if !flavor.NativeCompatible {
			return publish(stdout, stderr, isolatedSharedInstallFailure(), inv.json)
		}
		return app.runGuidedSetup(ctx, root, userHome, inv, stdout, stderr)
	}
	if inv.has("status") || len(inv.operands) != 1 {
		return publish(stdout, stderr, runSetupStatus(root, inv), inv.json)
	}
	provider := inv.operands[0]
	if provider != "claude" && provider != "codex" && provider != "agy" && provider != "pi" {
		return publish(stdout, stderr, runSetupStatus(root, inv), inv.json)
	}
	fail := func(err error) int {
		failure := bindingFailure("SETUP_ERROR", err.Error(), 1)
		var record *install.SetupRecordUpdateError
		if errors.As(err, &record) {
			failure.Suggestion = "run " + flavor.Binary + " setup " + provider + " again"
		}
		return publish(stdout, stderr, failure, inv.json)
	}
	var requested *bool
	for _, flag := range []string{"usage", "no-usage"} {
		if !inv.has(flag) {
			continue
		}
		if inv.has("remove") || requested != nil {
			conflict := "usage"
			if inv.has("remove") {
				conflict = "remove"
			}
			failure := bindingFailure("USAGE_ERROR",
				fmt.Sprintf("error: the argument '--%s' cannot be used with '--%s'\n\nUsage: %s setup [OPTIONS] [provider]\n",
					flag, conflict, flavor.Binary), 1)
			return publish(stdout, stderr, failure, inv.json)
		}
		enabled := flag == "usage"
		requested = &enabled
	}
	if !flavor.NativeCompatible && provider != "pi" {
		return publish(stdout, stderr, isolatedSharedInstallFailure(), inv.json)
	}
	var plan install.SetupPlan
	var err error
	if provider == "pi" {
		plan, err = install.PlanPiSetup(root, inv.has("remove"), requested)
	} else {
		plan, err = install.PlanFileSetup(root, provider, inv.has("remove"), requested)
	}
	if err != nil {
		return fail(err)
	}
	if !inv.json {
		if err := writeSetupPreview(stdout, plan); err != nil {
			return fail(err)
		}
	}
	if !inv.has("yes") {
		terminal, _ := stderr.(*os.File)
		if clistyle.DetectInteraction(inv.json, app.stdin, nil, terminal).Prompt() != clistyle.Interactive {
			failure := bindingFailure("SETUP_CONSENT_REQUIRED",
				"Review setup interactively, or pass --yes to approve the requested provider changes.", 1)
			return publish(stdout, stderr, failure, inv.json)
		}
		if buffer, ok := stdout.(interface{ Flush() error }); ok {
			if err := buffer.Flush(); err != nil {
				return fail(err)
			}
		}
		approved, err := askOrchWriteConsent(app.stdin, stderr, "Apply this plan", "No changes made.")
		if err != nil {
			return fail(err)
		}
		if !approved {
			return 0
		}
	}
	report, err := plan.Apply()
	if err != nil {
		return fail(err)
	}
	return publish(stdout, stderr, setupWriteReport(report), inv.json)
}

func writeSetupPreview(w io.Writer, plan install.SetupPlan) error {
	change := plan.Preview()
	verb := "Configure"
	if change.PerLaunch {
		if change.Removed {
			verb = "Remove TMT's saved"
		}
		if _, err := fmt.Fprintf(w, "%s %s usage consent in %s\nHooks: loaded automatically per launch (no provider settings file changed).\n",
			verb, change.Provider, plan.PreviewPath()); err != nil {
			return err
		}
	} else {
		if change.Removed {
			verb = "Remove TMT-owned"
		}
		if _, err := fmt.Fprintf(w, "%s %s %s in %s\nLauncher: %s\n"+
			"Context: identity, role summary, existing notes path and unread X counts. No message bodies or permission changes. Provider hook trust review still applies.\n",
			verb, change.Provider, plan.Events(), plan.PreviewPath(), change.Launcher); err != nil {
			return err
		}
		if directory := plan.BackupDirectory(); directory != "" {
			if _, err := fmt.Fprintf(w, "Recoverable backups: %s (warning above 32; manual cleanup only).\n", directory); err != nil {
				return err
			}
		}
	}
	if change.Usage {
		if _, err := fmt.Fprintln(w, setupUsageNote); err != nil {
			return err
		}
	} else if !change.Removed {
		if _, err := fmt.Fprintln(w, setupAnswersNote+"\n"+change.Diagnostic); err != nil {
			return err
		}
	}
	if preview := plan.AllowancePreview(); preview != "" {
		_, err := fmt.Fprintln(w, preview)
		return err
	}
	return nil
}

type setupWriteReport install.SetupChange

func (r setupWriteReport) JSON() any {
	if r.PerLaunch {
		return struct {
			Provider   string `json:"provider"`
			Changed    bool   `json:"changed"`
			Removed    bool   `json:"removed"`
			PerLaunch  bool   `json:"perLaunch"`
			Usage      bool   `json:"usage"`
			Diagnostic string `json:"diagnostic,omitempty"`
		}{r.Provider, r.Changed, r.Removed, true, r.Usage, r.Diagnostic}
	}
	return r
}
func (r setupWriteReport) HumanStream() output.Stream { return output.Stdout }
func (r setupWriteReport) ExitStatus() int            { return 0 }

func (r setupWriteReport) Human(w io.Writer) error {
	if r.Changed {
		verb := "Configured"
		if r.Removed {
			verb = "Removed"
		}
		subject := " hooks"
		if r.PerLaunch {
			subject = " usage consent"
		}
		if err := success(w, verb+" "+r.Provider+subject); err != nil {
			return err
		}
	} else if r.Mod == nil || r.Mod.Status == install.SetupModBlocked {
		// Native setup_command.rs :236-260: a blocked mod is no change.
		if _, err := fmt.Fprintln(w, "Already current; no changes made."); err != nil {
			return err
		}
	}
	if r.Mod != nil && r.Mod.Status == install.SetupModBlocked {
		// Native :262-272, a warning in place of the mod's success line.
		if err := warn(w, "Left "+r.Mod.Path+" as it is: it is not TMT's, so the "+r.Provider+" mod was not installed"); err != nil {
			return err
		}
	} else if r.Mod != nil {
		action := strings.ToUpper(r.Mod.Status[:1]) + r.Mod.Status[1:]
		if err := success(w, action+" the "+r.Provider+" mod"); err != nil {
			return err
		}
		if r.Mod.Note != "" {
			if _, err := fmt.Fprintln(w, r.Mod.Note); err != nil {
				return err
			}
		}
	}
	for _, warning := range r.Warnings {
		if err := warn(w, warning); err != nil {
			return err
		}
	}
	if r.Backup != nil {
		_, err := fmt.Fprintln(w, "Recoverable backup:", *r.Backup)
		return err
	}
	return nil
}
