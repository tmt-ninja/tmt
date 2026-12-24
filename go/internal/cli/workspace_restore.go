package cli

import (
	"context"
	"encoding/json"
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
	if _, agents := document.Counts(); selector == "" && !inv.has("layout-only") && document.Generation != nil && agents == 0 {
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
	return prepareSavedLayout(document)
}

func prepareSavedLayout(document workspace.Document) (workspace.PreparedLayout, *output.Failure) {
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
	if host, named := inv.options["host"]; named || socket == "" {
		destination := ""
		if named {
			destination = " --host " + host
		}
		retry = fmt.Sprintf("Selected %s has %d panes and %d agents; protected %s has %d panes and %d agents. Nothing was restored. To choose the smaller workspace explicitly, run %s workspace restore %s --expect %s%s.",
			selector, panes, agents, baseline.ID, baseline.Panes, baseline.Agents, flavor.Binary, selector, document.Digest, destination)
	}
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
	workspace.LayoutRestoreResult
	// Native assigns report after its literal: the last member.
	Report *string `json:"report"`
	// printed is the document settle wrote, as it is printed.
	printed *restoreDocument
	// told is set when each started member was already printed as it started.
	told bool
	// named are the members that the end of a restore of everybody names.
	named map[string]bool
}

// restoreDocument is native's restore document in its written order
// (workspace_restore_command.rs:572-584). A member that native removes is a
// nil pointer or an empty report here.
type restoreDocument struct {
	Version    uint8                            `json:"version"`
	Socket     string                           `json:"socket"`
	Name       *string                          `json:"name"`
	Generation *string                          `json:"generation"`
	Digest     string                           `json:"digest"`
	LayoutOnly bool                             `json:"layoutOnly"`
	Status     string                           `json:"status"`
	Sessions   []workspace.RestoreSessionResult `json:"sessions"`
	Windows    *[]workspace.RestoreCoordinate   `json:"windows,omitempty"`
	Panes      *[]workspace.RestoreCoordinate   `json:"panes,omitempty"`
	Fallbacks  []workspace.RestoreFallback      `json:"fallbacks"`
	Failures   []string                         `json:"failures"`
	Revival    *[]workspace.RestoreOmission     `json:"revival,omitempty"`
	Stopped    bool                             `json:"stopped,omitempty"`
	Truncated  bool                             `json:"truncated,omitempty"`
	Report     json.RawMessage                  `json:"report,omitempty"`
}

// maxRestoreReportBytes is native MAX_REPORT_BYTES.
const maxRestoreReportBytes = 1024 * 1024

func (r workspaceRestoreReport) JSON() any {
	if r.printed != nil {
		return r.printed
	}
	return r
}
func (r workspaceRestoreReport) HumanStream() output.Stream { return output.Stdout }
func (r workspaceRestoreReport) ExitStatus() int {
	if r.Stopped {
		return restoreStopped
	}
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
	if n := counts["completed"] + counts["completed-beside"]; n != 0 {
		fmt.Fprintf(&text, ", %d completed that an earlier restore had left unfinished", n)
	}
	fmt.Fprintf(&text, ", %d already open", counts["skip_existing"])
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
		if r.LayoutOnly && session.RestoredAs == nil {
			fmt.Fprintf(&text, "  %q: %s\n", session.Name, session.Action)
		}
		if session.RetainedBootstrap != nil && session.RetainedReason != nil {
			fmt.Fprintf(&text, "  %q: its placeholder shell %s was left in place (%s); close it yourself\n", session.Name, *session.RetainedBootstrap, *session.RetainedReason)
		} else if r.LayoutOnly && session.RetainedBootstrap != nil {
			fmt.Fprintf(&text, "    Bootstrap retained: %s\n", *session.RetainedBootstrap)
		}
	}
	for _, pane := range r.Revival {
		if r.named[pane.Name] || r.told && (pane.Status == "started" || pane.Status == "skipped") {
			continue
		}
		fmt.Fprintf(&text, "  %q: %s\n", pane.Name, pane.Message)
	}
	for _, failure := range r.Failures {
		fmt.Fprintf(&text, "  %s\n", failure)
	}
	if r.Status == "partial" && r.Report != nil {
		fmt.Fprintf(&text, "  Full report: %s\n", *r.Report)
	}
	if r.Stopped && r.named == nil {
		text.WriteString(restoreStoppedText)
	}
	_, err := io.WriteString(w, text.String())
	return err
}

func (app application) runWorkspaceRestore(ctx context.Context, root home.Root, inv invocation, stderr io.Writer) output.Report {
	prepared, failure := app.prepareWorkspaceRestore(root, inv, stderr)
	if failure != nil {
		return failure
	}
	return app.restorePrepared(ctx, root, inv, prepared, stderr)
}

func (app application) restorePrepared(ctx context.Context, root home.Root, inv invocation, prepared workspace.PreparedLayout, stderr io.Writer) output.Report {
	if app.tmux == nil {
		return bindingFailure("WORKSPACE_RESTORE_UNAVAILABLE", "The selected host does not support layout restoration.", 1)
	}
	client, err := app.tmux()
	if err != nil {
		return bindingFailure("WORKSPACE_RESTORE_UNAVAILABLE", err.Error(), 1)
	}
	if !inv.has("layout-only") {
		prepared.Refuse = refuseSavedCommand
		prepared.Held = app.heldStarts(ctx, root, inv, workspace.Source{Document: prepared.Document()}.Members(), stderr)
	}
	ctx, end, failure := beginRestore(ctx, root)
	if failure != nil {
		return failure
	}
	defer end()
	var executable string
	if !inv.has("layout-only") {
		// Native workspace_restore_command.rs execute: core_executable::selected.
		executable, err = invoke.CoreExecutable()
		if err != nil {
			return bindingFailure("WORKSPACE_RESTORE_UNAVAILABLE", err.Error(), 1)
		}
	}
	document := prepared.Document()
	result, err := prepared.Restore(ctx, client, root, len(inv.operands) > 0, executable, app.memberRunning(root))
	if errors.Is(err, workspace.ErrRestoreMembersUnknown) {
		return workspaceMembersUnknown()
	}
	if errors.Is(err, workspace.ErrRestoreIdentities) {
		// Native reports this read before reaching the host, without a report.
		return bindingFailure("WORKSPACE_RESTORE_UNAVAILABLE", err.Error()+". Nothing was restored.", 1)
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
		Status: "completed", LayoutRestoreResult: result, told: prepared.Progress != nil,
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
// host, in native's member order (workspace_restore_command.rs:558-559).
func failedRestoreDocument(failure *output.Failure) any {
	type failed struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	return struct {
		Version int    `json:"version"`
		Status  string `json:"status"`
		Error   failed `json:"error"`
	}{1, "failed", failed{failure.Code, failure.Message}}
}

// restoreJSON writes a value as the command prints JSON, without the final
// newline: output.Marshal's text, native's escapes.
func restoreJSON(value any) ([]byte, error) {
	return output.Marshal(value)
}

// settle writes the report file and fixes what is printed, as native does
// (workspace_restore_command.rs:572-584 and write_report :30-48). The file is
// the document before `report` is assigned, with `revival` always present. A
// document over the limit loses windows, panes and revival and gains
// `truncated`, in the file and in print. What is printed then ends with
// `report` (null when the file could not be written) and loses `revival`
// only when a layout-only restore revived nothing.
func (r *workspaceRestoreReport) settle(write func(document any) (string, error)) {
	revival := r.Revival
	if revival == nil {
		revival = []workspace.RestoreOmission{}
	}
	document := &restoreDocument{Version: r.Version, Socket: r.Socket, Name: r.Name, Generation: r.Generation,
		Digest: r.Digest, LayoutOnly: r.LayoutOnly, Status: r.Status, Sessions: r.Sessions, Windows: &r.Windows,
		Panes: &r.Panes, Fallbacks: r.Fallbacks, Failures: r.Failures, Revival: &revival, Stopped: r.Stopped}
	data, err := restoreJSON(document)
	if err == nil && len(data) > maxRestoreReportBytes {
		document.Windows, document.Panes, document.Revival, document.Truncated = nil, nil, nil, true
		data, err = restoreJSON(document)
	}
	document.Report = json.RawMessage("null")
	if err == nil {
		if path, writeErr := write(json.RawMessage(data)); writeErr == nil {
			r.Report = &path
			if quoted, quoteErr := restoreJSON(path); quoteErr == nil {
				document.Report = quoted
			}
		}
	}
	if r.LayoutOnly && len(revival) == 0 {
		document.Revival = nil
	}
	r.printed = document
}

// refuseSavedCommand lets a restore start again only what TMT saves for a pane:
// the command of an extension.
func refuseSavedCommand(argv []string) string {
	if len(argv) < 2 || !extensionCompletionName(argv[1]) {
		return "a workspace starts only extensions again, not another " + flavor.Binary + " command"
	}
	return ""
}
