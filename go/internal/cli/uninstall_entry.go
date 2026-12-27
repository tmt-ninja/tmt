package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tick"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

func registerUninstallEntryGrammar() {
	command := grammar.child("uninstall")
	command.summary = "Remove TMT from this machine; your data is kept unless --purge"
	command.options = []string{"purge", "yes", "prefix"}
	options = append(options, optionSpec{name: "purge", help: "Also delete TMT's data directory"})
}

func (app application) runUninstall(ctx context.Context, inv invocation, root home.Root, userHome string, stdout, stderr io.Writer) int {
	invoke.PinCore()
	fail := func(code, message, suggestion string) int {
		return publish(stdout, stderr, &output.Failure{Code: code, Message: message, Suggestion: suggestion, Status: 1}, inv.json)
	}
	plan, err := install.PlanNativeUninstall(app.hookFlusherExecutable, inv.options["prefix"], userHome, root, inv.has("purge"))
	if err != nil {
		return fail("UNINSTALL_ERROR", err.Error(), "")
	}
	report := uninstallReport{plan: plan, removed: []string{}, userHome: userHome}
	if plan.Empty() {
		return publish(stdout, stderr, report, inv.json)
	}
	if !inv.json {
		if err := previewUninstall(stdout, plan, userHome, inv.has("purge")); err != nil {
			return fail("UNINSTALL_ERROR", err.Error(), "")
		}
	}
	if !inv.has("yes") {
		diagnostic, _ := stderr.(*os.File)
		if clistyle.DetectInteraction(inv.json, app.stdin, nil, diagnostic).Prompt() != clistyle.Interactive {
			return fail("UNINSTALL_CONSENT_REQUIRED", "Uninstalling needs explicit --yes; nothing was removed.", "")
		}
		question := "Remove TMT"
		if inv.has("purge") {
			question += " and delete its data"
		}
		approved, err := askOrchWriteConsent(app.stdin, stderr, question, "Nothing was removed.")
		if err != nil {
			return fail("UNINSTALL_ERROR", err.Error(), "")
		}
		if !approved {
			return 0
		}
	}
	endClockForUninstall(root)
	result, err := plan.Apply(ctx)
	if err != nil {
		return fail("UNINSTALL_ERROR", fmt.Sprintf("Uninstall stopped after removing %d item(s): %s", len(result.Removed), err),
			"fix the cause, then run "+flavor.Binary+" uninstall again; completed steps are not repeated")
	}
	report.removed, report.deleted, report.done = result.Removed, result.Deleted, true
	return publish(stdout, stderr, report, inv.json)
}

// endClockForUninstall asks a background clock to end and gives it the time
// its work in progress may take. That clock has ended when its lock is free: it
// removes its record just before. A clock that is still there after that time
// ends by itself once its home or its record is gone.
func endClockForUninstall(root home.Root) {
	if tick.EndBackgroundClock(root) != nil {
		return
	}
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		now := uint64(time.Now().UnixMilli())
		status, err := tick.Status(root, now)
		if err != nil || status.State != "running" && status.State != "unconfirmed" {
			return
		}
		// A start that replaces the clock withdraws the request to end.
		record, err := tick.ReadService(root)
		if err != nil || record.EndToken == "" {
			return
		}
		// Another clock is not ours to wait for, and one that hangs does not answer.
		if holder := status.Holder; holder != nil && (holder.Token != record.EndToken || now >= holder.ExpiresAtMs) {
			return
		}
	}
}

func previewUninstall(w io.Writer, plan install.NativeUninstallPlan, userHome string, purge bool) error {
	removed := clistyle.NewTable(clistyle.ColumnFixed, clistyle.ColumnDetail)
	for _, entry := range plan.Entries {
		removed.AddRow(clistyle.Cell{Text: entry.Kind, Token: clistyle.TokenDim},
			clistyle.Cell{Text: clistyle.HomePath(entry.Path, userHome)})
	}
	var note string
	if plan.DataExists {
		named := clistyle.HomePath(plan.Data, userHome)
		if purge {
			note = named + " and everything in it will be deleted"
		} else {
			note = "your identities, messages and notes stay in " + named + "; add --purge to delete them too"
		}
	}
	count := len(plan.Entries)
	sections := []clistyle.ListSection{{Title: "remove", Count: &count, Rows: removed, Note: note}}
	if count := len(plan.Kept); count != 0 {
		kept := clistyle.NewTable(clistyle.ColumnDetail, clistyle.ColumnDetail)
		for _, entry := range plan.Kept {
			kept.AddRow(clistyle.Cell{Text: clistyle.HomePath(entry.Path, userHome)}, clistyle.Cell{Text: entry.Reason})
		}
		sections = append(sections, clistyle.ListSection{Title: "keep", Count: &count, Rows: kept})
	}
	if err := clistyle.WriteList(w, outputTerminal(w), sections); err != nil || flavor.NativeCompatible {
		return err
	}
	// The isolated flavor plans nothing outside its own prefix and data root.
	return clistyle.WriteHint(w, outputTerminal(w), "provider hooks, skills and other integrations belong to the native tmt installation and are untouched")
}

type uninstallReport struct {
	plan     install.NativeUninstallPlan
	removed  []string
	deleted  bool
	done     bool
	userHome string
}

// kept lists settings backups as they are on disk once removal ran.
func (r uninstallReport) kept() []install.NativeUninstallKeep {
	if r.done {
		return r.plan.KeptNow()
	}
	return r.plan.Kept
}

func (r uninstallReport) ExitStatus() int            { return 0 }
func (r uninstallReport) HumanStream() output.Stream { return output.Stdout }
func (r uninstallReport) JSON() any {
	return struct {
		Removed []string                      `json:"removed"`
		Kept    []install.NativeUninstallKeep `json:"kept"`
		Data    uninstallData                 `json:"data"`
	}{r.removed, r.kept(), uninstallData{r.plan.Data, r.deleted}}
}

type uninstallData struct {
	Path    string `json:"path"`
	Deleted bool   `json:"deleted"`
}

func (r uninstallReport) Human(w io.Writer) error {
	if r.plan.Empty() {
		_, err := io.WriteString(w, "TMT is not installed here; nothing to remove.\n")
		return err
	}
	terminal := outputTerminal(w)
	if err := clistyle.WriteSuccess(w, terminal, "Uninstalled TMT"); err != nil {
		return err
	}
	if r.plan.DataExists && !r.deleted {
		return clistyle.WriteHint(w, terminal, "your data is still in "+clistyle.HomePath(r.plan.Data, r.userHome)+
			"; delete that directory if you no longer need it")
	}
	return nil
}

func (r uninstallReport) HumanDiagnostic(w io.Writer) error {
	if r.plan.Empty() {
		return nil
	}
	for _, entry := range r.kept() {
		if err := warn(w, "Kept "+entry.Path+": "+entry.Reason); err != nil {
			return err
		}
	}
	return nil
}
