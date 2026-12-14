package cli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// cliProcessWorld is one private sandbox like cli-process.ts withSandbox plus
// tmux-tripwire.ts installTmuxTripwire: a task-owned tmux ahead of the
// provider blocker records every call into the test's temp dir and exits 97.
type cliProcessWorld struct {
	t          *testing.T
	ctx        context.Context
	executable string
	binary     string // the command name printed in hints
	root       string // sandbox.globalDir
	database   string
	config     string
	tripwire   string // tmux-invocations.log
	sandbox    string
	env        map[string]string
}

func forEachOfflineRuntime(t *testing.T, test func(t *testing.T, w *cliProcessWorld)) {
	t.Helper()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		test(t, w)
		w.requireNoTmux()
	})
}

func forEachCLIRuntime(t *testing.T, test func(t *testing.T, w *cliProcessWorld)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	binary := filepath.Join(t.TempDir(), flavor.Binary)
	buildPrivateFixture(t, ctx, binary, "../../cmd/tmt")
	for _, tc := range []struct{ name, executable, homeKey, database, binary string }{
		{"go", binary, flavor.EnvHome, home.DatabaseName, flavor.Binary},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME", "tmt.db", "tmt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.executable == "" {
				t.Skip("set TMT_GO_PARITY_NATIVE to a rebuilt native tmt")
			}
			sandbox := t.TempDir()
			// clitest refuses the default XDG_CONFIG_HOME/tmt root that
			// cli-process.ts uses as globalDir, so the root is explicit.
			root := filepath.Join(sandbox, "state")
			tripwireDir := filepath.Join(sandbox, "task-owned-tripwire")
			if err := os.Mkdir(tripwireDir, 0700); err != nil {
				t.Fatal(err)
			}
			script := "#!/bin/sh\nprintf \"%s\\n\" \"$*\" >> \"$TMT_TEST_TMUX_LOG\"\nexit 97\n"
			if err := os.WriteFile(filepath.Join(tripwireDir, "tmux"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			home := filepath.Join(sandbox, "home")
			if err := os.Mkdir(home, 0700); err != nil {
				t.Fatal(err)
			}
			w := &cliProcessWorld{t: t, ctx: ctx, executable: tc.executable, binary: tc.binary, root: root,
				database: filepath.Join(root, tc.database), config: filepath.Join(root, "config.json"),
				tripwire: filepath.Join(sandbox, "tmux-invocations.log"), sandbox: sandbox,
				env: map[string]string{
					"HOME": home, "XDG_CONFIG_HOME": filepath.Join(sandbox, "config"), tc.homeKey: root,
					"CODEX_HOME": filepath.Join(home, ".codex"), "TMT_AGENT": "1", "SHELL": "/bin/sh",
					"PATH":              tripwireDir + ":" + clitest.ToolPath,
					"TMT_TEST_TMUX_LOG": filepath.Join(sandbox, "tmux-invocations.log"),
				}}
			for _, entry := range tmuxtest.GuardEnv() {
				key, value, _ := strings.Cut(entry, "=")
				w.env[key] = value
			}
			test(t, w)
		})
	}
}

func (w *cliProcessWorld) run(args ...string) ports.Bounded {
	w.t.Helper()
	env := make([]string, 0, len(w.env))
	for key, value := range w.env {
		env = append(env, key+"="+value)
	}
	slices.Sort(env)
	res, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: w.executable, Args: args, Dir: w.sandbox, Env: env,
		Timeout: 10 * time.Second, MaxOut: 1 << 20})
	if err != nil {
		w.t.Fatalf("%v: %v", args, err)
	}
	return res
}

func (w *cliProcessWorld) requireNoTmux() {
	w.t.Helper()
	if data, err := os.ReadFile(w.tripwire); !errors.Is(err, fs.ErrNotExist) {
		w.t.Fatalf("tmux was invoked: %q (%v)", data, err)
	}
}

func (w *cliProcessWorld) requireNoDatabase() {
	w.t.Helper()
	if _, err := os.Lstat(w.database); !errors.Is(err, fs.ErrNotExist) {
		w.t.Fatalf("database was created: %v", err)
	}
}
