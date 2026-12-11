package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func registerGuidanceRefreshEntryGrammar() {
	command := grammar.child("__native-refresh-skills")
	// A summary, as native's internal("__native-refresh-skills", ...), makes
	// the parser refuse operands the worker does not take; it stays hidden.
	command.summary = "Internal managed skill refresh"
	command.options = []string{"managed"}
	options = append(options, optionSpec{name: "managed", help: "Require the active managed installation"})
}

type guidanceRefreshOutput struct {
	install.GuidanceRefresh
	Failure *output.Failure `json:"-"`
}

type refreshFailure struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion,omitempty"`
}

func (r guidanceRefreshOutput) JSON() any {
	var failure *refreshFailure
	if r.Failure != nil {
		failure = &refreshFailure{
			Code: r.Failure.Code, Message: r.Failure.Message, Suggestion: r.Failure.Suggestion,
		}
	}
	return struct {
		install.GuidanceRefresh
		Error *refreshFailure `json:"error,omitempty"`
	}{GuidanceRefresh: r.GuidanceRefresh, Error: failure}
}

func (r guidanceRefreshOutput) HumanStream() output.Stream { return output.Stdout }

func (r guidanceRefreshOutput) ExitStatus() int {
	if r.Failure != nil {
		return 1
	}
	return 0
}

func (r guidanceRefreshOutput) Human(w io.Writer) error {
	for _, item := range r.Refreshed {
		verb := "Current"
		if item.Changed {
			verb = "Refreshed"
		}
		if _, err := fmt.Fprintf(w, "%s skill at %s\n", verb, item.Target); err != nil {
			return err
		}
	}
	for _, target := range r.Skipped {
		if _, err := fmt.Fprintf(w, "Skipped missing skill at %s\n", target); err != nil {
			return err
		}
	}
	for _, target := range r.Conflicts {
		if _, err := fmt.Fprintln(w, refreshConflictHint(target)); err != nil {
			return err
		}
	}
	if len(r.Refreshed) != 0 {
		return clistyle.WriteHint(w, outputTerminal(w),
			"reload or restart your agent to use the current skill; existing conversations can read "+flavor.Binary+" learn --skill")
	}
	return nil
}

func refreshConflictHint(target string) string {
	backups := filepath.Join(filepath.Dir(filepath.Dir(target)), ".tmt-skill-backups")
	template := filepath.Join(backups, "upgrade-conflict.XXXXXXXX")
	return fmt.Sprintf("User-owned or modified skill preserved at %s; back up this entry with: mkdir -p %s && backup=$(mktemp -d %s) && mv %s \"$backup\"/%s; then repeat the original upgrade command",
		target, core.CommandWord(backups), core.CommandWord(template), core.CommandWord(target), core.CommandWord(filepath.Base(target)))
}

func (app application) runGuidanceRefresh(ctx context.Context, inv invocation, stdout, stderr io.Writer) int {
	managed := inv.has("managed")
	root, failure := app.quietCutover().activatedWorkerRoot(managed, "INTERNAL_ERROR")
	if failure != nil {
		if !nativeWorkerCutover || !managed {
			return publish(stdout, stderr, failure, inv.json)
		}
		result := guidanceRefreshOutput{GuidanceRefresh: emptyUpgradeSkills().GuidanceRefresh, Failure: failure}
		status := publish(stdout, stderr, result, inv.json)
		if !inv.json {
			return publish(stdout, stderr, failure, false)
		}
		return status
	}
	report, err := install.RefreshGuidance(root, app.hookFlusherExecutable, managed)
	// Native runs these existing-owned refreshes only after the Core skill
	// refresh succeeds and releases the active installation lock.
	if err == nil {
		err = refreshInstalledIntegrations(ctx, &report)
	}
	result := guidanceRefreshOutput{GuidanceRefresh: report}
	if err != nil {
		result.Failure = bindingFailure("SKILL_REFRESH_FAILED", err.Error(), 1)
		if inv.json {
			hints := make([]string, len(report.Conflicts))
			for i, target := range report.Conflicts {
				hints[i] = refreshConflictHint(target)
			}
			result.Failure.Suggestion = strings.Join(hints, "\n")
		}
	}
	status := publish(stdout, stderr, result, inv.json)
	if result.Failure != nil && !inv.json {
		return publish(stdout, stderr, result.Failure, false)
	}
	return status
}

func refreshInstalledIntegrations(ctx context.Context, report *install.GuidanceRefresh) error {
	pi, err := install.RefreshPiExtension(ctx)
	if err != nil {
		return err
	}
	if pi != nil {
		report.Refreshed = append(report.Refreshed, *pi)
	}
	herdr, skipped, err := install.RefreshHerdrKeys(ctx)
	if herdr != nil {
		report.Refreshed = append(report.Refreshed, *herdr)
	}
	if skipped != "" {
		report.Skipped = append(report.Skipped, skipped)
	}
	return err
}

type upgradeSkillsReport struct {
	install.GuidanceRefresh
	Status  string            `json:"status"`
	Warning map[string]string `json:"warning,omitempty"`
}

func observeUpgradeSkills(ctx context.Context, runner ports.Process, active string, env []string) *upgradeSkillsReport {
	root, failure := adapterRoot()
	if failure != nil {
		report := emptyUpgradeSkills()
		report.setWarning(failure.Message)
		return report
	}
	return runUpgradeSkills(ctx, runner, root, active, env)
}

func emptyUpgradeSkills() *upgradeSkillsReport {
	return &upgradeSkillsReport{GuidanceRefresh: install.GuidanceRefresh{
		Refreshed: []install.RefreshedGuidance{}, Skipped: []string{}, Conflicts: []string{},
	}}
}

func (r *upgradeSkillsReport) setWarning(reason string) {
	r.Status = "warning"
	r.Warning = map[string]string{"code": "NATIVE_UPGRADE_SKILLS_FAILED",
		"message": "Native binary installation completed, but managed skill refresh failed: " + reason}
}

func runUpgradeSkills(ctx context.Context, runner ports.Process, root home.Root, active string, env []string) *upgradeSkillsReport {
	report := emptyUpgradeSkills()
	out, err := runner.Run(ctx, ports.ProcessSpec{
		Path: active, Args: []string{"__native-refresh-skills", "--managed", "--json"},
		Env: activatedWorkerEnv(env, root), Timeout: 30 * time.Second, MaxOut: 4 << 20,
	})
	if err != nil || out.Truncated || out.ExitCode != 0 && out.ExitCode != 1 {
		report.setWarning("the new executable did not complete")
		return report
	}
	refreshed, message, ok := decodeUpgradeSkills(out.Stdout, out.ExitCode == 1)
	if len(out.Stderr) != 0 || !ok {
		report.setWarning("New executable returned an invalid managed-skill report.")
		return report
	}
	report.GuidanceRefresh = refreshed
	report.Status = "current"
	if out.ExitCode == 1 {
		report.setWarning(message)
	}
	return report
}

func decodeUpgradeSkills(data []byte, failed bool) (install.GuidanceRefresh, string, bool) {
	var report install.GuidanceRefresh
	var document map[string]json.RawMessage
	wantKeys := 3
	if failed {
		wantKeys++
	}
	if !utf8.Valid(data) || json.Unmarshal(data, &document) != nil || len(document) != wantKeys ||
		json.Unmarshal(document["refreshed"], &report.Refreshed) != nil || report.Refreshed == nil ||
		json.Unmarshal(document["skipped"], &report.Skipped) != nil || report.Skipped == nil ||
		json.Unmarshal(document["conflicts"], &report.Conflicts) != nil || report.Conflicts == nil {
		return install.GuidanceRefresh{}, "", false
	}
	var refreshed []map[string]json.RawMessage
	_ = json.Unmarshal(document["refreshed"], &refreshed)
	for _, item := range refreshed {
		var target *string
		var changed *bool
		if len(item) != 2 || json.Unmarshal(item["target"], &target) != nil || target == nil ||
			json.Unmarshal(item["changed"], &changed) != nil || changed == nil {
			return install.GuidanceRefresh{}, "", false
		}
	}
	for _, key := range []string{"skipped", "conflicts"} {
		var targets []*string
		_ = json.Unmarshal(document[key], &targets)
		for _, target := range targets {
			if target == nil {
				return install.GuidanceRefresh{}, "", false
			}
		}
	}
	if !failed {
		return report, "", len(report.Conflicts) == 0
	}
	var failure map[string]json.RawMessage
	var code, message *string
	if json.Unmarshal(document["error"], &failure) != nil ||
		json.Unmarshal(failure["code"], &code) != nil || code == nil ||
		json.Unmarshal(failure["message"], &message) != nil || message == nil {
		return install.GuidanceRefresh{}, "", false
	}
	return report, *message, true
}
