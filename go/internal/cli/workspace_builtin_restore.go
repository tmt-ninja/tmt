package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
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
	NotOpened  int                           `json:"notOpened,omitempty"`
	Stopped    bool                          `json:"stopped,omitempty"`
	Earlier    *string                       `json:"earlierConversations,omitempty"`
	Report     *string                       `json:"report"`
	// document is what is printed once settle has run.
	document json.RawMessage
	told     bool
	named    map[string]bool
}

func (r builtinRestoreReport) JSON() any {
	if r.document != nil {
		return r.document
	}
	return r
}
func (r builtinRestoreReport) HumanStream() output.Stream { return output.Stdout }
func (r builtinRestoreReport) ExitStatus() int {
	if r.Stopped {
		return restoreStopped
	}
	for _, row := range r.Members {
		// One that was removed from TMT is not expected to run.
		if row.Status == "failed" || row.Status == "needs_you" && row.Reason != "identity_missing" || row.Reason == "ended" {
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
		if r.told || r.named[row.Name] {
			continue
		}
		fmt.Fprintf(&text, "  [%d/%d] %s: %s\n", i+1, len(r.Members), row.Name, row.Message)
	}
	fmt.Fprintf(&text, "Built-in members: %d started, %d already running, %d need you, %d failed.\n",
		count["started"], count["skipped"], count["needs_you"], count["failed"])
	if r.NotOpened != 0 {
		fmt.Fprintf(&text, "  Not opened: %d plain shells and TMT commands; the built-in host runs members only.\n", r.NotOpened)
	}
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
	if r.Earlier != nil {
		fmt.Fprintf(&text, "  The commands for the earlier conversations: %s\n", *r.Earlier)
	}
	if r.Stopped && r.named == nil {
		text.WriteString(restoreStoppedText)
	}
	_, err := io.WriteString(w, text.String())
	return err
}

func (app application) runBuiltinWorkspaceRestore(ctx context.Context, root home.Root, inv invocation, stderr io.Writer) output.Report {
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
	return app.restoreBuiltinChoice(ctx, root, choice, inv, 0, stderr)
}

// restoreBuiltinChoice starts the chosen members. NotOpened counts panes of
// another host's snapshot that hold no member: this host has no plain panes.
func (app application) restoreBuiltinChoice(ctx context.Context, root home.Root, choice workspace.BuiltinRestoreChoice, inv invocation, notOpened int, stderr io.Writer) output.Report {
	fresh := inv.has("fresh")
	if app.held == nil {
		app.held = app.heldStarts(ctx, root, inv, choice.Members(), stderr)
		app.earlier = app.tellFresh(ctx, root, inv, choice.Members(), stderr)
	}
	choice.Held = app.held
	ctx, end, failure := beginRestore(ctx, root)
	if failure != nil {
		return failure
	}
	defer end()
	entry, _ := choice.Selection()
	rows := choice.Restore(ctx, root, fresh, app.memberRunning(root), func(ctx context.Context, id core.IdentityID, folder string, fresh bool) workspace.BuiltinRestoreStart {
		return startWorkspaceBuiltinMember(ctx, root, id, folder, fresh)
	})
	choice.Confirm(ctx, root, rows)
	stopped := ctx.Err() != nil
	report := builtinRestoreReport{Version: 1, Host: "pty", Name: entry.Name, Generation: entry.Generation,
		Digest: entry.Digest, Fresh: fresh, Status: "completed", Members: rows, Failures: []string{}, NotOpened: notOpened, told: choice.Progress != nil, Stopped: stopped, Earlier: app.earlier}
	if stopped {
		report.Status = "partial"
	}
	for _, row := range rows {
		// A member whose agent ended in a terminal that stayed does not run either.
		if row.Status == "failed" || row.Status == "needs_you" || row.Reason == "ended" {
			report.Status = "partial"
			break
		}
	}
	if _, err := choice.AcceptBuiltinRestoreChoice(root, rows); err != nil {
		report.Failures = append(report.Failures, fmt.Sprintf("Restored, but %s could not record this as the recovery choice: %s. Check %s workspace ls --host pty before restoring again.", flavor.Binary, strings.TrimSuffix(err.Error(), "."), flavor.Binary))
	}
	report.settle(func(document any) (string, error) { return workspace.WriteBuiltinRestoreReport(root, document) })
	return report
}

// builtinRestoreDocument is the report file's document: native's literal
// before `report` is assigned (workspace_restore_command/builtin.rs
// :441-455).
type builtinRestoreDocument struct {
	Version    uint8                         `json:"version"`
	Host       string                        `json:"host"`
	Name       *string                       `json:"name"`
	Generation *string                       `json:"generation"`
	Digest     string                        `json:"digest"`
	Fresh      bool                          `json:"fresh"`
	Status     string                        `json:"status"`
	Members    []workspace.BuiltinRestoreRow `json:"members"`
	Failures   []string                      `json:"failures"`
	NotOpened  int                           `json:"notOpened,omitempty"`
	Stopped    bool                          `json:"stopped,omitempty"`
	Earlier    *string                       `json:"earlierConversations,omitempty"`
}

// settle writes the report file and fixes what is printed, as native does
// (builtin.rs :456-457 and write_report, workspace_restore_command.rs
// :30-48). The file is the document before `report` is assigned. What is
// printed is the document as it was written, so with short `members` and
// `truncated` when it was over the limit, ending with `report` (null when
// the file could not be written).
func (r *builtinRestoreReport) settle(write func(document any) (string, error)) {
	data, err := limitedRestoreJSON(builtinRestoreDocument{Version: r.Version, Host: r.Host, Name: r.Name, Generation: r.Generation,
		Digest: r.Digest, Fresh: r.Fresh, Status: r.Status, Members: r.Members, Failures: r.Failures, NotOpened: r.NotOpened, Stopped: r.Stopped, Earlier: r.Earlier})
	if err != nil {
		return
	}
	if path, writeErr := write(data); writeErr == nil {
		r.Report = &path
	}
	r.document = withReportPath(data, r.Report)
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
		probe, err := startClient(client).ProbeBindings(ctx, binding.Server, []string{binding.PaneID})
		evidence, _ := core.EvaluateBinding(identity, &binding, probe)
		return bindingHolds(evidence), err
	}
	if binding.Server.Host == "pty" {
		// A terminal the host kept after its agent ended does not hold the member.
		seen, err := pty.ObserveMemberState(ctx, root, identity, binding)
		return seen.State == pty.MemberRunning, err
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
	return bindingHolds(evidence), nil
}

// bindingHolds says that the member's process is still in its pane. Without its
// mark TMT cannot use the pane, but a second start would double the member.
func bindingHolds(evidence core.BindingEvidence) bool {
	return evidence == core.BindingActive || evidence == core.BindingMarkerMismatch
}
