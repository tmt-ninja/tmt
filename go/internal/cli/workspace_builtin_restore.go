package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type builtinRestoreReport struct {
	Version    uint8                         `json:"version"`
	Host       string                        `json:"host"`
	Name       *string                       `json:"name"`
	Generation *string                       `json:"generation"`
	Digest     string                        `json:"digest"`
	Fresh      bool                          `json:"fresh"`
	Status     string                        `json:"status"`
	Members    []workspace.BuiltinRestoreRow `json:"members"`
	Failures   []string                      `json:"failures"`
	Report     *string                       `json:"report"`
}

func (r builtinRestoreReport) JSON() any                  { return r }
func (r builtinRestoreReport) HumanStream() output.Stream { return output.Stdout }
func (r builtinRestoreReport) ExitStatus() int {
	for _, row := range r.Members {
		if row.Status == "failed" {
			return 1
		}
	}
	return 0
}

func (r builtinRestoreReport) Human(w io.Writer) error {
	var text strings.Builder
	count := make(map[string]int)
	for i, row := range r.Members {
		count[row.Status]++
		fmt.Fprintf(&text, "  [%d/%d] %s: %s\n", i+1, len(r.Members), row.Name, row.Message)
	}
	fmt.Fprintf(&text, "Built-in members: %d started, %d already running, %d need you, %d failed.\n",
		count["started"], count["skipped"], count["needs_you"], count["failed"])
	for _, row := range r.Members {
		if row.Tail != nil {
			fmt.Fprintf(&text, "  %s: %s\n", row.Name, *row.Tail)
		}
	}
	for _, failure := range r.Failures {
		fmt.Fprintf(&text, "  %s\n", failure)
	}
	if r.Report != nil && r.Status == "partial" {
		fmt.Fprintf(&text, "  Full report: %s\n", *r.Report)
	}
	_, err := io.WriteString(w, text.String())
	return err
}

func (app application) runBuiltinWorkspaceRestore(ctx context.Context, root home.Root, inv invocation, stderr io.Writer) output.Report {
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	var selector string
	if len(inv.operands) != 0 {
		selector = inv.operands[0]
	}
	choice, err := workspace.PrepareBuiltinRestore(root, selector, inv.options["expect"])
	if err != nil {
		return workspaceSnapshotFailure(err, "WORKSPACE_RESTORE_UNAVAILABLE", false)
	}
	entry, baseline := choice.Selection()
	fresh := inv.has("fresh")
	if choice.RequiresConsent {
		if selector == "" && entry.Generation != nil {
			selector = *entry.Generation
		}
		freshFlag := ""
		if fresh {
			freshFlag = " --fresh"
		}
		refusal := fmt.Sprintf("Selected %s has %d members; protected %s has %d. Nothing was restored. To choose the smaller set explicitly, run %s workspace restore %s --expect %s --host pty%s.",
			selector, entry.Agents, baseline.ID, baseline.Agents, flavor.Binary, selector, entry.Digest, freshFlag)
		diagnostic, terminal := stderr.(*os.File)
		if inv.json || app.stdin == nil || !terminal ||
			clistyle.DetectInteraction(false, app.stdin, nil, diagnostic).Prompt() != clistyle.Interactive {
			return bindingFailure("WORKSPACE_SMALLER_CONSENT_REQUIRED", refusal, 1)
		}
		question := fmt.Sprintf("Restore this smaller set (%d members)", entry.Agents)
		approved, err := askOrchWriteConsent(app.stdin, stderr, question, "Nothing was restored.")
		if err != nil {
			return bindingFailure("WORKSPACE_RESTORE_UNAVAILABLE", err.Error(), 1)
		}
		if !approved {
			return bindingFailure("WORKSPACE_RESTORE_DECLINED", "Nothing was restored.", 1)
		}
	}
	rows := choice.Restore(ctx, root, fresh, func(ctx context.Context, identity core.Identity, binding core.Binding) (bool, error) {
		return app.observeWorkspaceRestoreBinding(ctx, root, identity, binding)
	}, func(ctx context.Context, id core.IdentityID, folder string, fresh bool) workspace.BuiltinRestoreStart {
		return startWorkspaceBuiltinMember(ctx, root, id, folder, fresh)
	})
	report := builtinRestoreReport{Version: 1, Host: "pty", Name: entry.Name, Generation: entry.Generation,
		Digest: entry.Digest, Fresh: fresh, Status: "completed", Members: rows, Failures: []string{}}
	for _, row := range rows {
		if row.Status == "failed" || row.Status == "needs_you" {
			report.Status = "partial"
			break
		}
	}
	if _, err := choice.AcceptBuiltinRestoreChoice(root, rows); err != nil {
		report.Failures = append(report.Failures, fmt.Sprintf("Restored, but %s could not record this as the recovery choice: %v. Check %s workspace ls --host pty before restoring again.", flavor.Binary, err, flavor.Binary))
	}
	report.settle(func(document any) (string, error) { return workspace.WriteBuiltinRestoreReport(root, document) })
	return report
}

// settle writes the report file and fixes what is printed.
func (r *builtinRestoreReport) settle(write func(document any) (string, error)) {
	if path, err := write(*r); err == nil {
		r.Report = &path
	}
}

func (app application) observeWorkspaceRestoreBinding(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) (bool, error) {
	if binding.Server.Host == "tmux" {
		if app.tmux == nil {
			return false, nil
		}
		client, err := app.tmux()
		if err != nil {
			return false, err
		}
		probe, err := client.ProbeBindings(ctx, binding.Server, []string{binding.PaneID})
		evidence, _ := core.EvaluateBinding(identity, &binding, probe)
		return evidence == core.BindingActive, err
	}
	seen, err := host.DiscoverExternal(ctx, root, process.Runner{}, binding.Server.Host, binding.Server.Socket, binding.PaneID)
	if err != nil || seen.Truncated || seen.Source != "ok" ||
		seen.Server.PID != binding.Server.PID || seen.Server.StartIdentity != binding.Server.StartTime ||
		len(seen.Candidates) != 1 {
		return false, err
	}
	pane := seen.Candidates[0]
	if pane.Process.StartIdentity == "" || binding.PaneIncarnation == nil {
		return false, nil
	}
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server, Panes: []core.PaneObservation{
		{ID: pane.ID, PID: pane.PID, Incarnation: &pane.Process.StartIdentity, Marker: pane.Marker},
	}}
	evidence, _ := core.EvaluateBinding(identity, &binding, probe)
	return evidence == core.BindingActive, nil
}
