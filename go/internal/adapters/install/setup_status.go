package install

import (
	"embed"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

//go:embed all:claude-allowance
var claudeAllowanceFiles embed.FS

const setupSettingsLimit = 1 << 20

type SetupIntegration struct {
	Provider     string          `json:"provider"`
	SettingsPath string          `json:"settingsPath,omitempty"`
	PerLaunch    bool            `json:"perLaunch,omitempty"`
	Usage        bool            `json:"usage"`
	Diagnostic   string          `json:"diagnostic,omitempty"`
	Mod          *SetupModStatus `json:"mod,omitempty"`
}

type SetupModStatus struct {
	State                  string `json:"state"`
	WaitingForFirstSession bool   `json:"waitingForFirstSession,omitempty"`
}

type SetupStatusError struct{ Reason string }

func (e *SetupStatusError) Error() string { return e.Reason }

// ReadSetupStatus inspects only the native setup record and provider settings
// files. It never runs provider processes, provisions state or writes files.
func ReadSetupStatus(root home.Root, selected string) ([]SetupIntegration, error) {
	record, err := usage.ReadSetupRecord(root)
	if err != nil {
		return nil, err
	}
	userHome, err := invoke.UserHomeDir()
	if err != nil {
		return nil, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	providers, _ := providerGuidanceTargets(userHome, cwd, invoke.Getenv)
	rows := make([]SetupIntegration, 0, 4)
	for _, provider := range providers {
		if selected != "" && selected != provider.agent || provider.settings == "" && provider.agent != "pi" {
			continue
		}
		row, err := setupStatusRow(root, userHome, provider, record)
		if err != nil {
			var diagnostic *SetupStatusError
			if !errors.As(err, &diagnostic) || selected != "" {
				return nil, err
			}
			row.Diagnostic = provider.agent + ": " + err.Error()
		}
		if !row.Usage && row.Diagnostic == "" {
			row.Diagnostic = setupStatusUsageOff(provider.agent)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// setupStatusUsageOff is the status row's note for a provider whose
// consumption collection is off. The merged build names native's command.
// The isolated flavor refuses every setup that writes
// (ISOLATED_INSTALLATION_REFUSED), so it must not suggest one: it says that
// this build cannot turn collection on.
func setupStatusUsageOff(agent string) string {
	if !flavor.NativeCompatible {
		return agent + ": consumption collection is off; the isolated " + flavor.Binary +
			" build does not change provider settings, so it cannot be enabled here"
	}
	return agent + ": consumption collection is off; enable it with: " + flavor.Binary + " setup " + agent + " --usage"
}

func setupStatusRow(root home.Root, userHome string, provider guidanceProvider, record usage.SetupRecord) (SetupIntegration, error) {
	row := SetupIntegration{Provider: provider.agent, SettingsPath: provider.settings, PerLaunch: provider.agent == "pi"}
	if row.PerLaunch {
		for _, entry := range record.PerLaunch {
			if entry.Driver == provider.agent {
				if !entry.Usage {
					row.Usage = false
					break
				}
				row.Usage = true
			}
		}
		return row, nil
	}
	body, err := readSetupSettings(provider)
	if err != nil {
		return row, &SetupStatusError{Reason: err.Error()}
	}
	enabled, err := inspectSetupSettings(body, provider.agent)
	if err != nil {
		return row, &SetupStatusError{Reason: err.Error()}
	}
	for _, entry := range record.Hooks {
		if entry.Driver == provider.agent && entry.Settings == provider.settings && entry.Usage != nil && !*entry.Usage {
			enabled = false
			break
		}
	}
	row.Usage = enabled
	if provider.agent == "claude" {
		state, err := claudeAllowanceStatus(root, userHome, provider, enabled)
		if err != nil {
			return row, err
		}
		row.Mod = &state
	}
	return row, nil
}

func readSetupSettings(provider guidanceProvider) ([]byte, error) {
	body, _, err := readSetupSettingsEvidence(provider)
	return body, err
}

func readSetupSettingsEvidence(provider guidanceProvider) ([]byte, string, error) {
	return readSetupSettingsForTarget(provider, nil)
}

func readSetupSettingsForTarget(provider guidanceProvider, checkTarget func(string) error) ([]byte, string, error) {
	return readSetupSettingsWith(provider, checkTarget, readSetupInput)
}

func readUpgradeSetupSettings(provider guidanceProvider, checkTarget func(string) error) ([]byte, string, error) {
	return readSetupSettingsWith(provider, checkTarget, func(path string, limit int) ([]byte, error) {
		root, err := openUnlinkedSetupRoot(filepath.Dir(path))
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
		return readSetupInputEntry(dir, filepath.Base(path), limit, true)
	})
}

func readSetupSettingsWith(provider guidanceProvider, checkTarget func(string) error,
	readInput func(string, int) ([]byte, error)) ([]byte, string, error) {
	path := provider.settings
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		link, err := os.Readlink(path)
		if err != nil {
			return nil, "", err
		}
		if provider.agent != "agy" {
			return nil, "", linkedSettingsRefusal(path, link)
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, "", fmt.Errorf("Provider settings %s is a symlink to %s, which could not be resolved: %w", path, link, err)
		}
		if checkTarget != nil {
			if err := checkTarget(resolved); err != nil {
				return nil, "", err
			}
		}
		if info, err := os.Lstat(resolved); err != nil || !info.Mode().IsRegular() || !sys.FileOwnedByEffectiveUser(info) {
			return nil, "", fmt.Errorf("Provider settings %s resolves to %s, which must be a regular file owned by the current user.", path, resolved)
		}
		path = resolved
	}
	body, err := readInput(path, setupSettingsLimit)
	if err != nil {
		return nil, "", err
	}
	if !utf8.Valid(body) {
		return nil, "", errors.New("Provider settings must be UTF-8 JSON.")
	}
	return body, path, nil
}

func readSetupInput(path string, limit int) ([]byte, error) {
	refused := errors.New("Could not read a regular input file.")
	dir, err := os.Open(filepath.Dir(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, refused
	}
	defer dir.Close()
	return readSetupInputEntry(dir, filepath.Base(path), limit, false)
}

func readSetupInputEntry(dir *os.File, name string, limit int, requireOwnedSettings bool) ([]byte, error) {
	refused := errors.New("Could not read a regular input file.")
	file, err := sys.OpenEntryNoFollow(dir, name, os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, refused
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, refused
	}
	if requireOwnedSettings && (!sys.FileOwnedByEffectiveUser(info) || info.Mode().Perm()&0111 != 0) {
		return nil, errors.New("Recorded settings must be a user-owned non-executable file.")
	}
	body, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return nil, refused
	}
	if len(body) > limit {
		return nil, errors.New("File exceeds the input bound.")
	}
	return body, nil
}

func claudeAllowanceMod(provider guidanceProvider) (providerMod, error) {
	mod := providerMod{target: filepath.Join(provider.directory, "tmt-allowance")}
	for _, name := range []string{".claude-plugin/plugin.json", "hooks/hooks.json", "hooks/register.mjs"} {
		body, err := claudeAllowanceFiles.ReadFile("claude-allowance/" + name)
		if err != nil {
			return providerMod{}, err
		}
		mod.files = append(mod.files, providerModFile{name: name, body: body})
	}
	return mod, nil
}

func claudeAllowanceStatus(root home.Root, userHome string, provider guidanceProvider, usageEnabled bool) (SetupModStatus, error) {
	mod, err := claudeAllowanceMod(provider)
	if err != nil {
		return SetupModStatus{}, err
	}
	state, err := mod.state()
	status := SetupModStatus{State: string(state)}
	if err != nil || !usageEnabled || state != modCurrent && state != modStale {
		return status, err
	}
	accountFile := filepath.Join(userHome, ".claude.json")
	if invoke.Getenv("CLAUDE_CONFIG_DIR") != "" {
		accountFile = filepath.Join(filepath.Dir(provider.settings), ".claude.json")
	}
	status.WaitingForFirstSession = !hasClaudeAllowance(root, accountFile)
	return status, nil
}

func hasClaudeAllowance(root home.Root, accountFile string) bool {
	// Only the account UUID is needed to correlate the already pushed row.
	var metadata struct {
		OAuthAccount struct {
			UUID string `json:"accountUuid"`
		} `json:"oauthAccount"`
	}
	body, err := readSetupInput(accountFile, setupSettingsLimit)
	if err != nil || json.Unmarshal(body, &metadata) != nil || strings.TrimSpace(metadata.OAuthAccount.UUID) == "" {
		return false
	}
	type window struct {
		Minutes  *uint64  `json:"windowMinutes"`
		Used     *float64 `json:"usedPercent"`
		ResetsAt *uint64  `json:"resetsAtMs"`
		Observed *uint64  `json:"observedAtMs"`
	}
	type reading struct {
		Provider   string   `json:"provider"`
		ObservedAt *uint64  `json:"observedAtMs"`
		Windows    []window `json:"windows"`
		Account    *struct {
			Key   *string `json:"key"`
			Label *string `json:"label"`
		} `json:"account"`
	}
	var store struct {
		Version  uint8              `json:"version"`
		Accounts map[string]reading `json:"accounts"`
	}
	body, err = readSetupInput(filepath.Join(root.Dir, "claude", "allowance.json"), 8<<10)
	if err != nil || json.Unmarshal(body, &store, json.RejectUnknownMembers(true)) != nil ||
		store.Version != 1 && store.Version != 2 {
		return false
	}
	for _, value := range store.Accounts {
		if value.ObservedAt == nil || value.Windows == nil ||
			value.Account != nil && (value.Account.Key == nil || value.Account.Label == nil) {
			return false
		}
		for _, window := range value.Windows {
			if window.Minutes == nil || window.Used == nil || window.ResetsAt == nil {
				return false
			}
		}
	}
	_, present := store.Accounts[metadata.OAuthAccount.UUID]
	return present
}

// linkedSettingsRefusal is native setup/publication.rs read_settings's
// refusal of a provider settings file that is itself a symlink.
func linkedSettingsRefusal(path, link string) error {
	return fmt.Errorf("Provider settings %s is a symlink to %s; TMT will not follow or replace it. Edit the target manually to add or remove TMT hooks, preserving your other settings; relative targets are relative to the link directory. Review the target and make a byte-exact backup before editing.", path, link)
}
