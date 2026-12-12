package codex

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// PrepareManagedLaunch selects embedded mode without requesting any filesystem access.
// Exact resumes already place --no-daemon after the thread ID.
func PrepareManagedLaunch(command ports.ProcessSpec, exactResume bool) ports.ProcessSpec {
	args := command.Args
	if exactResume && len(args) != 0 && args[len(args)-1] == "--no-daemon" {
		return command
	}
	if embeddedByDefault(args) {
		index := 0
		if len(args) != 0 && args[0] == "resume" {
			index = 1
		}
		command.Args = slices.Insert(slices.Clone(args), index, "--no-daemon")
	}
	return command
}

func codexLaunchHome(command ports.ProcessSpec) string {
	lookup := func(key string) (string, bool) { return invoke.EnvValue(command.Env, key) }
	if explicit, _ := lookup("CODEX_HOME"); explicit != "" && !filepath.IsAbs(explicit) && !filepath.IsAbs(command.Dir) {
		return ""
	}
	paths, err := providerPathsFromEnv(command.Dir, lookup)
	if err != nil {
		return ""
	}
	return paths.home
}

func splitLaunchOption(word string) (string, string, bool) {
	if len(word) > 2 {
		switch word[:2] {
		case "-s", "-p", "-c", "-m", "-a", "-C", "-i":
			return word[:2], word[2:], true
		}
	}
	return strings.Cut(word, "=")
}

func launchOptionTakesValue(flag string) bool {
	switch flag {
	case "-c", "--config", "--enable", "--disable", "-m", "--model", "-s", "--sandbox",
		"-a", "--ask-for-approval", "-C", "--cd", "-p", "--profile", "--local-provider",
		"--remote-auth-token-env", "-i", "--image", "--add-dir":
		return true
	default:
		return false
	}
}

func codexSubcommand(word string) bool {
	switch word {
	case "app-server", "agents", "exec", "e", "review", "login", "logout", "mcp",
		"plugin", "remote-control", "app", "completion", "update", "doctor", "sandbox",
		"debug", "apply", "a", "queue", "archive", "delete", "migrate-rollouts",
		"unarchive", "cloud", "exec-server", "features", "help":
		return true
	default:
		return false
	}
}
