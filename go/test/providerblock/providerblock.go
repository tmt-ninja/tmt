// Package providerblock keeps tests from ever running a real provider CLI.
//
// A test PATH usually ends with system directories (clitest.ToolPath includes
// /opt/homebrew/bin) or the host PATH (~/.local/bin). On a developer machine
// those hold the real pi, claude, codex, gemini or agy, so a fixture that
// forgets its fake, or a pane that loses the fixture PATH, would run the real
// program. Guard inserts a directory of stub executables just before the
// first non-private PATH entry, for exactly the provider names that a later
// entry would otherwise resolve. Fixture directories placed first still win;
// anything that falls through runs a stub that reports the block and exits
// 97. Names no later entry resolves stay unresolved, so "not installed"
// behavior is unchanged.
package providerblock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// Names are the provider executables a test must never reach for real.
var Names = []string{"pi", "claude", "codex", "gemini", "agy", "opencode", "cursor-agent"}

// ExitCode is the status a blocked provider stub exits with.
const ExitCode = 97

const dirPrefix = "tmt-go-provider-block-"

var (
	mu      sync.Mutex
	stubs   = map[string]string{}
	created []string
	baseDir string
)

// UseParentDir makes this process create its blocker directories inside dir,
// a directory its parent test process owns and removes. A re-executed child
// that is killed before its own cleanup then leaves nothing behind.
func UseParentDir(dir string) {
	mu.Lock()
	defer mu.Unlock()
	baseDir = dir
}

// Guard returns path with a blocker directory inserted before its first
// non-private entry, or path unchanged when no real provider would resolve.
func Guard(path string) (string, error) {
	// Drop any earlier blocker: it may sit after a host entry by now, and the
	// guard is recomputed for this exact PATH.
	var inherited []string
	entries := slices.DeleteFunc(filepath.SplitList(path), func(entry string) bool {
		if strings.HasPrefix(filepath.Base(entry), dirPrefix) {
			inherited = append(inherited, entry)
			return true
		}
		return false
	})
	first := slices.IndexFunc(entries, func(entry string) bool { return !private(entry) })
	if first < 0 {
		return strings.Join(entries, string(os.PathListSeparator)), nil
	}
	var blocked []string
	for _, name := range Names {
		for _, entry := range entries[first:] {
			if executable(filepath.Join(entry, name)) {
				blocked = append(blocked, name)
				break
			}
		}
	}
	if len(blocked) == 0 {
		return strings.Join(entries, string(os.PathListSeparator)), nil
	}
	dir, err := stubDir(blocked, inherited)
	if err != nil {
		return "", err
	}
	out := append(append(append([]string(nil), entries[:first]...), dir), entries[first:]...)
	return strings.Join(out, string(os.PathListSeparator)), nil
}

func stubDir(names []string, inherited []string) (string, error) {
	key := strings.Join(names, ",")
	mu.Lock()
	defer mu.Unlock()
	if dir, ok := stubs[key]; ok {
		return dir, nil
	}
	// A child test process reuses its parent's blocker when it already holds
	// exactly these stubs, so re-executed processes create no directory.
	for _, dir := range inherited {
		if hasExactStubs(dir, names) {
			stubs[key] = dir
			return dir, nil
		}
	}
	dir, err := os.MkdirTemp(baseDir, dirPrefix)
	if err != nil {
		return "", err
	}
	// Record the creating process so a dir left by a process that never ran
	// its guard cleanup can be traced (not an executable, so never resolved).
	_ = os.WriteFile(filepath.Join(dir, ".creator"), []byte(fmt.Sprintf("%s pid=%d ppid=%d\n", os.Args[0], os.Getpid(), os.Getppid())), 0o600)
	for _, name := range names {
		script := fmt.Sprintf("#!/bin/sh\necho 'tmt-go test guard: blocked real provider %s' >&2\nexit %d\n", name, ExitCode)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o700); err != nil {
			return "", err
		}
	}
	stubs[key] = dir
	created = append(created, dir)
	return dir, nil
}

func hasExactStubs(dir string, names []string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	stubCount := 0
	for _, entry := range entries {
		if entry.Name() != ".creator" {
			stubCount++
		}
	}
	if stubCount != len(names) {
		return false
	}
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || !strings.Contains(string(data), "blocked real provider "+name) {
			return false
		}
	}
	return true
}

// Cleanup removes the blocker directories this process created. A test
// process calls it once, after its last child has exited.
func Cleanup() error {
	mu.Lock()
	defer mu.Unlock()
	var errs []error
	for _, dir := range created {
		errs = append(errs, os.RemoveAll(dir))
	}
	created = nil
	clear(stubs)
	return errors.Join(errs...)
}

// private reports whether entry lies under the process temp directory, where
// fixtures and t.TempDir live.
func private(entry string) bool {
	if entry == "" || !filepath.IsAbs(entry) {
		return false
	}
	candidates := []string{filepath.Clean(entry)}
	if resolved, err := filepath.EvalSymlinks(entry); err == nil {
		candidates = append(candidates, resolved)
	}
	var roots []string
	mu.Lock()
	current := tempRoots
	mu.Unlock()
	for _, root := range current() {
		roots = append(roots, filepath.Clean(root))
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			roots = append(roots, resolved)
		}
	}
	for _, candidate := range candidates {
		for _, root := range roots {
			if rel, err := filepath.Rel(root, candidate); err == nil && filepath.IsLocal(rel) {
				return true
			}
		}
	}
	return false
}

// tempRoots is a variable so the package test can model a non-private
// system directory inside its own temp tree.
var tempRoots = func() []string {
	// /tmp too: fixtures that need short socket paths create their worlds
	// there, and no provider CLI is installed under it.
	return []string{os.TempDir(), "/tmp"}
}

func executable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0
}

// OverridePrivateRoots makes only roots count as private until the returned
// restore runs. A guard test uses it to model a host directory inside its own
// temp tree; production test code never calls it.
func OverridePrivateRoots(roots ...string) (restore func()) {
	mu.Lock()
	defer mu.Unlock()
	saved := tempRoots
	tempRoots = func() []string { return roots }
	return func() {
		mu.Lock()
		defer mu.Unlock()
		tempRoots = saved
	}
}
