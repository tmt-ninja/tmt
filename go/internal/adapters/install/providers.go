package install

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

type guidanceProvider struct {
	guidanceTarget
	config   []string
	settings string
}

type GuidedSetupProviderState string

const (
	GuidedSetupProviderPresent    GuidedSetupProviderState = "present"
	GuidedSetupProviderConfigOnly GuidedSetupProviderState = "config-only"
	GuidedSetupProviderBroken     GuidedSetupProviderState = "broken"
	GuidedSetupProviderAbsent     GuidedSetupProviderState = "absent"
)

type GuidedSetupProvider struct {
	Provider string
	State    GuidedSetupProviderState
	Reason   string
}

// DetectGuidedSetupProviders mirrors the filesystem-only native Registry
// detection in built-in order. Its inputs come from an invocation snapshot.
func DetectGuidedSetupProviders(userHome, cwd string, path []string, getenv func(string) string) []GuidedSetupProvider {
	providers, _ := providerGuidanceTargets(userHome, cwd, getenv)
	return detectGuidedSetupProviders(providers, cwd, path)
}

func detectGuidedSetupProviders(providers []guidanceProvider, cwd string, path []string) []GuidedSetupProvider {
	rows := make([]GuidedSetupProvider, 0, len(providers))
	for _, provider := range providers {
		row := GuidedSetupProvider{Provider: provider.agent}
		if command := findProviderCommand(cwd, path, provider.agent); command != "" {
			if invoke.IsExecutable(command) {
				row.State = GuidedSetupProviderPresent
			} else {
				row.State, row.Reason = GuidedSetupProviderBroken, "it is not executable"
			}
		} else if slices.ContainsFunc(provider.config, func(path string) bool {
			info, err := os.Stat(path)
			return err == nil && info.IsDir()
		}) {
			row.State = GuidedSetupProviderConfigOnly
		} else {
			row.State = GuidedSetupProviderAbsent
		}
		rows = append(rows, row)
	}
	return rows
}

// InstallProviderGuidance uses only the built-in skill destinations. It
// captures the provider environment before publishing any of them. The name
// is the operand as typed: native matches it without case and reports it as is.
func InstallProviderGuidance(ctx context.Context, root home.Root, name string, force bool) (GuidanceReport, error) {
	userHome, err := invoke.UserHomeDir()
	if err != nil {
		return GuidanceReport{}, fmt.Errorf("Skill installation failed: %w", err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return GuidanceReport{}, fmt.Errorf("Skill installation failed: %w", err)
	}
	path := searchPath()
	providers, shared := providerGuidanceTargets(userHome, cwd, invoke.Getenv)
	var targets []guidanceTarget
	for _, provider := range providers {
		if strings.EqualFold(name, "all") || strings.EqualFold(name, provider.agent) || name == "" && provider.detected(cwd, path) {
			targets = append(targets, provider.guidanceTarget)
		}
	}
	if len(targets) == 0 {
		if name != "" {
			return GuidanceReport{}, fmt.Errorf("Skill installation failed: Unknown agent: %s", name)
		}
		targets = append(targets, guidanceTarget{directory: shared})
	}
	report, err := publishGuidance(root, targets, force, false)
	if err == nil && slices.ContainsFunc(report.Installed, func(item GuidePublication) bool {
		return item.Agent == "claude"
	}) {
		report.PickerHint = claudePickerHint(ctx, cwd, findProviderCommand(cwd, path, "claude"))
	}
	return report, err
}

// DetectedGuidanceAgent follows the native Registry::detect Present branch.
func DetectedGuidanceAgent(searchPath string) string {
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	path := strings.Split(searchPath, string(os.PathListSeparator))
	for _, driver := range drivers.NativeExecutables() {
		if invoke.IsExecutable(findProviderCommand(cwd, path, driver)) {
			return driver
		}
	}
	return ""
}

func setupSettingsName(driver string) string {
	switch driver {
	case "claude":
		return "settings.json"
	case "codex", "agy":
		return "hooks.json"
	default:
		return ""
	}
}

func providerGuidanceTargets(userHome, cwd string, getenv func(string) string) ([]guidanceProvider, string) {
	providerHome := func(variable, fallback string) string {
		if path := getenv(variable); path != "" {
			return absoluteFrom(cwd, path)
		}
		return filepath.Join(userHome, fallback)
	}
	claude := providerHome("CLAUDE_CONFIG_DIR", ".claude")
	codex := filepath.Join(userHome, ".codex")
	agents := filepath.Join(userHome, ".agents")
	codexHome := providerHome("CODEX_HOME", ".codex")
	codexConfigs := []string{codex}
	if codexHome != agents && codexHome != codex {
		codexConfigs = append(codexConfigs, codexHome)
	}
	gemini := filepath.Join(userHome, ".gemini")
	agy := filepath.Join(gemini, "config")
	agyConfigs := []string{agy}
	if configured := getenv("ANTIGRAVITY_APP_DATA_DIR"); configured != "" {
		agyConfigs = append(agyConfigs, absoluteFrom(cwd, configured))
	}
	pi := piAgentDirectory(userHome, cwd, getenv("PI_CODING_AGENT_DIR"))
	xdg := providerHome("XDG_CONFIG_HOME", ".config")
	openCode := filepath.Join(xdg, "opencode")
	if configured := getenv("OPENCODE_CONFIG_DIR"); configured != "" {
		openCode = absoluteFrom(cwd, configured)
	}
	shared := filepath.Join(agents, "skills")
	return []guidanceProvider{
		{guidanceTarget{agent: "claude", directory: filepath.Join(claude, "skills"), legacy: []string{filepath.Join(claude, "commands", "team.md")}}, []string{claude}, filepath.Join(claude, setupSettingsName("claude"))},
		{guidanceTarget{agent: "codex", directory: shared, formerDirectories: []string{
			filepath.Join(codexHome, "skills"), filepath.Join(codex, "skills"),
		}}, codexConfigs, filepath.Join(codexHome, setupSettingsName("codex"))},
		{guidanceTarget{agent: "gemini", directory: shared}, []string{gemini}, ""},
		{guidanceTarget{agent: "agy", directory: filepath.Join(agy, "skills")}, agyConfigs, filepath.Join(agy, setupSettingsName("agy"))},
		{guidanceTarget{agent: "pi", directory: filepath.Join(pi, "skills")}, []string{pi}, ""},
		{guidanceTarget{agent: "opencode", directory: shared}, []string{openCode}, ""},
		{guidanceTarget{agent: "muse", directory: shared}, []string{filepath.Join(userHome, ".config", "muse")}, ""},
		{guidanceTarget{agent: "cursor-agent", directory: shared}, nil, ""},
	}, shared
}

func (p guidanceProvider) detected(cwd string, path []string) bool {
	return slices.ContainsFunc(p.config, func(config string) bool {
		_, err := os.Stat(config)
		return err == nil
	}) || findProviderCommand(cwd, path, p.agent) != ""
}

func findProviderCommand(cwd string, path []string, name string) string {
	for _, directory := range path {
		candidate := filepath.Join(absoluteFrom(cwd, directory), name)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate
		}
	}
	return ""
}

func absoluteFrom(cwd, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(cwd, path)
}
