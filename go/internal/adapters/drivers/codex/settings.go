//go:build darwin || linux

package codex

import (
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const settingsLimit = 1024 * 1024

var ErrHookSources = errors.New("Codex hook sources cannot be composed safely.")

type providerPaths struct {
	home, cwd, system string
}

func currentProviderPaths() (providerPaths, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return providerPaths{}, ErrHookSources
	}
	return providerPathsFromEnv(cwd, invoke.LookupEnv)
}

func providerPathsFromEnv(cwd string, lookup func(string) (string, bool)) (providerPaths, error) {
	explicit, _ := lookup("CODEX_HOME")
	if explicit == "" {
		home, _ := lookup("HOME")
		if home == "" {
			// Native captures the invocation home before applying nonempty
			// child overrides. HomeDir preserves the private fixture guard.
			var err error
			home, err = invoke.HomeDir()
			if err != nil {
				return providerPaths{}, ErrHookSources
			}
		}
		if !filepath.IsAbs(home) {
			return providerPaths{}, ErrHookSources
		}
		explicit = filepath.Join(home, ".codex")
	}
	return providerPaths{home: resolve(cwd, explicit), cwd: cwd, system: "/etc/codex"}, nil
}

// HasSetupStopObserver checks only the provider's bounded user hooks document.
func HasSetupStopObserver() bool {
	paths, err := currentProviderPaths()
	if err != nil {
		return false
	}
	data, err := readSettings(paths.home, "hooks.json")
	if err != nil || data == nil {
		return false
	}
	doc, err := decodeHookDocument(data)
	if err != nil {
		return false
	}
	count, err := ownedHookCount(doc, "Stop")
	return err == nil && count == 1
}

func resolve(cwd, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(cwd, path)
}

func readSettings(dir, name string) ([]byte, error) {
	return readCodexFile(dir, name, settingsLimit)
}

func readCodexFile(dir, name string, limit int64) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, ErrHookSources
	}
	defer root.Close()
	base, err := root.Open(".")
	if err != nil {
		return nil, ErrHookSources
	}
	defer base.Close()
	file, err := sys.OpenEntryNoFollow(base, name, os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, ErrHookSources
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, ErrHookSources
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit || !utf8.Valid(data) {
		return nil, ErrHookSources
	}
	return data, nil
}

func hookSettings(data []byte) (map[string]any, bool, error) {
	var doc map[string]any
	if err := toml.Unmarshal(data, &doc); err != nil {
		return nil, false, ErrHookSources
	}
	for _, key := range []string{"profile", "plugins"} {
		if _, present := doc[key]; present {
			return nil, false, ErrHookSources
		}
	}
	if features, ok := doc["features"].(map[string]any); ok {
		for _, key := range []string{"hooks", "codex_hooks"} {
			if value, present := features[key]; present && value != true {
				return nil, false, ErrHookSources
			}
		}
	}
	if mode, present := doc["allow_managed_hooks_only"]; present && mode != false {
		return nil, false, ErrHookSources
	}
	if _, present := doc["hooks"]; !present {
		return map[string]any{}, false, nil
	}
	hooks, ok := doc["hooks"].(map[string]any)
	if !ok {
		return nil, false, ErrHookSources
	}
	for _, key := range []string{"managed_dir", "windows_managed_dir"} {
		if _, present := hooks[key]; present {
			return nil, false, ErrHookSources
		}
	}
	state, present := hooks["state"]
	if present {
		records, ok := state.(map[string]any)
		if !ok {
			return nil, false, ErrHookSources
		}
		for _, value := range records {
			fields, ok := value.(map[string]any)
			if !ok || len(fields) != 1 {
				return nil, false, ErrHookSources
			}
			if _, ok := fields["trusted_hash"].(string); !ok {
				return nil, false, ErrHookSources
			}
		}
		delete(hooks, "state")
	}
	return hooks, present, nil
}

func persistentSources(paths providerPaths, cwd string) ([]hookDocument, error) {
	var sources []hookDocument
	check := func(root string, names ...string) error {
		for _, name := range names {
			data, err := readSettings(root, name)
			if err != nil {
				return err
			}
			if data == nil {
				continue
			}
			if name == "hooks.json" {
				doc, err := decodeHookDocument(data)
				if err != nil {
					return err
				}
				sources = append(sources, doc)
			} else {
				hooks, _, err := hookSettings(data)
				if err != nil || len(hooks) != 0 {
					return ErrHookSources
				}
			}
		}
		return nil
	}
	for _, root := range []string{paths.system, paths.home} {
		if err := check(root, "hooks.json", "config.toml", "requirements.toml"); err != nil {
			return nil, err
		}
	}
	personal := personalRootOutsideProject(cwd)
	for depth, root := 0, cwd; ; depth, root = depth+1, filepath.Dir(root) {
		if depth >= 128 {
			return nil, ErrHookSources
		}
		project := filepath.Join(root, ".codex")
		if project != paths.home && project != personal {
			data, err := readSettings(project, "hooks.json")
			if err != nil || data != nil {
				return nil, ErrHookSources
			}
			if err := check(project, "config.toml"); err != nil {
				return nil, err
			}
		}
		if root == filepath.Dir(root) {
			return sources, nil
		}
	}
}

// personalRootOutsideProject is ~/.codex when Codex would not read it as
// project configuration: it reads the project root, marked by .git, down to
// the working directory. Another CODEX_HOME then leaves ~/.codex unread.
func personalRootOutsideProject(cwd string) string {
	userHome, err := invoke.HomeDir()
	if err != nil {
		return ""
	}
	for dir := cwd; dir != userHome; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return filepath.Join(userHome, ".codex")
		}
		if dir == filepath.Dir(dir) {
			return ""
		}
	}
	if cwd == userHome {
		return ""
	}
	if _, err := os.Lstat(filepath.Join(userHome, ".git")); err == nil {
		return ""
	}
	return filepath.Join(userHome, ".codex")
}

func invocationSettings(args []string, cwd string) (orderedTable, string, error) {
	var hooks orderedTable
	base := cwd
	for i := 0; i < len(args) && args[i] != "--"; i++ {
		arg := args[i]
		if !utf8.ValidString(arg) {
			return nil, "", ErrHookSources
		}
		key, value, inline := strings.Cut(arg, "=")
		if len(arg) > 2 {
			switch arg[:2] {
			case "-p":
				return nil, "", ErrHookSources
			case "-c", "-C":
				key, value, inline = arg[:2], strings.TrimPrefix(arg[2:], "="), true
			}
		}
		switch key {
		case "--ignore-user-config", "--ignore-config", "--profile", "-p", "--dangerously-bypass-hook-trust":
			return nil, "", ErrHookSources
		case "-c", "--config", "--enable", "--disable", "-C", "--cd", "-m", "--model", "-a", "--ask-for-approval", "-s", "--sandbox":
		default:
			continue
		}
		if !inline {
			i++
			if i == len(args) {
				return nil, "", ErrHookSources
			}
			value = args[i]
		}
		if !utf8.ValidString(value) {
			return nil, "", ErrHookSources
		}
		switch key {
		case "-C", "--cd":
			cwd = resolve(base, value)
		case "--disable":
			if value == "hooks" || value == "codex_hooks" {
				return nil, "", ErrHookSources
			}
		case "-c", "--config":
			entries, trust, err := hookSettings([]byte(value))
			if err != nil || trust {
				return nil, "", ErrHookSources
			}
			// The caller's tables keep their source key order, as native's
			// toml_edit decode and serde_json preserve_order projection do.
			order, err := readTOMLKeyOrder([]byte(value))
			if err != nil {
				return nil, "", ErrHookSources
			}
			ordered, ok := order.ordered("\x00hooks", entries).(orderedTable)
			if !ok {
				return nil, "", ErrHookSources
			}
			for _, entry := range ordered {
				if _, duplicate := hooks.lookup(entry.key); duplicate {
					return nil, "", ErrHookSources
				}
				hooks = append(hooks, entry)
			}
		}
	}
	return hooks, cwd, nil
}

// AddLaunchHooks composes the native Codex invocation-only hook override.
func AddLaunchHooks(command ports.ProcessSpec, launcher string) (ports.ProcessSpec, error) {
	dir := command.Dir
	if dir == "" {
		var err error
		dir, err = os.Getwd()
		if err != nil {
			return ports.ProcessSpec{}, ErrHookSources
		}
	}
	paths, err := providerPathsFromEnv(dir, func(key string) (string, bool) {
		return invoke.EnvValue(command.Env, key)
	})
	if err != nil {
		return ports.ProcessSpec{}, err
	}
	return addLaunchHooks(command, launcher, paths, true)
}

// RegisterEmbeddedObservers adds invocation-only embedded observers.
// Unsafe or unreadable hook sources leave the selected command intact.
func RegisterEmbeddedObservers(command ports.ProcessSpec, launcher string) ports.ProcessSpec {
	composed, _ := ComposeEmbeddedObservers(command, launcher, false)
	return composed
}

// ComposeEmbeddedObservers is RegisterEmbeddedObservers that reports native
// codex/digest.rs prepare's refusal ("Codex hook sources cannot be composed
// safely.", e.g. --disable hooks, allow_managed_hooks_only, a duplicated
// hooks override or config.toml hooks): the command is returned unchanged
// with the error, for run's hooks-unavailable diagnostic.
func ComposeEmbeddedObservers(command ports.ProcessSpec, launcher string, includeRules bool) (ports.ProcessSpec, error) {
	if !embeddedLifecycleLaunch(command.Args) {
		return command, nil
	}
	override, err := observerOverride(command, launcher, includeRules)
	if err != nil || override == "" {
		return command, err
	}
	return insertHookOverride(command, override), nil
}

// ObserverOverride is the native per-invocation settings override for an
// embedded process or the app-server of an already selected channel plan.
func ObserverOverride(command ports.ProcessSpec, launcher string) string {
	override, _ := observerOverride(command, launcher, false)
	return override
}

func observerOverride(command ports.ProcessSpec, launcher string, includeRules bool) (string, error) {
	if filepath.Base(command.Path) != "codex" {
		return "", nil
	}
	cwd := command.Dir
	if cwd == "" {
		var err error
		cwd, err = os.Getwd()
		if err != nil {
			return "", nil
		}
	}
	command.Dir = cwd
	home := codexLaunchHome(command)
	if home == "" || !filepath.IsAbs(cwd) {
		return "", nil
	}
	return launchHookOverride(command.Args, launcher, providerPaths{home: home, cwd: cwd, system: "/etc/codex"}, true, includeRules)
}

func embeddedLifecycleLaunch(args []string) bool {
	embedded := false
	awaitSession := len(args) != 0 && (args[0] == "resume" || args[0] == "fork")
	for i := 0; i < len(args); i++ {
		word := args[i]
		flag, _, inline := splitLaunchOption(word)
		switch {
		case word == "--":
			return embedded
		case flag == "--remote" || codexSubcommand(word):
			return false
		case word == "--no-daemon":
			embedded = true
		case launchOptionTakesValue(flag):
			if !inline {
				i++
				if i == len(args) {
					return false
				}
			}
		case i == 0 && awaitSession:
		case awaitSession && drivers.ExactSession(word):
			awaitSession = false
		case !strings.HasPrefix(word, "-"):
			return embedded
		}
	}
	return embedded
}

func addLaunchHooks(command ports.ProcessSpec, launcher string, paths providerPaths, includeDigest bool) (ports.ProcessSpec, error) {
	override, err := launchHookOverride(command.Args, launcher, paths, includeDigest, false)
	if err != nil {
		return ports.ProcessSpec{}, err
	}
	return insertHookOverride(command, override), nil
}

func launchHookOverride(args []string, launcher string, paths providerPaths, includeDigest, includeRules bool) (string, error) {
	if !filepath.IsAbs(launcher) || !utf8.ValidString(launcher) || strings.ContainsFunc(launcher, unicode.IsControl) {
		return "", ErrHookSources
	}
	hooks, cwd, err := invocationSettings(args, paths.cwd)
	if err != nil {
		return "", err
	}
	sources, err := persistentSources(paths, cwd)
	if err != nil {
		return "", err
	}
	value, err := composeHooks(hooks, sources, launcher, includeDigest, includeRules)
	if err != nil {
		return "", err
	}
	return "hooks=" + value, nil
}

func insertHookOverride(command ports.ProcessSpec, override string) ports.ProcessSpec {
	position := slices.Index(command.Args, "--")
	if position < 0 {
		position = len(command.Args)
	}
	if len(command.Args) > 0 && command.Args[0] == "resume" {
		position = 1
	}
	command.Args = slices.Insert(slices.Clone(command.Args), position, "-c", override)
	return command
}

func finite(value float64) bool { return !math.IsInf(value, 0) && !math.IsNaN(value) }
