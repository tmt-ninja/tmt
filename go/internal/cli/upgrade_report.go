package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type upgradeReport struct {
	launcher           string
	before             string
	state              release.NativeInstalledVersion
	changed            bool
	skippedPinned      bool
	skills             *upgradeSkillsReport
	integrations       *install.IntegrationRefreshReport
	databaseRename     *upgradeRenameReport
	databaseCompaction *upgradeCompactionReport
	paneRenameHints    []string
	pickerHint         string
	formerPrefixHint   string
	retiredSquadHint   string
	extensions         []json.RawMessage
	providers          []json.RawMessage
	failure            *upgradeFailure
	exitStatus         int
}

type upgradeRenameReport struct {
	Status string  `json:"status"`
	Reason *string `json:"reason,omitempty"`
}

func failedUpgradeRename(reason string) *upgradeRenameReport {
	return &upgradeRenameReport{Status: "failed", Reason: &reason}
}

func (r *upgradeRenameReport) hint() string {
	if r == nil {
		return ""
	}
	switch r.Status {
	case "in-use":
		return "The Core database keeps its former name while another process holds it. Stop the processes that use it (channel sessions and serves), then finish the rename with: tmt upgrade"
	case "refused":
		return "The Core database keeps its former name: " + *r.Reason + ". Resolve that, then finish the rename with: tmt upgrade"
	case "failed":
		return "The Core database rename did not run: " + *r.Reason + ". Retry with: tmt upgrade"
	default:
		return ""
	}
}

type upgradeCompactionReport struct {
	Status      string  `json:"status"`
	Reason      *string `json:"reason,omitempty"`
	BytesBefore *uint64 `json:"bytesBefore,omitempty"`
	BytesAfter  *uint64 `json:"bytesAfter,omitempty"`
}

func failedUpgradeCompaction(reason string) *upgradeCompactionReport {
	return &upgradeCompactionReport{Status: "failed", Reason: &reason}
}

func (r *upgradeCompactionReport) hint() string {
	if r == nil {
		return ""
	}
	command := flavor.Binary + " upgrade"
	storage := flavor.Binary + " storage"
	switch r.Status {
	case "in-use":
		return "The one-time " + flavor.DatabaseName +
			" compaction did not run because another process was writing; nothing changed. Check " + storage + ", then finish it with: " + command
	case "refused":
		return "The one-time " + flavor.DatabaseName + " compaction did not run: " + *r.Reason +
			"; nothing changed. Check " + storage + ", then finish it with: " + command
	case "failed":
		return "The one-time " + flavor.DatabaseName + " compaction did not run: " + *r.Reason +
			". Check " + storage + ", then retry with: " + command
	}
	return ""
}

type upgradeFailure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Cause   string `json:"cause"`
}

func failedUpgrade(err error) upgradeReport {
	code := "NATIVE_UPGRADE_FAILED"
	status := 1
	if errors.Is(err, install.ErrNativeHandoffUnsupported) {
		code = "NATIVE_UPGRADE_INSTALLER_UNSUPPORTED"
	}
	if errors.Is(err, context.Canceled) {
		status = 130
	}
	failure := &upgradeFailure{Code: code, Message: err.Error(), Cause: err.Error()}
	return upgradeReport{failure: failure, exitStatus: status}
}

func (r *upgradeReport) recordCompleteUpgrade(result completeExtensionChildOutcome) {
	r.extensions, r.providers = result.Products, result.Providers
	if result.Interrupted {
		r.exitStatus = 130
		return
	}
	failed := func(data json.RawMessage) bool {
		var row struct {
			Status   string
			Selected *bool
		}
		return json.Unmarshal(data, &row) == nil && row.Status == "failed" && (row.Selected == nil || *row.Selected)
	}
	if slices.ContainsFunc(r.extensions, failed) || slices.ContainsFunc(r.providers, failed) {
		r.exitStatus = 1
	}
}

func (r upgradeReport) ExitStatus() int { return r.exitStatus }

func (r upgradeReport) HumanStream() output.Stream {
	if r.failure != nil {
		return output.Stderr
	}
	return output.Stdout
}

func (r upgradeReport) status() string {
	switch {
	case r.failure != nil:
		return "failed"
	case r.skippedPinned:
		return "skippedPinned"
	case r.changed:
		return "changed"
	default:
		return "unchanged"
	}
}

type upgradeReportSelection struct {
	Channel       release.NativeChannel `json:"channel"`
	PinnedVersion *string               `json:"pinnedVersion"`
	Pinned        bool                  `json:"pinned"`
	SkippedPinned bool                  `json:"skippedPinned"`
}

// The optional upgrade notices follow the native report's order.
type upgradeReportDocument struct {
	Executable string `json:"executable,omitempty"`
	Version    string `json:"version,omitempty"`
	Changed    bool   `json:"changed"`
	*upgradeReportSelection
	ProviderSetup             []json.RawMessage                `json:"providerSetup"`
	Skills                    *upgradeSkillsReport             `json:"skills"`
	Integrations              []install.IntegrationRefreshRow  `json:"integrations"`
	IntegrationRefreshWarning *install.IntegrationRefreshError `json:"integrationRefreshWarning"`
	PathWarning               *string                          `json:"pathWarning"`
	Error                     *upgradeFailure                  `json:"error,omitempty"`
	Products                  []any                            `json:"products"`
	PaneRenameHints           []string                         `json:"paneRenameHints,omitempty"`
	PickerHint                string                           `json:"pickerHint,omitempty"`
	FormerPrefixHint          string                           `json:"formerPrefixHint,omitempty"`
	RetiredSquadHint          string                           `json:"retiredSquadHint,omitempty"`
	DatabaseRename            *upgradeRenameReport             `json:"databaseRename,omitempty"`
	DatabaseCompaction        *upgradeCompactionReport         `json:"databaseCompaction,omitempty"`
}

func (r upgradeReport) JSON() any {
	product := map[string]any{"product": "cli", "status": r.status(), "version": nil, "error": r.failure, "skills": r.skills}
	products := []any{product}
	for _, row := range r.extensions {
		products = append(products, row)
	}
	providers := r.providers
	if providers == nil {
		providers = []json.RawMessage{}
	}
	doc := upgradeReportDocument{
		Changed: r.changed, ProviderSetup: providers, Skills: r.skills,
		PathWarning: r.pathWarning(), Error: r.failure, Products: products,
		PaneRenameHints: r.paneRenameHints,
		PickerHint:      r.pickerHint, FormerPrefixHint: r.formerPrefixHint, RetiredSquadHint: r.retiredSquadHint,
		DatabaseRename: r.databaseRename, DatabaseCompaction: r.databaseCompaction,
	}
	if r.integrations != nil {
		doc.Integrations = r.integrations.Integrations
		doc.IntegrationRefreshWarning = r.integrations.Error
	}
	if r.launcher != "" {
		var pin *string
		if r.state.PinnedVersion != "" {
			pin = &r.state.PinnedVersion
		}
		doc.Executable, doc.Version = r.launcher, r.state.Version
		doc.upgradeReportSelection = &upgradeReportSelection{
			Channel: r.state.Channel, PinnedVersion: pin, Pinned: pin != nil, SkippedPinned: r.skippedPinned,
		}
		product["version"] = r.state.Version
	}
	if r.changed {
		product["releaseUrl"] = r.releaseURL()
	}
	return doc
}

func (r upgradeReport) releaseURL() string {
	return "https://github.com/tmt-ninja/tmt/releases/tag/v" + r.state.Version
}

func (r upgradeReport) Human(w io.Writer) error {
	terminal := outputTerminal(w)
	if r.failure != nil {
		return clistyle.WriteError(w, terminal, r.failure.Message, "")
	}
	mark, summary := clistyle.MarkDone, "Up to date"
	switch {
	case r.skippedPinned:
		mark, summary = clistyle.MarkWarning, "Nothing changed · 1 pinned"
	case r.changed:
		summary = "Updated 1"
	}
	if r.skippedPinned || r.changed {
		status, version := "pinned", r.state.Version
		if r.changed {
			status = "updated"
			if r.before != version {
				version = r.before + " → " + version
			}
		}
		table := clistyle.NewTable(clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnFixed)
		table.AddRow(clistyle.Cell{Text: flavor.Binary}, clistyle.Cell{Text: version},
			clistyle.Cell{Text: mark.Glyph(clistyle.CurrentGlyphs()) + " " + status, Token: mark.Token()})
		if err := table.Write(w, terminal); err != nil {
			return err
		}
	} else if _, err := fmt.Fprintln(w, terminal.Paint(clistyle.TokenDim, "Up to date: "+flavor.Binary+" "+r.state.Version)); err != nil {
		return err
	}
	if r.skills != nil && r.skills.Warning != nil {
		if err := clistyle.WriteWarning(w, terminal, r.skills.Warning["message"], ""); err != nil {
			return err
		}
	}
	updates := 0
	if r.changed {
		updates = 1
	}
	for _, data := range r.extensions {
		var row struct {
			extensionUpgradePlanRow
			AvailableVersion string
		}
		if json.Unmarshal(data, &row) != nil {
			continue
		}
		switch row.Status {
		case "failed":
			message := row.Message
			if row.Error != nil {
				message = row.Error.Message
			}
			if err := clistyle.WriteWarning(w, terminal, message, row.Hint); err != nil {
				return err
			}
		case "consentRequired":
			if row.AvailableVersion == "" {
				if _, err := fmt.Fprintf(w, "  tmt-%s  approval required (%s)\n", row.Product, row.Hint); err != nil {
					return err
				}
			} else if _, err := fmt.Fprintf(w, "  tmt-%s  %s → %s  (%s)\n", row.Product, row.Version, row.AvailableVersion, row.Hint); err != nil {
				return err
			}
		case "changed":
			updates++
			if _, err := fmt.Fprintf(w, "  tmt-%s  %s  updated\n", row.Product, row.Version); err != nil {
				return err
			}
		}
	}
	for _, data := range r.providers {
		var row struct{ Provider, Status, Message, Hint string }
		if json.Unmarshal(data, &row) != nil {
			continue
		}
		switch row.Status {
		case "consentRequired":
			if _, err := fmt.Fprintf(w, "  %s integration: approval required (%s)\n", row.Provider, row.Hint); err != nil {
				return err
			}
		case "failed", "needsApproval":
			if err := clistyle.WriteWarning(w, terminal, row.Message, row.Hint); err != nil {
				return err
			}
		}
	}
	if updates > 0 {
		summary = fmt.Sprintf("Updated %d", updates)
	}
	if err := writeUpgradeIntegrations(w, terminal, r.integrations); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "%s %s\n", terminal.Paint(mark.Token(), mark.Glyph(clistyle.CurrentGlyphs())), summary); err != nil {
		return err
	}
	hints := append(slices.Clone(r.paneRenameHints), r.databaseRename.hint())
	hints = append(hints, upgradeIntegrationHints(r.integrations)...)
	hints = append(hints, r.pickerHint, r.formerPrefixHint, r.retiredSquadHint, r.databaseCompaction.hint())
	hints = slices.DeleteFunc(hints, func(hint string) bool { return hint == "" })
	if r.changed || len(hints) != 0 {
		if _, err := fmt.Fprintln(w, terminal.Paint(clistyle.TokenTitle, "Next:")); err != nil {
			return err
		}
	}
	if r.changed {
		if _, err := fmt.Fprintf(w, "  %s\n", terminal.Paint(clistyle.TokenDim, "What changed ("+flavor.Binary+"): "+r.releaseURL())); err != nil {
			return err
		}
	}
	for _, hint := range hints {
		if _, err := fmt.Fprintf(w, "  %s\n", terminal.Paint(clistyle.TokenDim, clistyle.Escape(hint))); err != nil {
			return err
		}
	}
	return nil
}

func (r upgradeReport) HumanDiagnostic(w io.Writer) error {
	if warning := r.pathWarning(); warning != nil {
		return warn(w, *warning)
	}
	return nil
}

func (r upgradeReport) pathWarning() *string {
	if r.launcher == "" {
		return nil
	}
	expected, err := filepath.EvalSymlinks(r.launcher)
	for _, directory := range filepath.SplitList(os.Getenv("PATH")) {
		candidate := filepath.Join(directory, flavor.Binary)
		info, statErr := os.Stat(candidate)
		if statErr != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			continue
		}
		if target, linkErr := filepath.EvalSymlinks(candidate); linkErr == nil && err == nil && target == expected {
			return nil
		}
		break
	}
	message := "PATH does not select this managed " + flavor.Binary + ". Use " + r.launcher +
		" directly or put its bin directory first; no shell profile or package-manager files were changed."
	return &message
}
