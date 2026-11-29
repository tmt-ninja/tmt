package install

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

type guidanceProvider struct {
	guidanceTarget
	config []string
}

// InstallProviderGuidance uses only the built-in skill destinations. It
// captures the provider environment before publishing any of them.
func InstallProviderGuidance(root home.Root, name string) (GuidanceReport, error) {
	userHome, err := os.UserHomeDir()
	if err != nil {
		return GuidanceReport{}, fmt.Errorf("Skill installation failed: %w", err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return GuidanceReport{}, fmt.Errorf("Skill installation failed: %w", err)
	}
	path := filepath.SplitList(os.Getenv("PATH"))
	providers, shared := providerGuidanceTargets(userHome, cwd, os.Getenv)
	var targets []guidanceTarget
	for _, provider := range providers {
		if name == "all" || name == provider.agent || name == "" && provider.detected(cwd, path) {
			targets = append(targets, provider.guidanceTarget)
		}
	}
	if len(targets) == 0 {
		if name != "" {
			return GuidanceReport{}, fmt.Errorf("Skill installation failed: Unknown agent: %s", name)
		}
		targets = append(targets, guidanceTarget{directory: shared})
	}
	return publishGuidance(root, targets)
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
	codexConfigs := []string{codex}
	if configured := providerHome("CODEX_HOME", ".codex"); configured != agents && configured != codex {
		codexConfigs = append(codexConfigs, configured)
	}
	gemini := filepath.Join(userHome, ".gemini")
	agy := filepath.Join(gemini, "config")
	agyConfigs := []string{agy}
	if configured := getenv("ANTIGRAVITY_APP_DATA_DIR"); configured != "" {
		agyConfigs = append(agyConfigs, absoluteFrom(cwd, configured))
	}
	pi := providerHome("PI_CODING_AGENT_DIR", ".pi/agent")
	if value := getenv("PI_CODING_AGENT_DIR"); value == "~" {
		pi = userHome
	} else if relative, ok := strings.CutPrefix(value, "~/"); ok {
		pi = filepath.Join(userHome, relative)
	}
	xdg := providerHome("XDG_CONFIG_HOME", ".config")
	openCode := filepath.Join(xdg, "opencode")
	if configured := getenv("OPENCODE_CONFIG_DIR"); configured != "" {
		openCode = absoluteFrom(cwd, configured)
	}
	shared := filepath.Join(agents, "skills")
	return []guidanceProvider{
		{guidanceTarget{"claude", filepath.Join(claude, "skills")}, []string{claude}},
		{guidanceTarget{"codex", shared}, codexConfigs},
		{guidanceTarget{"gemini", shared}, []string{gemini}},
		{guidanceTarget{"agy", filepath.Join(agy, "skills")}, agyConfigs},
		{guidanceTarget{"pi", filepath.Join(pi, "skills")}, []string{pi}},
		{guidanceTarget{"opencode", shared}, []string{openCode}},
		{guidanceTarget{"muse", shared}, []string{filepath.Join(userHome, ".config", "muse")}},
		{guidanceTarget{"cursor-agent", shared}, nil},
	}, shared
}

func (p guidanceProvider) detected(cwd string, path []string) bool {
	return slices.ContainsFunc(p.config, func(config string) bool {
		_, err := os.Stat(config)
		return err == nil
	}) || slices.ContainsFunc(path, func(directory string) bool {
		info, err := os.Stat(filepath.Join(absoluteFrom(cwd, directory), p.agent))
		return err == nil && info.Mode().IsRegular()
	})
}

func absoluteFrom(cwd, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(cwd, path)
}
