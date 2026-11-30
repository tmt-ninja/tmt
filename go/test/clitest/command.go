// Package clitest gates Core subprocesses on explicit private fixture roots.
package clitest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var tempBase = os.TempDir()
var accountHome, _ = os.UserHomeDir()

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
	spec.Env = env
	return (process.Runner{}).Run(ctx, spec)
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
	return env, nil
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
	for _, base := range []string{tempBase, "/tmp", "/private/tmp"} {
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
			return "", errors.New("temporary path crosses a symlink or non-directory")
		}
	}
	return filepath.Join(base, relative), nil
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
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "TMT_HOME", "TMT_GO_HOME", "PATH"} {
		options = append(options, "-e", values[key])
	}
	return options
}
