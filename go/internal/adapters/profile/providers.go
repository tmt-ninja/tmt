package profile

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	probeTimeout  = 15 * time.Second
	settingsLimit = 1 << 20
	// Codex looks a few levels below its skill root. The bounds only stop a
	// runaway tree; reaching one refuses, since a missed skill would load.
	skillDepth       = 8
	skillDirectories = 4096
)

// claudeSwitches turn off context that the config root does not select: auto
// memory, and the MCP connectors that come with the account.
var claudeSwitches = []string{"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", "ENABLE_CLAUDEAI_MCP_SERVERS=false"}

// layout is how one provider selects, fills and reports a root.
type layout struct {
	skills, history string
	env             func(dir string) []string
	args            func(dir string) ([]string, error)
	signIn          func(dir string) string
	check           func(ctx context.Context, executable, dir string) error
	create          func(root home.Root, dir string) error
	status          func(ctx context.Context, root home.Root, executable string, p Profile) (SignInState, string)
	additions       func(dir string) []string
}

var layouts = map[string]layout{
	string(core.DriverClaude): {
		skills: "skills", history: "projects",
		env: func(dir string) []string {
			return append([]string{"CLAUDE_CONFIG_DIR=" + dir}, claudeSwitches...)
		},
		args:   func(string) ([]string, error) { return nil, nil },
		signIn: func(dir string) string { return "CLAUDE_CONFIG_DIR=" + core.CommandWord(dir) + " claude auth login" },
		create: createClaude,
		status: claudeStatus,
		additions: func(dir string) []string {
			return slices.Concat(present(dir, "CLAUDE.md", "rules", "commands", "agents"),
				jsonKeys(dir, "settings.json", "hooks", "enabledPlugins"))
		},
	},
	string(core.DriverCodex): {
		skills: "skills", history: "sessions",
		env: func(dir string) []string {
			return []string{"CODEX_HOME=" + dir, "CODEX_SQLITE_HOME=" + dir}
		},
		args:   codexArgs,
		signIn: func(dir string) string { return "CODEX_HOME=" + core.CommandWord(dir) + " codex login" },
		create: func(root home.Root, dir string) error { return createRoot(root, dir, "skills", nil) },
		status: codexStatus,
		additions: func(dir string) []string {
			return slices.Concat(present(dir, "AGENTS.md", "AGENTS.override.md", "hooks.json", "prompts", "rules"), codexKeys(dir))
		},
	},
	string(core.DriverAgy): {
		skills: "config/skills", history: "antigravity-cli/brain",
		env: func(dir string) []string {
			// agy passes this to its hooks and tools but does not set it.
			return []string{"ANTIGRAVITY_APP_DATA_DIR=" + filepath.Join(dir, "antigravity-cli")}
		},
		args: func(dir string) ([]string, error) { return agyRootArgs(dir), nil },
		signIn: func(dir string) string {
			return "agy --gemini_dir=" + core.CommandWord(dir) + " login"
		},
		check:  checkAgy,
		create: createAgy,
		status: agyStatus,
		additions: func(dir string) []string {
			found := slices.Concat(present(dir, "config/GEMINI.md", "config/AGENTS.md", "config/rules", "config/plugins"),
				jsonKeys(dir, "config/mcp_config.json", "mcpServers"))
			for _, key := range slices.Sorted(maps.Keys(readJSON(dir, "config/hooks.json"))) {
				if key != "tmt" {
					found = append(found, "config/hooks.json: "+key)
				}
			}
			return found
		},
	},
}

func createRoot(root home.Root, dir, skillsDir string, fill func(*os.Root) error) error {
	state, err := os.OpenRoot(root.Dir)
	if err != nil {
		return err
	}
	defer state.Close()
	relative, err := filepath.Rel(root.Dir, dir)
	if err != nil {
		return err
	}
	// Create inside the opened data root, so a link cannot lead elsewhere.
	if err := state.MkdirAll(relative, 0700); err != nil {
		return err
	}
	if err := install.PublishProfileGuidance(root, filepath.Join(dir, skillsDir)); err != nil {
		return err
	}
	if fill == nil {
		return nil
	}
	opened, err := state.OpenRoot(relative)
	if err != nil {
		return err
	}
	defer opened.Close()
	return fill(opened)
}

func createClaude(root home.Root, dir string) error {
	return createRoot(root, dir, "skills", func(opened *os.Root) error {
		userHome, err := invoke.HomeDir()
		if err != nil {
			return err
		}
		// Below the home directory, ~/.claude is also a parent folder's
		// project configuration.
		value, err := json.Marshal([]string{filepath.Join(userHome, ".claude") + "/**"})
		if err != nil {
			return err
		}
		// A claude.ai sign-in otherwise downloads the account's skills and
		// plugins into the profile.
		off := []byte("false")
		return install.PublishProfileSettings(opened, "settings.json",
			install.ProfileSetting{Key: "claudeMdExcludes", Value: value},
			install.ProfileSetting{Key: "syncClaudeAiSkills", Value: off},
			install.ProfileSetting{Key: "syncClaudeAiPlugins", Value: off})
	})
}

func createAgy(root home.Root, dir string) error {
	return createRoot(root, dir, "config/skills", func(opened *os.Root) error {
		launcher, err := invoke.CoreExecutable()
		if err != nil {
			return err
		}
		// agy has no per-launch hooks, so the profile holds TMT's.
		return install.PublishProfileHooks(opened, "config/hooks.json", string(core.DriverAgy), launcher)
	})
}

func agyRootArgs(dir string) []string {
	// A shared server would keep the root it was started with.
	return []string{"--gemini_dir=" + dir, "--no-server"}
}

// checkAgy asks agy to parse the undocumented root flag. An unknown flag
// before --version exits nonzero, and this creates no files.
func checkAgy(ctx context.Context, executable, dir string) error {
	result, err := probe(ctx, executable, nil, append(agyRootArgs(dir), "--version")...)
	if err != nil {
		return fmt.Errorf("Could not check that agy accepts an isolated profile: %w", err)
	}
	if result.ExitCode != 0 {
		return ErrAgyRoot
	}
	return nil
}

func probe(ctx context.Context, executable string, env []string, args ...string) (ports.Bounded, error) {
	return (process.Runner{}).Run(ctx, probeSpec(executable, invoke.OverlayEnv(os.Environ(), env), args...))
}

func probeSpec(executable string, env []string, args ...string) ports.ProcessSpec {
	return ports.ProcessSpec{Path: executable, Args: args, Dir: "/", Env: env, Timeout: probeTimeout, MaxOut: 256 << 10}
}

func claudeStatus(ctx context.Context, _ home.Root, executable string, p Profile) (SignInState, string) {
	result, err := probe(ctx, executable, p.Env, "auth", "status")
	var status struct {
		LoggedIn *bool  `json:"loggedIn"`
		Method   string `json:"authMethod"`
		// Only a claude.ai sign-in stored for this config root reports this.
		Stored bool `json:"storedClaudeAiLogin"`
	}
	if err != nil || json.Unmarshal(result.Stdout, &status) != nil || status.LoggedIn == nil {
		return SignInUnknown, ""
	}
	switch {
	case !*status.LoggedIn:
		return SignInNone, ""
	case status.Stored && status.Method == "claude.ai":
		return SignInOwn, ""
	case status.Method != "oauth_token":
		return SignInOther, "another credential"
	}
	for _, key := range []string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_AUTH_TOKEN"} {
		if value, _ := invoke.LookupEnv(key); value != "" {
			return SignInOther, "a token in the environment"
		}
	}
	// Without its own sign-in, Claude uses the computer's default Anthropic
	// profile, which belongs to a Console organization.
	return SignInOther, "an Anthropic Console organization"
}

func codexStatus(ctx context.Context, _ home.Root, executable string, p Profile) (SignInState, string) {
	result, err := probe(ctx, executable, p.Env, "login", "status")
	switch {
	case err != nil:
		return SignInUnknown, ""
	case result.ExitCode == 0:
		return SignInOwn, ""
	case strings.Contains(string(result.Stdout)+string(result.Stderr), "Not logged in"):
		return SignInNone, ""
	}
	return SignInUnknown, ""
}

// agyStatus compares agy's own report, which names the account, for the
// profile and for the person's normal root. The account is not kept.
func agyStatus(ctx context.Context, root home.Root, executable string, p Profile) (SignInState, string) {
	isolated, err := probe(ctx, executable, p.Env, append(agyRootArgs(p.Root), "login", "--status")...)
	if err != nil {
		return SignInUnknown, ""
	}
	if isolated.ExitCode != 0 {
		if strings.Contains(string(isolated.Stdout)+string(isolated.Stderr), "not signed in") {
			return SignInNone, ""
		}
		return SignInUnknown, ""
	}
	normal, err := (process.Runner{}).Run(ctx, probeSpec(executable, WithoutProfile(root, os.Environ()), "login", "--status"))
	if err != nil || normal.ExitCode != 0 || len(normal.Stdout) == 0 ||
		!bytes.Equal(normal.Stdout, isolated.Stdout) || !bytes.Equal(normal.Stderr, isolated.Stderr) {
		return SignInUnknown, ""
	}
	return SignInShared, ""
}

// codexArgs turns off every skill in ~/.agents/skills, which Codex loads
// whatever CODEX_HOME says. It is computed for each launch, so a skill added
// later is covered. Codex matches a disabled path by its resolved file, so a
// file that is also one of the profile's own skills stays on.
func codexArgs(dir string) ([]string, error) {
	userHome, err := invoke.HomeDir()
	if err != nil {
		return nil, err
	}
	own, err := skillFiles(filepath.Join(dir, "skills"))
	if err != nil {
		return nil, err
	}
	shared, err := skillFiles(filepath.Join(userHome, ".agents", "skills"))
	if err != nil {
		return nil, fmt.Errorf("Could not list the shared skills that a Codex profile must turn off: %w", err)
	}
	var off []string
	for _, file := range shared {
		if slices.Contains(own, file) {
			continue
		}
		quoted, err := json.Marshal(file)
		if err != nil {
			return nil, err
		}
		off = append(off, "{path="+string(quoted)+",enabled=false}")
	}
	if len(off) == 0 {
		return nil, nil
	}
	return []string{"-c", "skills.config=[" + strings.Join(off, ",") + "]"}, nil
}

// skillFiles lists the resolved SKILL.md files below root, through links.
func skillFiles(root string) ([]string, error) {
	var files []string
	seen := map[string]bool{}
	var walk func(dir string, depth int) error
	walk = func(dir string, depth int) error {
		real, err := filepath.EvalSymlinks(dir)
		if errors.Is(err, fs.ErrNotExist) || err == nil && seen[real] {
			return nil
		}
		if err != nil {
			return err
		}
		if depth > skillDepth || len(seen) >= skillDirectories {
			return errors.New("too many nested directories in " + root)
		}
		seen[real] = true
		entries, err := os.ReadDir(real)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			path := filepath.Join(real, entry.Name())
			info, err := os.Stat(path)
			if errors.Is(err, fs.ErrNotExist) {
				continue // A dangling link loads nothing.
			}
			if err != nil {
				return err
			}
			if info.IsDir() {
				if err := walk(path, depth+1); err != nil {
					return err
				}
			} else if entry.Name() == "SKILL.md" {
				file, err := filepath.EvalSymlinks(path)
				if err != nil {
					return err
				}
				files = append(files, file)
			}
		}
		return nil
	}
	err := walk(root, 0)
	slices.Sort(files)
	return slices.Compact(files), err
}

// present lists the named files, and the named directories with entries.
func present(dir string, names ...string) []string {
	found := []string{}
	for _, name := range names {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if info.IsDir() {
			if empty, err := emptyDirectory(path); err == nil && empty {
				continue
			}
		}
		found = append(found, name)
	}
	return found
}

func readSettings(dir, name string) []byte {
	path := filepath.Join(dir, name)
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Size() > settingsLimit {
		return nil
	}
	body, _ := os.ReadFile(path)
	return body
}

func readJSON(dir, name string) map[string]any {
	var document map[string]any
	_ = json.Unmarshal(readSettings(dir, name), &document)
	return document
}

func jsonKeys(dir, name string, keys ...string) []string {
	return namedKeys(name, readJSON(dir, name), keys...)
}

func codexKeys(dir string) []string {
	var document map[string]any
	_ = toml.Unmarshal(readSettings(dir, "config.toml"), &document)
	if hooks, ok := document["hooks"].(map[string]any); ok {
		// Codex records the person's hook approvals here; they define none.
		delete(hooks, "state")
	}
	return namedKeys("config.toml", document, "hooks", "mcp_servers", "plugins")
}

func namedKeys(name string, document map[string]any, keys ...string) []string {
	found := []string{}
	for _, key := range keys {
		if values, ok := document[key].(map[string]any); ok && len(values) > 0 {
			found = append(found, name+": "+key)
		}
	}
	return found
}
