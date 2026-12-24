package invoke

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// InvokingTMT returns the supplied executable path without probing the file.
func InvokingTMT() (string, error) {
	path, found := os.LookupEnv("TMT_EXECUTABLE")
	if !found {
		return "", errors.New("TMT_EXECUTABLE is required")
	}
	if !filepath.IsAbs(path) {
		return "", errors.New("TMT_EXECUTABLE must be absolute")
	}
	return path, nil
}

// FindExecutable searches the supplied PATH in order, including empty entries
// for the current directory. The returned path may be relative.
func FindExecutable(name, searchPath string) (string, bool) {
	if name == "" {
		return "", false
	}
	if filepath.IsAbs(name) {
		return name, IsExecutable(name)
	}
	for _, dir := range strings.Split(searchPath, string(os.PathListSeparator)) {
		candidate := name
		if dir != "" {
			// Joining must preserve symlink/.. traversal and a leading ./.
			candidate = dir + string(os.PathSeparator) + name
		}
		if IsExecutable(candidate) {
			return candidate, true
		}
	}
	return "", false
}

func IsExecutable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0
}

// OverlayEnv replaces variables in a child environment without changing the
// base slice or the parent process. A last occurrence wins.
func OverlayEnv(base, values []string) []string {
	env := make([]string, 0, len(base)+len(values))
	index := make(map[string]int, cap(env))
	for _, entries := range [][]string{base, values} {
		for _, entry := range entries {
			key, _, _ := strings.Cut(entry, "=")
			if i, found := index[key]; found {
				env[i] = entry
				continue
			}
			index[key] = len(env)
			env = append(env, entry)
		}
	}
	return env
}

// LookupEnv and Getenv expose the process environment at the invocation boundary.
func LookupEnv(key string) (string, bool) { return os.LookupEnv(key) }

func Getenv(key string) string { return os.Getenv(key) }

// OverSSH reports a login from another computer: a browser opened here would
// open where nobody sits.
func OverSSH() bool {
	return Getenv("SSH_CONNECTION") != "" || Getenv("SSH_CLIENT") != "" || Getenv("SSH_TTY") != ""
}

// HasDisplay reports a forwarded or local graphical display.
func HasDisplay() bool { return Getenv("DISPLAY") != "" || Getenv("WAYLAND_DISPLAY") != "" }

// UserHomeDir resolves the process home for callers outside a prepared launch.
func UserHomeDir() (string, error) { return os.UserHomeDir() }

// EnvValue reads the last definition in a prepared child environment.
func EnvValue(env []string, key string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		name, value, found := strings.Cut(env[i], "=")
		if found && key == name {
			return value, true
		}
	}
	return "", false
}

// IsProviderHomeKey names the provider directory overrides supported by TMT.
func IsProviderHomeKey(key string) bool {
	switch key {
	case "CODEX_HOME", "CODEX_SQLITE_HOME", "CLAUDE_CONFIG_DIR", "GEMINI_CLI_HOME",
		"PI_CODING_AGENT_DIR", "ANTIGRAVITY_APP_DATA_DIR", "OPENCODE_CONFIG_DIR":
		return true
	default:
		return false
	}
}
