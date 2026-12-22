// Package profile prepares TMT-owned provider roots, so that an agent starts
// without the person's own skills, hooks, memory, plugins and MCP servers.
// A name and a provider go in, and a root, environment, arguments and a
// sign-in state come out. Provider credentials are never read, copied or written here.
package profile

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const prepareWait = 30 * time.Second

// Profile is one provider root and what a launch needs to use it.
type Profile struct {
	Name     string `json:"profile"`
	Provider string `json:"provider"`
	Root     string `json:"root"`
	Exists   bool   `json:"exists"`
	// Skills are those the profile holds, or will hold once it is created.
	// Provider built-ins and working-directory skills are not listed.
	Skills []string `json:"skills"`
	Hooks  []string `json:"hooks"`
	// Additions name context that someone added to the profile afterwards.
	Additions []string `json:"additions"`
	History   History  `json:"history"`
	SignIn    SignIn   `json:"signIn"`

	// Env overrides and Args additions select the root for a provider process.
	Env  []string `json:"-"`
	Args []string `json:"-"`
}

// History is where the provider keeps this profile's conversations. Seats
// that share a profile share it.
type History struct {
	Path  string `json:"path"`
	Empty bool   `json:"empty"`
}

type SignInState string

const (
	SignInOwn SignInState = "own"
	// SignInShared is shown to be the person's normal sign-in.
	SignInShared SignInState = "shared"
	// SignInOther would work, but is neither: it may bill another account.
	SignInOther   SignInState = "other"
	SignInNone    SignInState = "none"
	SignInUnknown SignInState = "unknown"
)

// SignIn is the provider's own report. Command is for the person to run.
type SignIn struct {
	State SignInState `json:"state"`
	// Source names the kind of an other sign-in, never its account.
	Source  string `json:"source,omitzero"`
	Command string `json:"command"`
}

var (
	ErrName          = errors.New("A profile name uses 1 to 64 lowercase letters, digits, '.', '_' or '-', and starts with a letter or digit.")
	ErrUnsupported   = errors.New("Profiles support only claude, codex and agy.")
	ErrHomeDirectory = errors.New("From this directory the agent would load your own skills and settings from your home directory. Change to a folder inside a Git repository, or run git init in this project's folder, then launch again.")
	ErrAgyRoot       = errors.New("This agy does not accept --gemini_dir, which an isolated profile needs. Use an agy version that accepts it, or launch without a profile.")
)

// Supported reports whether provider can run in a profile.
func Supported(provider string) bool {
	_, ok := layouts[provider]
	return ok
}

// Environment is the provider's root selection alone, for reading a profile's
// existing sessions without preparing it.
func Environment(root home.Root, name, provider string) []string {
	layout, ok := layouts[provider]
	if !ok || !core.ValidProviderProfileName(name) {
		return nil
	}
	return layout.env(Directory(root, name, provider))
}

// WithoutProfile drops what an enclosing profile set, so a launch that names
// no profile uses the person's own setup.
func WithoutProfile(root home.Root, env []string) []string {
	prefix := filepath.Join(root.Dir, home.ProfilesDirectory) + string(filepath.Separator)
	inherited := func(entry string) bool {
		key, value, _ := strings.Cut(entry, "=")
		return invoke.IsProviderHomeKey(key) && strings.HasPrefix(value, prefix)
	}
	isolated := slices.ContainsFunc(env, func(entry string) bool {
		return strings.HasPrefix(entry, "CLAUDE_CONFIG_DIR=") && inherited(entry)
	})
	return slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		return inherited(entry) || isolated && slices.Contains(claudeSwitches, entry)
	})
}

// Ready reports whether a launch would use a sign-in the person expects.
func (s SignIn) Ready() bool { return s.State == SignInOwn || s.State == SignInShared }

// Inspect reports a profile and creates nothing.
func Inspect(ctx context.Context, root home.Root, name, provider, executable string) (Profile, error) {
	return describe(ctx, root, name, provider, executable, false)
}

// Prepare creates or refreshes the profile and reports it. It is safe to
// repeat, and for several seats at once.
func Prepare(ctx context.Context, root home.Root, name, provider, executable string) (Profile, error) {
	return describe(ctx, root, name, provider, executable, true)
}

// CheckDirectory refuses a working directory from which the provider would
// read the person's own folders in the home directory as project folders.
// Providers read a repository from its root; Claude also looks for skills in
// every parent of a directory outside a repository.
func CheckDirectory(provider, dir string) error {
	userHome, err := invoke.HomeDir()
	if err != nil {
		return err
	}
	if userHome, err = filepath.EvalSymlinks(userHome); err != nil {
		return err
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return err
	}
	if dir == userHome {
		return ErrHomeDirectory
	}
	for at := dir; ; at = filepath.Dir(at) {
		_, err := os.Lstat(filepath.Join(at, ".git"))
		repository := err == nil
		switch {
		case at == userHome && (repository || provider == string(core.DriverClaude)):
			return ErrHomeDirectory
		case repository, at == userHome, at == filepath.Dir(at):
			return nil
		}
	}
}

// Apply selects the profile for one launch of its provider.
func (p Profile) Apply(command ports.ProcessSpec) ports.ProcessSpec {
	command.Env = invoke.OverlayEnv(command.Env, p.Env)
	at := 0
	if p.Provider == string(core.DriverCodex) && len(command.Args) > 0 &&
		(command.Args[0] == "resume" || command.Args[0] == "fork") {
		at = 1
	}
	command.Args = slices.Insert(slices.Clone(command.Args), at, p.Args...)
	return command
}

// Directory is the provider root a profile name selects.
func Directory(root home.Root, name, provider string) string {
	return filepath.Join(root.Dir, home.ProfilesDirectory, name, provider)
}

func describe(ctx context.Context, root home.Root, name, provider, executable string, create bool) (Profile, error) {
	layout, ok := layouts[provider]
	switch {
	case !ok:
		return Profile{}, ErrUnsupported
	case !core.ValidProviderProfileName(name):
		return Profile{}, ErrName
	case !filepath.IsAbs(root.Dir):
		return Profile{}, errors.New("The profile data root must be absolute.")
	}
	dir := Directory(root, name, provider)
	p := Profile{Name: name, Provider: provider, Root: dir, Env: layout.env(dir),
		Hooks: install.ProfileHookEvents(provider), Skills: skills.Names(), Additions: []string{}}
	if layout.check != nil {
		if err := layout.check(ctx, executable, dir); err != nil {
			return Profile{}, err
		}
	}
	if create {
		if err := createLocked(ctx, root, dir, layout.create); err != nil {
			return Profile{}, fmt.Errorf("Could not prepare profile '%s': %w", name, err)
		}
	}
	info, err := os.Stat(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Profile{}, err
	}
	p.Exists = err == nil && info.IsDir()
	if p.Args, err = layout.args(dir); err != nil {
		return Profile{}, err
	}
	p.History = History{Path: filepath.Join(dir, layout.history)}
	if p.History.Empty, err = emptyDirectory(p.History.Path); err != nil {
		return Profile{}, err
	}
	p.SignIn = SignIn{State: SignInUnknown, Command: layout.signIn(dir)}
	if !p.Exists {
		// A provider's status command may create its root, so a report on a
		// profile that does not exist yet cannot ask it.
		if provider == string(core.DriverCodex) {
			// Codex refuses a root that does not exist.
			p.SignIn.Command = "mkdir -p " + core.CommandWord(dir) + " && " + p.SignIn.Command
		}
		return p, nil
	}
	if p.Skills, err = skillNames(filepath.Join(dir, layout.skills)); err != nil {
		return Profile{}, err
	}
	p.Additions = layout.additions(dir)
	p.SignIn.State, p.SignIn.Source = layout.status(ctx, root, executable, p)
	return p, nil
}

// createLocked lets seats that start together take turns: publishing skills
// refuses, rather than waits, while another publication runs.
func createLocked(ctx context.Context, root home.Root, dir string, create func(home.Root, string) error) error {
	if err := os.MkdirAll(root.Dir, 0700); err != nil {
		return err
	}
	state, err := os.OpenRoot(root.Dir)
	if err != nil {
		return err
	}
	defer state.Close()
	if err := state.MkdirAll(home.ProfilesDirectory, 0700); err != nil {
		return err
	}
	// The directory is the lock: on macOS, concurrent first opens of a new
	// lock file can report that it does not exist.
	lock, err := state.Open(home.ProfilesDirectory)
	if err != nil {
		return err
	}
	defer lock.Close()
	ctx, cancel := context.WithTimeout(ctx, prepareWait)
	defer cancel()
	for {
		held, err := sys.TryLockExclusive(lock)
		if err != nil {
			return err
		}
		if held {
			return create(root, dir)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("another launch is still preparing a profile: %w", ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func skillNames(dir string) ([]string, error) {
	names := []string{}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return names, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, entry.Name(), "SKILL.md")); err == nil {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}

func emptyDirectory(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	return len(entries) == 0, err
}
