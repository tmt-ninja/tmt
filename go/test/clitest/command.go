// Package clitest gates Core subprocesses on explicit private fixture roots.
package clitest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

var tempBase = os.TempDir()
var accountHome = accountHomeDir()
var compilerEnv = os.Environ() // Captured before TestMain replaces the runtime homes.

// FixtureBuild builds a test executable with the original Go toolchain and
// caches. Its callers launch the built binary with a separate guarded env.
func FixtureBuild(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "go", append([]string{"build", "-trimpath"}, args...)...)
	cmd.Env = FixtureCompilerEnvironment()
	return cmd
}

// RunFixtureBuild retains the archive fixture's process bounds. A trimmed
// test binary need not embed GOROOT, so resolve Go just as FixtureBuild does.
func RunFixtureBuild(ctx context.Context, dir string, args ...string) (ports.Bounded, error) {
	cmd := FixtureBuild(ctx, args...)
	if cmd.Err != nil {
		return ports.Bounded{}, cmd.Err
	}
	return (process.Runner{}).Run(ctx, ports.ProcessSpec{
		Path: cmd.Path, Args: cmd.Args[1:], Dir: dir, Env: cmd.Env,
		Timeout: 50 * time.Second, MaxOut: 256 << 10,
	})
}

// CachedBuild links a repository fixture once per package test process and
// exact flag set. The result belongs to BeginProcessRoots. Callers that need
// a particular basename can use LinkBuild. Writers must use CopyBuild.
func CachedBuild(ctx context.Context, pkg string, flags ...string) (string, error) {
	if buildRoot == "" {
		return "", errors.New("fixture build outside guarded process roots")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	flags = rehearsalBuildFlags(pkg, flags)
	key := strings.Join(append([]string{pkg}, flags...), "\x00")
	build := sync.OnceValues(func() (string, error) {
		dir, err := os.MkdirTemp(buildRoot, "build-")
		if err != nil {
			return "", err
		}
		path := filepath.Join(dir, "fixture")
		args := append(slices.Clone(flags), "-o", path, pkg)
		if out, err := FixtureBuild(ctx, args...).CombinedOutput(); err != nil {
			return "", fmt.Errorf("build %s: %w\n%s", pkg, err, out)
		}
		return path, nil
	})
	entry, _ := builds.LoadOrStore(key, build)
	return entry.(func() (string, error))()
}

var buildRoot string
var builds sync.Map

// LinkBuild gives a read-only fixture its own executable name without
// opening the inode for writing. On Linux a concurrent fork can otherwise
// retain a writable descriptor until exec and cause ETXTBSY on first use.
func LinkBuild(ctx context.Context, dst, pkg string, flags ...string) error {
	path, err := CachedBuild(ctx, pkg, flags...)
	if err != nil {
		return err
	}
	return os.Link(path, dst)
}

// LinkScript hard-links an executable script with this content into dst.
// The script is written once under the guarded process roots, so no world
// ever opens an executed inode for writing while other tests fork (#7731).
// Scripts with the same text share one inode, and each new or removed link
// changes its ctime. A script that gets approved therefore needs unique text.
func LinkScript(dst, script string) error {
	if buildRoot == "" {
		return errors.New("script outside guarded process roots")
	}
	write := sync.OnceValues(func() (string, error) {
		dir, err := os.MkdirTemp(buildRoot, "script-")
		if err != nil {
			return "", err
		}
		path := filepath.Join(dir, "script")
		return path, os.WriteFile(path, []byte(script), 0700)
	})
	entry, _ := scripts.LoadOrStore(script, write)
	path, err := entry.(func() (string, error))()
	if err != nil {
		return err
	}
	return os.Link(path, dst)
}

var scripts sync.Map

// CopyBuild gives each world its own executable inode.
func CopyBuild(ctx context.Context, dst, pkg string, flags ...string) error {
	path, err := CachedBuild(ctx, pkg, flags...)
	if err != nil {
		return err
	}
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer src.Close()
	file, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0700)
	if err != nil {
		return err
	}
	_, err = io.Copy(file, src)
	return errors.Join(err, file.Close())
}

// FixtureCompilerEnvironment is the pre-guard Go toolchain environment for
// fixture builders that need an existing bounded process runner. Its temporary
// folders lie in the run's own.
func FixtureCompilerEnvironment() []string {
	return append(slices.Clone(compilerEnv), "TMPDIR="+os.TempDir())
}

func accountHomeDir() string {
	// A guarded re-exec inherits fixture HOME. Resolve the account home
	// independently so that the fixture never becomes the forbidden path.
	if account, err := user.LookupId(strconv.Itoa(os.Getuid())); err == nil && account.HomeDir != "" {
		return account.HomeDir
	}
	dir, _ := invoke.UserHomeDir()
	return dir
}

// ToolPath allows operating-system tools and the standard tmux installation
// directories. Fixtures can prepend their own private tools.
const ToolPath = "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"

// Run, Start, Output and CombinedOutput validate the final command environment
// immediately before launch, after the caller has configured the I/O streams.
func Run(cmd *exec.Cmd) error {
	if err := guard(cmd); err != nil {
		return err
	}
	return cmd.Run()
}

func Start(cmd *exec.Cmd) error {
	if err := guard(cmd); err != nil {
		return err
	}
	return cmd.Start()
}

func Output(cmd *exec.Cmd) ([]byte, error) {
	if err := guard(cmd); err != nil {
		return nil, err
	}
	return cmd.Output()
}

func CombinedOutput(cmd *exec.Cmd) ([]byte, error) {
	if err := guard(cmd); err != nil {
		return nil, err
	}
	return cmd.CombinedOutput()
}

func guard(cmd *exec.Cmd) error {
	if !filepath.IsAbs(cmd.Path) {
		return errors.New("Core test executable must be absolute")
	}
	env, err := Environment(cmd.Env)
	if err != nil {
		return err
	}
	if len(cmd.Args) > 1 {
		if err := refuseHostedOnlyRow(cmd.Args[1:]); err != nil {
			return err
		}
		signArchiveRecord(cmd.Args[1:])
	}
	cmd.Env = env
	return nil
}

// RunSpec applies the same root validation to the bounded process runner.
func RunSpec(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	if !filepath.IsAbs(spec.Path) {
		return ports.Bounded{}, errors.New("Core test executable must be absolute")
	}
	env, err := Environment(spec.Env)
	if err != nil {
		return ports.Bounded{}, err
	}
	if err := refuseHostedOnlyRow(spec.Args); err != nil {
		return ports.Bounded{}, err
	}
	signArchiveRecord(spec.Args)
	spec.Env = env
	return (process.Runner{}).Run(ctx, spec)
}

// hostedOnlyRow names the kind of command in argv that writes provider or
// installation state, or "" for any other. Such a row runs only in hosted CI:
// the private roots above keep it off this account's files, but on a seat's
// host the rule is that these commands are not run at all, and a rule that a
// test's helper can break by being run by name does not hold by memory
// (2026-12-07: a test run by name ended in an uninstall).
//
// The rule goes by effect, not by name: a row that can write or remove
// anything in a provider directory or its settings. Read from the words alone:
//   - install, uninstall, setup and upgrade (or update) as the first operand,
//     except a setup that only reads (--status);
//   - `extension rm` (or uninstall), which removes the skill links the
//     extension owns; `extension upgrade`, which settles them again (and
//     `extension update`, were it accepted: only the top-level command has
//     that alias); and `extension install` with --skills. Without --skills it
//     passes, by the reads cited rather than by proof: native settles skills
//     with the Skip intent, which lists the release's skills and returns
//     before it finds any provider root (tmt-cli
//     extension_install_command/skills.rs settle_publication; what follows
//     reads TMT's own home only), and Go only prints the hint to publish them;
//   - the internal workers that install, refresh skills or upgrade extensions;
//   - the skill writers of the API, `api skills.install` and
//     `api skills.remove` (`api skills.list` only reads). Neither CLI has a
//     `skills` command; `skills install`, `uninstall`, `rm` or `remove` would
//     count if one appeared.
//
// Any of them asked only for its help passes.
//
// What the words cannot show, and so still rests on the rule:
//   - a row a test drives in process, or types into a pane or a shell script,
//     which never reaches this function as argv;
//   - a row whose command follows an option's value: the first operand is the
//     first word without a leading '-', so that value is taken for it and the
//     row passes;
//   - a row launched with an environment from RequireEnvironment or
//     PaneEnvironment: they check the environment only and hand it to a
//     runner or a pane that never shows its argv here;
//   - an API operation named in a frame on standard input (`api` alone or
//     `api --session`) rather than as the operand;
//   - what a command starts by itself: the product, not this package,
//     launches the workers of an upgrade.
//
// GITHUB_ACTIONS is read from the test process. A test binary that a test
// re-executes with a private environment does not have it, so a hosted-only
// row launched from inside such a child is refused in Actions too.
func hostedOnlyRow(argv []string) string {
	operands := make([]string, 0, 2)
	skills, status, help := false, false, false
	for _, word := range argv {
		switch {
		case word == "--skills" || strings.HasPrefix(word, "--skills="):
			skills = true
		case word == "--status":
			status = true
		case word == "--help" || word == "-h":
			help = true
		case !strings.HasPrefix(word, "-") && len(operands) < 2:
			operands = append(operands, word)
		}
	}
	if len(operands) == 0 {
		return ""
	}
	switch first := operands[0]; first {
	case "__native-install", "__native-refresh-skills", "__native-upgrade-extensions":
		return first
	case "install", "uninstall", "upgrade", "update":
		if !help {
			return first
		}
	case "setup":
		if !help && !status {
			return first
		}
	case "extension":
		if len(operands) < 2 || help {
			break
		}
		switch second := operands[1]; second {
		case "rm", "uninstall", "upgrade", "update":
			return "extension " + second
		case "install":
			if skills {
				return "extension install --skills"
			}
		}
	case "api":
		if len(operands) == 2 && (operands[1] == "skills.install" || operands[1] == "skills.remove") && !help {
			return "api " + operands[1]
		}
	case "skills":
		if len(operands) == 2 && slices.Contains([]string{"install", "uninstall", "rm", "remove"}, operands[1]) && !help {
			return "skills " + operands[1]
		}
	}
	return ""
}

func refuseHostedOnlyRow(argv []string) error {
	kind := hostedOnlyRow(argv)
	if kind == "" || os.Getenv("GITHUB_ACTIONS") == "true" {
		return nil
	}
	return fmt.Errorf("Core test command %q is a hosted-only row (%s): it writes provider or installation state, "+
		"so it runs only in GitHub Actions and is refused on this host; dispatch the workflow instead of running this test here",
		strings.Join(argv, " "), kind)
}

// Environment refuses implicit homes and either flavor's default root. Both
// flavor overrides are explicit for the child and every re-executed companion.
func Environment(input []string) ([]string, error) {
	values := make(map[string]string, len(input))
	for _, entry := range input {
		key, value, found := strings.Cut(entry, "=")
		if found {
			values[key] = value // os/exec uses the last occurrence.
		}
	}
	fixtureHome, err := privatePath(values["HOME"])
	if err != nil {
		return nil, fmt.Errorf("Core test HOME: %w", err)
	}
	for key, value := range values {
		if invoke.IsProviderHomeKey(key) && value != "" {
			_, err := privatePath(value)
			if key == "CLAUDE_CONFIG_DIR" && errors.Is(err, errCrossesLink) {
				err = linkedInsideWorld(filepath.Dir(fixtureHome), value)
			}
			if err != nil {
				return nil, fmt.Errorf("Core test %s: %w", key, err)
			}
		}
	}
	env := append([]string(nil), input...)
	configPath := values["XDG_CONFIG_HOME"]
	if configPath == "" {
		configPath = filepath.Join(fixtureHome, ".clitest-config")
		env = append(env, "XDG_CONFIG_HOME="+configPath)
	}
	config, err := privatePath(configPath)
	if err != nil {
		return nil, fmt.Errorf("Core test XDG_CONFIG_HOME: %w", err)
	}
	// The user's own decisions lie there, outside every Core root. Without the
	// variable it is below HOME, which is private.
	if state := values["XDG_STATE_HOME"]; state != "" {
		if _, err := privatePath(state); err != nil {
			return nil, fmt.Errorf("Core test XDG_STATE_HOME: %w", err)
		}
	}
	path := values["PATH"]
	if path == "" {
		path = ToolPath
		env = append(env, "PATH="+path)
	}
	allowed := filepath.SplitList(ToolPath)
	for _, entry := range filepath.SplitList(path) {
		if slices.Contains(allowed, entry) {
			canonical, err := filepath.EvalSymlinks(entry)
			if err == nil && !slices.Contains(allowed, canonical) {
				return nil, errors.New("Core test PATH system directory resolves outside the allowed tool paths")
			}
			continue
		}
		if _, err := privatePath(entry); err != nil {
			return nil, fmt.Errorf("Core test PATH: %w", err)
		}
	}
	// No real provider CLI may resolve: a stub blocker precedes the first
	// system or host directory (see providerblock).
	guardedPath, err := providerblock.Guard(path)
	if err != nil {
		return nil, fmt.Errorf("Core test PATH provider blocker: %w", err)
	}
	if guardedPath != path {
		env = append(env, "PATH="+guardedPath)
	}
	if values["TMT_HOME"] == "" && values["TMT_GO_HOME"] == "" {
		return nil, errors.New("Core test requires an explicit TMT_HOME or TMT_GO_HOME")
	}
	defaults := []string{filepath.Join(fixtureHome, ".config", "tmt"),
		filepath.Join(config, "tmt"), filepath.Join(fixtureHome, ".local", "share", "tmt-go")}
	for _, key := range []string{"TMT_HOME", "TMT_GO_HOME"} {
		path := values[key]
		if path == "" {
			path = filepath.Join(fixtureHome, ".clitest-"+strings.ToLower(key))
			env = append(env, key+"="+path)
		}
		root, err := privatePath(path)
		if err != nil {
			return nil, fmt.Errorf("Core test %s: %w", key, err)
		}
		for _, fallback := range defaults {
			relative, err := filepath.Rel(root, fallback)
			if err == nil && filepath.IsLocal(relative) {
				return nil, fmt.Errorf("Core test %s includes a default Core root", key)
			}
			relative, err = filepath.Rel(fallback, root)
			if err == nil && filepath.IsLocal(relative) {
				return nil, fmt.Errorf("Core test %s resolves under a default Core root", key)
			}
		}
	}
	pinned, err := tmuxNamespace(values)
	if err != nil {
		return nil, err
	}
	return append(env, pinned...), nil
}

// tmuxNamespace keeps every Core child inside the test process's private tmux
// namespace. A child built from scratch would otherwise lack TMUX_TMPDIR, and a
// caller probe with no TMUX would select the host's default server. The child
// inherits the guard root and marker unless it names its own private
// namespace, and an explicit TMUX or TMUX_TMPDIR may never point at a host
// directory recorded by the guard.
func tmuxNamespace(values map[string]string) ([]string, error) {
	marker := os.Getenv(invoke.TmuxGuardEnv)
	root := os.Getenv("TMUX_TMPDIR")
	if !filepath.IsAbs(marker) || !filepath.IsAbs(root) {
		return nil, errors.New("Core test requires the private tmux guard: run the package through clitest.RunGuarded")
	}
	var pinned []string
	switch child := values[invoke.TmuxGuardEnv]; child {
	case "":
		pinned = append(pinned, invoke.TmuxGuardEnv+"="+marker)
	case marker:
	default:
		return nil, errors.New("Core test tmux guard marker differs from the test process")
	}
	dir := values["TMUX_TMPDIR"]
	if dir == "" {
		pinned = append(pinned, "TMUX_TMPDIR="+root)
	} else {
		if _, err := privatePath(dir); err != nil {
			return nil, fmt.Errorf("Core test TMUX_TMPDIR: %w", err)
		}
		host, err := invoke.IsTmuxTestHostSocket(marker, filepath.Join(dir, "tmux-"+strconv.Itoa(os.Getuid()), "default"))
		if err != nil || host {
			return nil, errors.New("Core test TMUX_TMPDIR selects a host tmux directory")
		}
	}
	if tmux := values["TMUX"]; tmux != "" {
		socket, _, _ := strings.Cut(tmux, ",")
		host, err := invoke.IsTmuxTestHostSocket(marker, socket)
		if err != nil || host {
			return nil, errors.New("Core test TMUX names a host tmux socket")
		}
	}
	return pinned, nil
}

// privatePath checks only descendants of system temporary directories. It
// never follows a symlink or probes an account's default Core directories.
func privatePath(path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", errors.New("expected a clean absolute temporary path")
	}
	if accountHome != "" {
		relative, err := filepath.Rel(accountHome, path)
		if err == nil && filepath.IsLocal(relative) {
			return "", errors.New("path is inside the account home")
		}
	}
	for _, base := range temporaryBases {
		real, err := filepath.EvalSymlinks(base)
		if err != nil {
			continue
		}
		for _, prefix := range []string{filepath.Clean(base), real} {
			relative, err := filepath.Rel(prefix, path)
			if err != nil || relative == "." || !filepath.IsLocal(relative) {
				continue
			}
			return privateDescendant(real, relative)
		}
	}
	return "", errors.New("expected a path under a system temporary directory")
}

func privateDescendant(base, relative string) (string, error) {
	dir, err := os.OpenRoot(base)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	current := ""
	for part := range strings.SplitSeq(relative, string(os.PathSeparator)) {
		current = filepath.Join(current, part)
		info, err := dir.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			break // A command may provision its explicitly selected fixture.
		}
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", errCrossesLink
		}
	}
	return filepath.Join(base, relative), nil
}

// temporaryBases are the system temporary directories privatePath admits
// descendants of.
var temporaryBases = []string{tempBase, "/tmp", "/private/tmp"}

var errCrossesLink = errors.New("temporary path crosses a symlink or non-directory")

// linkedInsideWorld is the one narrowed acceptance beside privatePath, for
// CLAUDE_CONFIG_DIR only: a row may hold a configuration directory that is
// a link (a dotfiles-managed ~/.claude) against native. No other variable
// comes here, because the default-root refusals compare spellings and a
// link would walk around them.
//
// world is the test's own directory, the parent of its fixture HOME, itself
// free of links. path must be spelled inside it. A component that is a link
// is followed one hop at a time by its own text, never resolved whole, so a
// chain that leaves the world is refused at the hop that leaves even when a
// later hop would come back. Every hop's target must be inside the world
// and exist as a directory; the walk continues from the resolved place.
//
// A HOME that is a direct child of a system temporary directory has no
// world of its own: its parent is the whole temporary directory, shared
// with every other process, and nothing is admitted there.
func linkedInsideWorld(world, path string) error {
	for _, base := range temporaryBases {
		if world == filepath.Clean(base) {
			return errCrossesLink
		}
		if real, err := filepath.EvalSymlinks(base); err == nil && world == real {
			return errCrossesLink
		}
	}
	pending, err := filepath.Rel(world, path)
	if err != nil || pending == "." || !filepath.IsLocal(pending) {
		return errCrossesLink
	}
	dir, err := os.OpenRoot(world)
	if err != nil {
		return err
	}
	defer dir.Close()
	const hopLimit = 4
	// The leading components that came from a link's text must exist: a
	// dangling link is refused; only the path's own tail may be missing.
	mustExist, hops := 0, 0
walk:
	for {
		parts := strings.Split(pending, string(os.PathSeparator))
		current := ""
		for index, part := range parts {
			current = filepath.Join(current, part)
			info, err := dir.Lstat(current)
			if errors.Is(err, os.ErrNotExist) {
				if index < mustExist {
					return errCrossesLink
				}
				return nil // A command may provision its explicitly selected fixture.
			}
			if err != nil {
				return err
			}
			if info.Mode()&os.ModeSymlink != 0 {
				if hops++; hops > hopLimit {
					return errCrossesLink
				}
				text, err := dir.Readlink(current)
				if err != nil {
					return err
				}
				target := filepath.Join(filepath.Dir(current), text)
				if filepath.IsAbs(text) {
					if target, err = filepath.Rel(world, filepath.Clean(text)); err != nil {
						return errCrossesLink
					}
				}
				if target == "." || !filepath.IsLocal(target) {
					return errCrossesLink
				}
				resolved := strings.Split(target, string(os.PathSeparator))
				mustExist = len(resolved) + max(0, mustExist-index-1)
				pending = filepath.Join(append(resolved, parts[index+1:]...)...)
				continue walk
			}
			if !info.IsDir() {
				return errCrossesLink
			}
		}
		return nil
	}
}

// RequireEnvironment prepares an explicit environment for TMT launched by a
// terminal supervisor or another fixture process.
func RequireEnvironment(t testing.TB, env []string) []string {
	t.Helper()
	guarded, err := Environment(env)
	if err != nil {
		t.Fatal(err)
	}
	return guarded
}

// PaneEnvironment returns tmux new-window arguments for just the checked
// Core environment keys. The caller still owns the private socket.
func PaneEnvironment(t testing.TB, env []string) []string {
	t.Helper()
	guarded := RequireEnvironment(t, env)
	values := make(map[string]string)
	for _, value := range guarded {
		key, _, _ := strings.Cut(value, "=")
		values[key] = value
	}
	var options []string
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "TMT_HOME", "TMT_GO_HOME", "PATH", "TMUX_TMPDIR", invoke.TmuxGuardEnv} {
		if values[key] != "" {
			options = append(options, "-e", values[key])
		}
	}
	return options
}

// BeginProcessRoots installs private defaults for a test binary that invokes
// Core in process. TestMain calls it before running tests. A test can still
// set more specific fixture paths with testing.T.Setenv.
func BeginProcessRoots() (func() error, error) {
	dir, err := os.MkdirTemp("", "tmt-core-test-process-")
	if err != nil {
		return nil, err
	}
	buildRoot = dir
	cleanup := func() error {
		buildRoot = ""
		builds.Clear()
		scripts.Clear()
		return os.RemoveAll(dir)
	}
	fixtureHome := filepath.Join(dir, "home")
	if err := os.Mkdir(fixtureHome, 0700); err != nil {
		return nil, errors.Join(err, cleanup())
	}
	err = PinProcessRoots([]string{
		"HOME=" + fixtureHome,
		"XDG_CONFIG_HOME=" + filepath.Join(dir, "config"),
		"XDG_STATE_HOME=" + filepath.Join(dir, "state"),
		"TMT_HOME=" + filepath.Join(dir, "native"),
		"TMT_GO_HOME=" + filepath.Join(dir, "go"),
		"PATH=" + ToolPath,
	})
	if err != nil {
		return nil, errors.Join(err, cleanup())
	}
	return cleanup, nil
}

// PinProcessRoots installs only home-related keys. The test process retains
// its existing PATH for build tools, while child launches validate their PATH.
func PinProcessRoots(input []string) error {
	base, _ := invoke.EnvValue(input, "HOME")
	for _, entry := range []struct{ key, relative string }{
		{"CODEX_HOME", ".codex"},
		{"CODEX_SQLITE_HOME", ".codex"},
		{"CLAUDE_CONFIG_DIR", ".claude"},
		{"GEMINI_CLI_HOME", ".gemini"},
		{"PI_CODING_AGENT_DIR", ".pi/agent"},
		{"ANTIGRAVITY_APP_DATA_DIR", ".gemini/antigravity-cli"},
		{"OPENCODE_CONFIG_DIR", ".config/opencode"},
	} {
		if value, _ := invoke.EnvValue(input, entry.key); value == "" {
			input = append(input, entry.key+"="+filepath.Join(base, entry.relative))
		}
	}
	env, err := Environment(input)
	if err != nil {
		return err
	}
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		if key == "HOME" || key == "XDG_CONFIG_HOME" || key == "XDG_STATE_HOME" || key == "TMT_HOME" ||
			key == "TMT_GO_HOME" || invoke.IsProviderHomeKey(key) {
			if err := os.Setenv(key, value); err != nil {
				return err
			}
		}
	}
	dir, err := invoke.UserHomeDir()
	if err != nil {
		return err
	}
	if _, err := privatePath(dir); err != nil {
		return fmt.Errorf("resolved Core test HOME: %w", err)
	}
	return nil
}

// RunGuarded supplies private Core, provider, and tmux roots before any test runs.
func RunGuarded(m interface{ Run() int }, reexec bool) int {
	// First of all, so that every folder made from here on is in the run's own.
	finish, err := tmuxtest.BeginGuard()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	// A re-executed child may be killed before its cleanup runs, so its
	// blocker directories go inside the parent's tmux guard namespace, which
	// the parent removes.
	if marker := os.Getenv(invoke.TmuxGuardEnv); reexec && filepath.IsAbs(marker) {
		providerblock.UseParentDir(filepath.Dir(marker))
	}
	// In-process launches inherit this process PATH, so it gets the provider
	// blocker too.
	guardedPath, err := providerblock.Guard(os.Getenv("PATH"))
	if err == nil {
		err = os.Setenv("PATH", guardedPath)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, errors.Join(err, finish()))
		return 2
	}
	var closeRoots func() error
	if reexec {
		err = PinProcessRoots(os.Environ())
	} else {
		closeRoots, err = BeginProcessRoots()
	}
	status := 1
	if err == nil {
		status = m.Run()
		if closeRoots != nil {
			err = closeRoots()
		}
	}
	if err := errors.Join(err, finish()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return status
}
