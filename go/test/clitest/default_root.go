package clitest

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
)

// DefaultRootWorld is the one sanctioned exception to Environment's rule
// that every Core child names an explicit root: its children run with only
// HOME, PATH and the private tmux namespace, so they resolve their default
// data root under the world's HOME. The existing guard is unchanged. Only
// internal/cli/default_root_cutover_parity_test.go may construct one; the
// archtest TestDefaultRootWorldHasOneCaller keeps other callers out.
type DefaultRootWorld struct {
	home string
	path string
}

// NewDefaultRootWorld admits home only when it is a temporary path (as the
// caller's t.TempDir is), already resolved, and neither equal to, inside nor
// containing the account home.
func NewDefaultRootWorld(t testing.TB, home, path string) *DefaultRootWorld {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(home)
	if err != nil || resolved != home {
		t.Fatalf("default-root world HOME %q must exist and be resolved (%q, %v)", home, resolved, err)
	}
	if _, err := privatePath(home); err != nil {
		t.Fatalf("default-root world HOME %q: %v", home, err)
	}
	account, err := filepath.EvalSymlinks(accountHome)
	if accountHome == "" || err != nil {
		t.Fatalf("default-root world needs the account home to compare against (%q, %v)", accountHome, err)
	}
	for _, pair := range [][2]string{{account, home}, {home, account}} {
		if relative, err := filepath.Rel(pair[0], pair[1]); err == nil && filepath.IsLocal(relative) || pair[0] == pair[1] {
			t.Fatalf("default-root world HOME %q overlaps the account home", home)
		}
	}
	for _, entry := range filepath.SplitList(path) {
		if !strings.HasPrefix(entry, home+string(filepath.Separator)) && !slices.Contains(filepath.SplitList(ToolPath), entry) {
			t.Fatalf("default-root world PATH entry %q is neither private nor a system tool path", entry)
		}
	}
	return &DefaultRootWorld{home: home, path: path}
}

// Home is the world's HOME.
func (w *DefaultRootWorld) Home() string { return w.home }

// Run starts executable with exactly HOME, PATH (behind the provider
// blocker) and the test process's private tmux namespace: no XDG_*,
// TMT_HOME or TMT_GO_HOME is inherited or set.
func (w *DefaultRootWorld) Run(ctx context.Context, executable, dir string, args ...string) (ports.Bounded, error) {
	return w.RunInput(ctx, executable, dir, nil, args...)
}

// RunInput is Run with stdin.
func (w *DefaultRootWorld) RunInput(ctx context.Context, executable, dir string, stdin []byte, args ...string) (ports.Bounded, error) {
	if !filepath.IsAbs(executable) {
		return ports.Bounded{}, errors.New("Core test executable must be absolute")
	}
	path, err := providerblock.Guard(w.path)
	if err != nil {
		return ports.Bounded{}, fmt.Errorf("Core test PATH provider blocker: %w", err)
	}
	env := []string{"HOME=" + w.home, "PATH=" + path}
	pinned, err := tmuxNamespace(map[string]string{})
	if err != nil {
		return ports.Bounded{}, err
	}
	env = append(env, pinned...)
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "XDG_") || key == "TMT_HOME" || key == "TMT_GO_HOME" || invoke.IsProviderHomeKey(key) {
			return ports.Bounded{}, fmt.Errorf("default-root world must not set %s", key)
		}
	}
	signArchiveRecord(args)
	return (process.Runner{}).Run(ctx, ports.ProcessSpec{Path: executable, Args: args, Dir: dir, Env: env,
		Stdin: stdin, Timeout: 15 * time.Second, MaxOut: 1 << 20})
}
