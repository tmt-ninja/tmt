package install

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const setupRecordName = "setup-record.json"

// ClaudeAllowancePurpose is the shared description in setup previews.
const ClaudeAllowancePurpose = "Claude Code mod that hands its rate-limit windows to tmt, so allowance figures stay fresh"

// SetupPlan freezes one provider's settings and consent choice for review.
type SetupPlan struct {
	file                  setupFilePlan
	root                  home.Root
	launcher              string
	removing, usageBefore bool
	usageAfter            bool
	perLaunch             bool
	launchChanged         bool
	allowance             *providerMod
	allowanceBefore       providerModState
}

// SetupChange carries the native settings publication report.
type SetupChange struct {
	Provider     string          `json:"provider"`
	Changed      bool            `json:"changed"`
	Removed      bool            `json:"removed"`
	SettingsPath string          `json:"settingsPath"`
	Launcher     string          `json:"launcher"`
	Backup       *string         `json:"backup"`
	Usage        bool            `json:"usage"`
	PerLaunch    bool            `json:"perLaunch,omitempty"`
	Diagnostic   string          `json:"diagnostic,omitempty"`
	Warnings     []string        `json:"warnings,omitempty"`
	Mod          *SetupModChange `json:"mod,omitempty"`
}

type SetupModChange struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Note   string `json:"note,omitempty"`
}

// SetupModBlocked is native ModOutcome::Blocked's label: the mod's path
// holds something that is not TMT's, so it was left and nothing installed.
const SetupModBlocked = "blocked"

const claudeAllowanceActivation = "Usage appears once a Claude session starts with the mod: run /reload-plugins in any Claude session, or start a new one. One session per account is enough."

type SetupRecordUpdateError struct {
	Err       error
	PerLaunch bool
}

func (e *SetupRecordUpdateError) Error() string {
	if e.PerLaunch {
		return "The setup record could not be updated: " + e.Err.Error()
	}
	return "The provider settings were updated, but the setup record could not be: " + e.Err.Error()
}
func (e *SetupRecordUpdateError) Unwrap() error { return e.Err }

// PlanFileSetup reads the selected provider's native hooks file and setup record.
func PlanFileSetup(root home.Root, selected string, removing bool, requested *bool) (SetupPlan, error) {
	switch selected {
	case "claude", "codex", "agy":
	default:
		return SetupPlan{}, errors.New("This provider does not support file setup in this build.")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return SetupPlan{}, err
	}
	launcher, err := findSetupLauncher(cwd, strings.Split(invoke.Getenv("PATH"), string(os.PathListSeparator)))
	if err != nil {
		return SetupPlan{}, err
	}
	userHome, err := invoke.UserHomeDir()
	if err != nil {
		return SetupPlan{}, err
	}
	providers, _ := providerGuidanceTargets(userHome, cwd, invoke.Getenv)
	index := slices.IndexFunc(providers, func(p guidanceProvider) bool { return p.agent == selected })
	provider := providers[index]
	record, err := usage.ReadSetupRecord(root)
	if err != nil {
		return SetupPlan{}, err
	}
	sortSetupHooks(record.Hooks)
	plan := SetupPlan{root: root, launcher: launcher, removing: removing}
	if selected == "claude" {
		if err := confirmClaudeSetupPaths(provider.settings); err != nil {
			return SetupPlan{}, err
		}
		mod, err := claudeAllowanceMod(provider)
		if err != nil {
			return SetupPlan{}, err
		}
		mod.strictTree = true
		state, err := mod.state()
		if err != nil {
			return SetupPlan{}, err
		}
		plan.allowance, plan.allowanceBefore = &mod, state
	}
	return planFileSetupHooks(plan, provider, record.Hooks, requested, nil)
}

func findSetupLauncher(cwd string, path []string) (string, error) {
	for _, dir := range path {
		candidate := filepath.Join(absoluteFrom(cwd, dir), flavor.Binary)
		if invoke.IsExecutable(candidate) {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("Put the stable %s launcher on PATH before setup.", flavor.Binary)
}

func planFileSetupHooks(plan SetupPlan, provider guidanceProvider, hooks []usage.SetupHookConsent,
	requested *bool, checkTarget func(string) error) (SetupPlan, error) {
	explicitUsage, hasChoice := true, requested != nil
	if hasChoice {
		explicitUsage = *requested
	}
	legacy, optedOut := false, false
	for _, hook := range hooks {
		if hook.Driver != provider.agent || hook.Settings != provider.settings {
			continue
		}
		optedOut = optedOut || hook.Usage != nil && !*hook.Usage
	}
	if !hasChoice {
		if i := slices.IndexFunc(hooks, func(h usage.SetupHookConsent) bool {
			return h.Driver == provider.agent && h.Settings == provider.settings
		}); i >= 0 {
			previous := hooks[i]
			legacy = previous.Usage == nil
			if !legacy {
				explicitUsage = *previous.Usage
			}
		}
	}
	file, err := prepareSetupFile(provider, plan.launcher, plan.removing, legacy, checkTarget)
	if err != nil {
		return SetupPlan{}, err
	}
	file.strictPaths = provider.agent == "claude"
	if file.strictPaths {
		file.pinSetupDirectory()
	}
	plan.file = file
	plan.usageBefore = file.stopBefore && !optedOut
	plan.usageAfter = !plan.removing && (legacy && plan.usageBefore || !legacy && explicitUsage)
	return plan, nil
}

// PlanPiSetup reads only the native per-launch consent record.
func PlanPiSetup(root home.Root, removing bool, requested *bool) (SetupPlan, error) {
	record, err := usage.ReadSetupRecord(root)
	if err != nil {
		return SetupPlan{}, err
	}
	sortSetupLaunchChoices(record.PerLaunch)
	plan, _ := planPiSetup(root, record.PerLaunch, removing, requested)
	return plan, nil
}

func planPiSetup(root home.Root, choices []usage.SetupLaunchConsent, removing bool, requested *bool) (SetupPlan, *bool) {
	enabled := true
	var before *bool
	index := slices.IndexFunc(choices, func(entry usage.SetupLaunchConsent) bool {
		return entry.Driver == "pi"
	})
	if index >= 0 {
		enabled = choices[index].Usage
		before = new(enabled)
	}
	if requested != nil {
		enabled = *requested
	}
	changed := before == nil || *before != enabled
	if removing {
		changed = index >= 0
		enabled = false
	}
	return SetupPlan{root: root, removing: removing, usageAfter: enabled, perLaunch: true, launchChanged: changed}, before
}

func (p SetupPlan) Preview() SetupChange {
	changes := SetupChange{Provider: p.file.provider.agent, SettingsPath: p.file.provider.settings,
		Launcher: p.launcher, Removed: p.removing, Usage: p.usageAfter,
		Changed: !bytes.Equal(p.file.before, p.file.after)}
	if p.perLaunch {
		changes.Provider = "pi"
		changes.PerLaunch = true
		changes.Changed = p.launchChanged
	}
	if !changes.Usage {
		changes.Diagnostic = fmt.Sprintf("%s: consumption collection is off; enable it with: %s setup %s --usage",
			changes.Provider, flavor.Binary, changes.Provider)
	}
	return changes
}

func (p SetupPlan) Events() string {
	_, events := setupHookEvents(p.file.provider.agent)
	names := make([]string, 0, len(events)+1)
	lifecycleCount := len(setupLifecycle)
	if p.file.provider.agent == "agy" {
		lifecycleCount = 2 // Native NamedHooksJson: SessionStart and PreInvocation.
	}
	for i, event := range events {
		name := event.name
		if i >= lifecycleCount {
			name += " (activity only)"
		}
		names = append(names, name)
	}
	if !p.removing || p.file.stopBefore {
		usage := p.usageAfter || p.removing && p.usageBefore
		stop := "Stop (turn end: activity and chat answers, no usage data)"
		if usage {
			stop = "Stop (context usage, consumption, activity and recent responses)"
		}
		names = append(names, stop)
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1] + " hooks"
}

func (p SetupPlan) PreviewPath() string {
	if p.perLaunch {
		return filepath.Join(p.root.Dir, setupRecordName)
	}
	if p.file.provider.settings == p.file.target {
		return p.file.target
	}
	return p.file.provider.settings + " -> " + p.file.target
}

func (p SetupPlan) BackupDirectory() string {
	if p.file.before == nil || !p.Preview().Changed {
		return ""
	}
	_, directory := p.SettingsPreviewPaths()
	return directory
}

// SettingsPreviewPaths returns the resolved settings target and the backup
// directory for a file hook, including when the settings file is absent.
func (p SetupPlan) SettingsPreviewPaths() (target, backupDirectory string) {
	if p.file.provider.settings == "" {
		return "", ""
	}
	return p.file.target, filepath.Join(filepath.Dir(p.file.provider.settings), setupBackupDirectory)
}

// BackupWarning reads the advisory for this file hook's backup directory.
func (p SetupPlan) BackupWarning() string {
	if p.file.provider.settings == "" {
		return ""
	}
	return setupBackupWarning(p.file.provider.settings)
}

// confirmClaudeSetupPaths is what Claude's setup and refresh routes ask of
// the paths beside the settings. A link ABOVE them (a dotfiles-managed
// ~/.claude) is followed, as native does (Ben's decision 12-08). The three
// entries themselves are not: native refuses a settings file that is a link
// (read_settings), and Go refuses a linked backup directory or lock here,
// before anything is written, where native refuses them later.
func confirmClaudeSetupPaths(settings string) error {
	parent := filepath.Dir(settings)
	if info, err := os.Lstat(settings); err == nil && info.Mode()&os.ModeSymlink != 0 {
		link, err := os.Readlink(settings)
		if err != nil {
			return err
		}
		return linkedSettingsRefusal(settings, link)
	}
	for _, path := range []string{filepath.Join(parent, setupBackupDirectory), filepath.Join(parent, ".tmt-setup.lock")} {
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("Refusing linked Claude setup path: %s", path)
		}
	}
	return nil
}

// confirmUnlinkedSetupPaths adds the refusal of a link anywhere above the
// settings, for a provider whose recorded settings are not followed through
// one (followsLinkedSetupAncestors).
func confirmUnlinkedSetupPaths(settings string) error {
	if err := requireUnlinkedSetupPath(filepath.Dir(settings)); err != nil {
		return err
	}
	return confirmClaudeSetupPaths(settings)
}

func (p SetupPlan) AllowancePreview() string {
	if p.allowance == nil {
		return ""
	}
	if p.usageAfter && p.allowanceBefore == modForeign {
		return fmt.Sprintf("Leaves %s as it is: it is not TMT's, so the claude mod is not installed.", p.allowance.target)
	}
	if !p.usageAfter && p.allowanceBefore == modForeign {
		return ""
	}
	if p.usageAfter && p.allowanceBefore != modCurrent {
		return fmt.Sprintf("claude mod: %s. TMT keeps a managed copy in %s; turning usage off, --remove and uninstall remove it.", ClaudeAllowancePurpose, p.allowance.target)
	}
	if !p.usageAfter && p.allowanceBefore != modAbsent {
		return fmt.Sprintf("Removes TMT's managed claude mod in %s.", p.allowance.target)
	}
	return ""
}

func (p SetupPlan) applyAllowance() (*SetupModChange, error) {
	mod := p.allowance
	state, err := mod.state()
	if err != nil {
		return nil, err
	}
	// Native pending (setup/provider_mod.rs :277-300) and apply (:251-272):
	// a directory that is not TMT's is left as it is. With usage on the mod
	// is blocked and setup says so; with usage off or --remove there is
	// nothing to do and nothing is said.
	if p.allowanceBefore == modForeign {
		if !p.usageAfter {
			return nil, nil
		}
		return &SetupModChange{Path: mod.target, Status: SetupModBlocked}, nil
	}
	if p.usageAfter {
		if p.allowanceBefore == modCurrent {
			return nil, nil
		}
		if state == modForeign {
			return &SetupModChange{Path: mod.target, Status: SetupModBlocked}, nil
		}
		change := &SetupModChange{Path: mod.target, Status: "installed", Note: claudeAllowanceActivation}
		if state == modCurrent {
			return change, nil
		}
		if state == modStale {
			change.Status = "refreshed"
		}
		return change, mod.publish(state)
	}
	if p.allowanceBefore == modAbsent {
		return nil, nil
	}
	change := &SetupModChange{Path: mod.target, Status: "removed"}
	// A copy that is gone, or a path that turned into something not TMT's
	// since the plan, is native's Removed without a write (apply :270).
	if state == modAbsent || state == modForeign {
		return change, nil
	}
	return change, mod.removeClaudeSetup(true)
}

// Apply publishes settings first, then adopts their exact launcher and usage
// choice in the native setup record.
func (p SetupPlan) Apply() (SetupChange, error) {
	result := p.Preview()
	if p.perLaunch {
		err := updateSetupRecord(p.root, func(record *usage.SetupRecord) {
			record.PerLaunch = slices.DeleteFunc(record.PerLaunch, func(entry usage.SetupLaunchConsent) bool {
				return entry.Driver == result.Provider
			})
			if !p.removing {
				record.PerLaunch = append(record.PerLaunch, usage.SetupLaunchConsent{Driver: result.Provider, Usage: result.Usage})
			}
		})
		if err != nil {
			return SetupChange{}, &SetupRecordUpdateError{Err: err, PerLaunch: true}
		}
		return result, nil
	}
	if p.allowance != nil {
		if err := confirmClaudeSetupPaths(p.file.provider.settings); err != nil {
			return SetupChange{}, err
		}
		state, err := p.allowance.state()
		if err != nil {
			return SetupChange{}, err
		}
		if state != p.allowanceBefore {
			return SetupChange{}, errors.New("The Claude allowance module changed after planning; run setup again.")
		}
	}
	entry := usage.SetupHookConsent{Driver: result.Provider, Settings: result.SettingsPath,
		Launcher: result.Launcher, Usage: &result.Usage}
	remember := func(record *usage.SetupRecord) {
		rememberSetupHook(record, entry, p.removing)
	}
	applySettings := func() error {
		backup, err := p.file.apply()
		if backup != "" {
			result.Backup = &backup
		}
		return err
	}
	if p.file.newScope {
		err := changeSetupRecord(p.root, func(record *usage.SetupRecord) error {
			if slices.ContainsFunc(record.Hooks, func(h usage.SetupHookConsent) bool {
				return sameIntegration(h, entry)
			}) {
				return errors.New("Provider scope changed after approval; review setup again.")
			}
			if err := applySettings(); err != nil {
				return err
			}
			remember(record)
			return nil
		})
		if err != nil {
			return SetupChange{}, err
		}
	} else {
		if err := applySettings(); err != nil {
			return SetupChange{}, err
		}
		if err := updateSetupRecord(p.root, remember); err != nil {
			return SetupChange{}, &SetupRecordUpdateError{Err: err}
		}
	}
	if p.allowance != nil {
		mod, err := p.applyAllowance()
		if err != nil {
			return SetupChange{}, fmt.Errorf("The claude hooks were updated, but the mod could not be: %w", err)
		}
		result.Mod = mod
	}
	if warning := setupBackupWarning(result.SettingsPath); warning != "" {
		result.Warnings = []string{warning}
	}
	return result, nil
}

func rememberSetupHook(record *usage.SetupRecord, entry usage.SetupHookConsent, removing bool) {
	record.Hooks = slices.DeleteFunc(record.Hooks, func(h usage.SetupHookConsent) bool {
		return h.Driver == entry.Driver && h.Settings == entry.Settings
	})
	if !removing {
		record.Hooks = append(record.Hooks, entry)
	}
}

func sortSetupHooks(hooks []usage.SetupHookConsent) {
	slices.SortFunc(hooks, func(a, b usage.SetupHookConsent) int {
		// Native's derived order of RecordedHooks (setup/record.rs :17-26):
		// settings and launcher are paths, ordered by components.
		return cmp.Or(cmp.Compare(a.Driver, b.Driver), core.ComparePaths(a.Settings, b.Settings),
			core.ComparePaths(a.Launcher, b.Launcher), cmp.Compare(setupUsageOrder(a.Usage), setupUsageOrder(b.Usage)))
	})
}

func setupUsageOrder(use *bool) int {
	if use == nil {
		return -1
	}
	if *use {
		return 1
	}
	return 0
}

func sortSetupLaunchChoices(entries []usage.SetupLaunchConsent) {
	slices.SortFunc(entries, func(a, b usage.SetupLaunchConsent) int {
		return cmp.Or(cmp.Compare(a.Driver, b.Driver),
			cmp.Compare(setupUsageOrder(&a.Usage), setupUsageOrder(&b.Usage)))
	})
}

func updateSetupRecord(root home.Root, change func(*usage.SetupRecord)) error {
	return changeSetupRecord(root, func(record *usage.SetupRecord) error {
		change(record)
		return nil
	})
}

func changeSetupRecord(root home.Root, change func(*usage.SetupRecord) error) error {
	if err := os.MkdirAll(root.Dir, 0700); err != nil {
		return err
	}
	return withSetupRecordLock(root, func(state *os.Root, dir *os.File, record usage.SetupRecord) error {
		before := usage.SetupRecord{Hooks: slices.Clone(record.Hooks), PerLaunch: slices.Clone(record.PerLaunch)}
		if err := change(&record); err != nil {
			return err
		}
		sortSetupHooks(record.Hooks)
		sortSetupLaunchChoices(record.PerLaunch)
		if slices.EqualFunc(before.Hooks, record.Hooks, sameSetupHook) && slices.Equal(before.PerLaunch, record.PerLaunch) {
			return nil
		}
		return writeSetupRecord(state, dir, record)
	})
}

func sameSetupHook(a, b usage.SetupHookConsent) bool {
	return sameIntegration(a, b) && a.Launcher == b.Launcher &&
		setupUsageOrder(a.Usage) == setupUsageOrder(b.Usage)
}

func withSetupRecordLock(root home.Root, work func(*os.Root, *os.File, usage.SetupRecord) error) error {
	state, err := os.OpenRoot(root.Dir)
	if err != nil {
		return err
	}
	defer state.Close()
	dir, err := state.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	lock, err := sys.OpenEntryNoFollow(dir, "setup-record.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if info, err := lock.Stat(); err != nil || !info.Mode().IsRegular() || !sys.FileOwnedByEffectiveUser(info) {
		return errors.New("Publication lock is not a regular file.")
	}
	held, err := sys.TryLockExclusive(lock)
	if err != nil {
		return err
	}
	if !held {
		return errors.New(publicationLockHeld())
	}

	record, err := usage.ReadSetupRecordIn(dir)
	if err != nil {
		return err
	}
	sortSetupHooks(record.Hooks)
	record.Hooks = slices.CompactFunc(record.Hooks, sameSetupHook)
	sortSetupLaunchChoices(record.PerLaunch)
	record.PerLaunch = slices.Compact(record.PerLaunch)
	return work(state, dir, record)
}

func writeSetupRecord(state *os.Root, dir *os.File, record usage.SetupRecord) error {
	if record.Hooks == nil {
		record.Hooks = []usage.SetupHookConsent{}
	}
	path := filepath.Join(state.Name(), setupRecordName)
	invalid := func() error {
		return fmt.Errorf("The setup record is invalid; it was preserved for inspection: %s", path)
	}
	if len(record.Hooks) > 64 || len(record.PerLaunch) > 64 {
		return invalid()
	}
	var out bytes.Buffer
	if err := output.EncodeJSON(&out, struct {
		Version   int                        `json:"version"`
		Hooks     []usage.SetupHookConsent   `json:"hooks"`
		PerLaunch []usage.SetupLaunchConsent `json:"perLaunch,omitempty"`
	}{1, record.Hooks, record.PerLaunch}, "  "); err != nil {
		return err
	}
	raw := bytes.TrimSuffix(out.Bytes(), []byte("\n"))
	if len(raw) > 65_536 {
		return invalid()
	}
	stage := ".setup-record-" + installUUID()
	defer state.Remove(stage)
	if err := writeStagedNativeFile(state, stage, raw, 0600); err != nil {
		return err
	}
	if err := state.Rename(stage, setupRecordName); err != nil {
		return err
	}
	return dir.Sync()
}

func setupBackupWarning(settings string) string {
	directory := filepath.Join(filepath.Dir(settings), setupBackupDirectory)
	f, err := os.Open(directory)
	if err != nil {
		return ""
	}
	defer f.Close()
	count := 0
	for count <= 32 {
		names, err := f.Readdirnames(64)
		for _, name := range names {
			if utf8.ValidString(name) && strings.HasPrefix(name, "settings.tmt-backup-") && strings.HasSuffix(name, ".json") {
				count++
			}
		}
		if err != nil {
			if err != io.EOF {
				return ""
			}
			break
		}
	}
	if count <= 32 {
		return ""
	}
	return fmt.Sprintf("More than 32 settings backups in %s. Review recovery copies and manually remove only those you no longer need; TMT never deletes or migrates backups automatically.", directory)
}
