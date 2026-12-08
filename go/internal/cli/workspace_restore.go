package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// prepareWorkspaceRestore freezes the selected bytes, verifies geometry and
// resolves consent before the caller constructs a tmux client.
func (app application) prepareWorkspaceRestore(root home.Root, inv invocation, stderr io.Writer) (workspace.PreparedLayout, *output.Failure) {
	socket := inv.options["socket"]
	if !filepath.IsAbs(socket) || strings.ContainsRune(socket, 0) {
		return workspace.PreparedLayout{}, bindingFailure("USAGE_ERROR", "--socket requires an absolute tmux socket path.", 1)
	}
	selector := ""
	if len(inv.operands) > 0 {
		selector = inv.operands[0]
		if selector == "" {
			return workspace.PreparedLayout{}, workspaceSnapshotFailure(workspace.ErrInvalidSelector, "WORKSPACE_RESTORE_UNAVAILABLE", false)
		}
	}
	document, err := workspace.Acquire(root, socket, selector, inv.options["expect"])
	if err != nil {
		return workspace.PreparedLayout{}, workspaceSnapshotFailure(err, "WORKSPACE_RESTORE_UNAVAILABLE", selector == "")
	}
	if selector == "" && !inv.has("layout-only") && document.Generation != nil && document.Generation.Agents == 0 {
		return workspace.PreparedLayout{}, bindingFailure("WORKSPACE_NO_AGENT_GENERATION",
			"No saved workspace records any agents. Nothing was restored. To restore only the layout, pick one from "+flavor.Binary+
				" workspace ls and run "+flavor.Binary+" workspace restore g:<generation> --layout-only.", 1)
	}
	// Native workspace_restore_command.rs asks for smaller-workspace consent
	// from the frozen document before any layout preparation.
	if document.RequiresConfirmation {
		if failure := app.confirmSmallerWorkspace(inv, document, selector, socket, stderr); failure != nil {
			return workspace.PreparedLayout{}, failure
		}
	}
	prepared, err := workspace.PrepareLayout(document)
	if err != nil {
		return workspace.PreparedLayout{}, bindingFailure("WORKSPACE_RESTORE_UNAVAILABLE",
			"Could not restore workspace layout: The saved workspace layout is not one "+flavor.Binary+
				" can recreate, so nothing was restored. Restore a different saved workspace, or save the current one again", 1)
	}
	return prepared, nil
}

func (app application) confirmSmallerWorkspace(inv invocation, document workspace.Document, selector, socket string, stderr io.Writer) *output.Failure {
	if selector == "" && document.Generation != nil {
		selector = document.Generation.ID
	}
	baseline := document.Baseline
	panes, agents := document.Counts()
	var layoutFlag string
	if inv.has("layout-only") {
		layoutFlag = " --layout-only"
	}
	retry := fmt.Sprintf(
		"Selected %s has %d panes and %d agents; protected %s has %d panes and %d agents. Nothing was restored. To choose the smaller workspace explicitly, run %s workspace restore %s --expect %s --socket '%s'%s.",
		selector, panes, agents, baseline.ID, baseline.Panes, baseline.Agents, flavor.Binary, selector, document.Digest,
		strings.ReplaceAll(socket, "'", "'\\''"), layoutFlag,
	)
	diagnostic, terminal := stderr.(*os.File)
	if inv.json || app.stdin == nil || !terminal ||
		clistyle.DetectInteraction(false, app.stdin, nil, diagnostic).Prompt() != clistyle.Interactive {
		return bindingFailure("WORKSPACE_SMALLER_CONSENT_REQUIRED", retry, 1)
	}
	question := fmt.Sprintf("Restore this smaller workspace (%d panes, %d agents)", panes, agents)
	approved, err := askOrchWriteConsent(app.stdin, stderr, question, "Nothing was restored.")
	if err != nil {
		return bindingFailure("WORKSPACE_RESTORE_UNAVAILABLE", err.Error(), 1)
	}
	if !approved {
		return bindingFailure("WORKSPACE_RESTORE_DECLINED", "Nothing was restored.", 1)
	}
	return nil
}

type workspaceRestoreReport struct {
	Version    uint8   `json:"version"`
	Socket     string  `json:"socket"`
	Name       *string `json:"name"`
	Generation *string `json:"generation"`
	Digest     string  `json:"digest"`
	LayoutOnly bool    `json:"layoutOnly"`
	Status     string  `json:"status"`
	Report     *string `json:"report"`
	workspace.LayoutRestoreResult
}

func (r workspaceRestoreReport) JSON() any                  { return r }
func (r workspaceRestoreReport) HumanStream() output.Stream { return output.Stdout }
func (r workspaceRestoreReport) ExitStatus() int {
	if r.Status == "partial" {
		return 1
	}
	return 0
}

func (r workspaceRestoreReport) Human(w io.Writer) error {
	var text strings.Builder
	counts := make(map[string]int)
	for _, session := range r.Sessions {
		key := session.Action
		if session.RestoredAs != nil {
			key += "-beside"
		}
		counts[key]++
	}
	fmt.Fprintf(&text, "Workspace on %s: %d sessions created", r.Socket, counts["created"])
	if n := counts["created-beside"]; n != 0 {
		fmt.Fprintf(&text, ", %d restored beside a name in use", n)
	}
	if n := counts["merged-beside"]; n != 0 {
		fmt.Fprintf(&text, ", %d added to the fresh default session", n)
	}
	fmt.Fprintf(&text, ", %d already restored", counts["skip_existing"])
	if r.Status == "partial" {
		text.WriteString(", partial restore")
	}
	text.WriteString(".\n")
	for _, session := range r.Sessions {
		if session.RestoredAs != nil {
			switch session.Action {
			case "merged":
				fmt.Fprintf(&text, "  %q: its windows were added to your session %q, after your window\n", session.Name, *session.RestoredAs)
			case "created":
				fmt.Fprintf(&text, "  %q: the name is in use, so it was restored as %q\n", session.Name, *session.RestoredAs)
			}
		}
	}
	for _, fallback := range r.Fallbacks {
		fmt.Fprintf(&text, "  Pane %s opened in %s: its recorded directory %s is missing\n", fallback.Pane, fallback.Used, fallback.Wanted)
	}
	for _, session := range r.Sessions {
		if session.RestoredAs == nil {
			fmt.Fprintf(&text, "  %q: %s\n", session.Name, session.Action)
		}
		if session.RetainedBootstrap != nil {
			fmt.Fprintf(&text, "    Bootstrap retained: %s\n", *session.RetainedBootstrap)
		}
	}
	for _, pane := range r.Revival {
		fmt.Fprintf(&text, "  %q: %s\n", pane.Name, pane.Message)
	}
	for _, failure := range r.Failures {
		fmt.Fprintf(&text, "  %s\n", failure)
	}
	if r.Status == "partial" && r.Report != nil {
		fmt.Fprintf(&text, "  Full report: %s\n", *r.Report)
	}
	_, err := io.WriteString(w, text.String())
	return err
}

func (app application) runWorkspaceRestore(ctx context.Context, root home.Root, inv invocation, stderr io.Writer) output.Report {
	prepared, failure := app.prepareWorkspaceRestore(root, inv, stderr)
	if failure != nil {
		return failure
	}
	if app.tmux == nil {
		return bindingFailure("WORKSPACE_RESTORE_UNAVAILABLE", "The selected host does not support layout restoration.", 1)
	}
	client, err := app.tmux()
	if err != nil {
		return bindingFailure("WORKSPACE_RESTORE_UNAVAILABLE", err.Error(), 1)
	}
	var executable string
	if !inv.has("layout-only") {
		// Native workspace_restore_command.rs execute: core_executable::selected.
		executable, err = invoke.CoreExecutable()
		if err != nil {
			return bindingFailure("WORKSPACE_RESTORE_UNAVAILABLE", err.Error(), 1)
		}
	}
	document := prepared.Document()
	result, err := prepared.Restore(ctx, client, root, len(inv.operands) > 0, executable)
	if errors.Is(err, workspace.ErrRestoreIdentities) {
		// Native reports this read before reaching the host, without a report.
		return bindingFailure("WORKSPACE_RESTORE_UNAVAILABLE", workspace.ErrRestoreIdentities.Error(), 1)
	}
	if err != nil {
		failure := bindingFailure("WORKSPACE_RESTORE_UNAVAILABLE", "Could not restore workspace layout: "+err.Error(), 1)
		if path, writeErr := workspace.WriteRestoreReport(root, failedRestoreDocument(failure)); writeErr == nil {
			failure.Message = strings.TrimRight(failure.Message, ".") + ". Full report: " + path
		}
		return failure
	}
	report := workspaceRestoreReport{
		Version: 1, Socket: document.Snapshot.Server.Socket, Digest: document.Digest, LayoutOnly: inv.has("layout-only"),
		Status: "completed", LayoutRestoreResult: result,
	}
	if len(inv.operands) > 0 {
		report.Name = &inv.operands[0]
	}
	if document.Generation != nil {
		report.Generation = &document.Generation.ID
	}
	if result.Partial() {
		report.Status = "partial"
	}
	report.settle(func(document any) (string, error) { return workspace.WriteRestoreReport(root, document) })
	return report
}

// failedRestoreDocument is the report file of a restore that failed at the
// host.
func failedRestoreDocument(failure *output.Failure) any {
	return map[string]any{
		"version": 1, "status": "failed",
		"error": map[string]string{"code": failure.Code, "message": failure.Message},
	}
}

// settle writes the report file and records its path.
func (r *workspaceRestoreReport) settle(write func(document any) (string, error)) {
	if path, err := write(*r); err == nil {
		r.Report = &path
	}
}
