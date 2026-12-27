package install

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

type integrationRefreshStatus string

const (
	integrationNeedsApproval integrationRefreshStatus = "needsApproval"
	integrationSkipped       integrationRefreshStatus = "skipped"
)

type integrationRefreshRefusal struct {
	Status   integrationRefreshStatus
	Reason   string
	Message  string
	NextStep string
}

// RecordedIntegrationPlan carries frozen settings and consent for a later
// publication fence. A refusal carries no proposed settings write.
type RecordedIntegrationPlan struct {
	consent usage.SetupHookConsent
	file    *setupFilePlan
	usage   bool
	refusal *integrationRefreshRefusal
}

// PlanRecordedIntegrations reads only existing consent and its exact settings.
// It does not discover providers, provision any files or acquire write locks.
func PlanRecordedIntegrations(root home.Root) ([]RecordedIntegrationPlan, error) {
	record, err := usage.ReadSetupRecord(root)
	if err != nil {
		return nil, err
	}
	sortSetupHooks(record.Hooks)
	entries := slices.CompactFunc(record.Hooks, sameSetupHook)
	plans := make([]RecordedIntegrationPlan, 0, len(entries))
	for _, entry := range entries {
		plans = append(plans, planRecordedIntegration(entries, entry))
	}
	return plans, nil
}

var setupConsentChanged = errors.New("Setup consent changed during refresh; review setup again.")

// ApplyRecordedIntegration holds the exact recorded approval through settings
// publication. As in native setup/record.rs::refresh, legacy refusal of usage
// is committed before adding a Stop hook and survives a settings write error.
func ApplyRecordedIntegration(root home.Root, plan RecordedIntegrationPlan) (changed bool, err error) {
	if plan.file == nil {
		return false, errors.New("Provider setup approval is required before refresh.")
	}
	err = withSetupRecordLock(root, func(state *os.Root, dir *os.File, record usage.SetupRecord) error {
		index := slices.IndexFunc(record.Hooks, func(entry usage.SetupHookConsent) bool {
			return sameIntegration(entry, plan.consent)
		})
		if index < 0 || !sameSetupHook(record.Hooks[index], plan.consent) {
			return setupConsentChanged
		}
		if plan.consent.Usage == nil && !plan.usage {
			disabled := false
			record.Hooks[index].Usage = &disabled
			sortSetupHooks(record.Hooks)
			record.Hooks = slices.CompactFunc(record.Hooks, sameSetupHook)
			if err := writeSetupRecord(state, dir, record); err != nil {
				return err
			}
		}
		if _, err := plan.file.apply(); err != nil {
			return err
		}
		changed = !bytes.Equal(plan.file.before, plan.file.after)
		return nil
	})
	return changed, err
}

func planRecordedIntegration(entries []usage.SetupHookConsent, entry usage.SetupHookConsent) RecordedIntegrationPlan {
	plan := RecordedIntegrationPlan{consent: entry}
	settingsName := setupSettingsName(entry.Driver)
	if settingsName == "" {
		plan.refusal = &integrationRefreshRefusal{integrationSkipped, "unsupported_driver",
			"The recorded driver does not support provider setup.", flavor.Binary + " setup"}
		return plan
	}
	next := flavor.Binary + " setup " + entry.Driver
	refuse := func(status integrationRefreshStatus, reason, message string) RecordedIntegrationPlan {
		plan.refusal = &integrationRefreshRefusal{status, reason, message, next}
		return plan
	}
	if entry.Settings != filepath.Clean(entry.Settings) || filepath.Base(entry.Settings) != settingsName {
		return refuse(integrationSkipped, "settings_unavailable", "The record does not name an approved provider settings file.")
	}
	provider := guidanceProvider{guidanceTarget: guidanceTarget{agent: entry.Driver}, settings: entry.Settings}
	before, target, err := readRecordedIntegrationSettings(provider)
	if err != nil {
		return refuse(integrationSkipped, "settings_unavailable", err.Error())
	}
	if before == nil {
		return refuse(integrationNeedsApproval, "missing_settings", "Recorded settings are missing; setup approval is required to recreate them.")
	}
	owned, stop, err := verifyRecordedIntegrationHooks(before, entry)
	if err != nil {
		if errors.Is(err, editedSetupHook) {
			return refuse(integrationNeedsApproval, "edited_hook", err.Error())
		}
		return refuse(integrationNeedsApproval, "invalid_settings", err.Error())
	}
	if !owned {
		return refuse(integrationNeedsApproval, "unowned_settings", "No exact TMT hooks remain in the recorded settings; review setup before installing them again.")
	}
	// Refresh retains the answer hook even when usage collection is disabled.
	after, _, err := planSetupDocument(before, entry.Driver, entry.Launcher, false, false)
	if err != nil {
		if errors.Is(err, editedSetupHook) {
			return refuse(integrationNeedsApproval, "edited_hook", err.Error())
		}
		return refuse(integrationNeedsApproval, "invalid_settings", err.Error())
	}
	plan.usage = recordedIntegrationUsage(entries, entry, stop)
	// A linked file is published as setup does it: only while the link still
	// leads to the target that was read.
	direct := target == entry.Settings
	plan.file = &setupFilePlan{
		provider: provider, target: target, before: before, after: after, stopBefore: stop, strictPaths: direct, recorded: direct,
	}
	plan.file.pinSetupDirectory()
	return plan
}

func sameIntegration(a, b usage.SetupHookConsent) bool {
	return a.For(b.Driver, b.Settings)
}

func recordedIntegrationUsage(entries []usage.SetupHookConsent, entry usage.SetupHookConsent, stop bool) bool {
	choice := slices.IndexFunc(entries, func(other usage.SetupHookConsent) bool { return sameIntegration(other, entry) })
	configured := entries[choice].Usage
	if slices.ContainsFunc(entries, func(other usage.SetupHookConsent) bool {
		return sameIntegration(other, entry) && other.Usage != nil && !*other.Usage
	}) {
		return false
	}
	if configured != nil {
		return *configured
	}
	return stop
}

// readRecordedIntegrationSettings reads a recorded settings file through
// whatever is above it, as native read_settings does (setup/publication.rs
// :102-112). A settings file that is a link itself is followed for Agy only, as
// setup does, and refused for the others. target is the file that was read.
func readRecordedIntegrationSettings(provider guidanceProvider) (body []byte, target string, err error) {
	path := provider.settings
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return readSetupSettingsEvidence(provider)
	}
	body, err = readUnlinkedIntegrationSettings(path)
	return body, path, err
}

func readUnlinkedIntegrationSettings(path string) ([]byte, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	before, err := readSetupInputEntry(dir, filepath.Base(path), setupSettingsLimit, true)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(before) {
		return nil, errors.New("Provider settings must be UTF-8 JSON.")
	}
	return before, nil
}

func verifyRecordedIntegrationHooks(body []byte, entry usage.SetupHookConsent) (owned, stop bool, err error) {
	container, events := setupHookEvents(entry.Driver)
	fields, err := setupHookObject(body)
	if err != nil || fields[container] == nil {
		return false, false, err
	}
	hooks, err := setupHookObject(fields[container])
	if err != nil {
		return false, false, err
	}
	for _, event := range append(events, setupHookEvent{name: "Stop"}) {
		launcher, err := setupEventLauncher(hooks[event.name], entry.Driver, event.matcher)
		if err != nil {
			return false, false, err
		}
		if launcher == "" {
			continue
		}
		if launcher != entry.Launcher {
			return false, false, editedSetupHook
		}
		owned = true
		stop = stop || event.name == "Stop"
	}
	return owned, stop, nil
}
