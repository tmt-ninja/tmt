package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func linkFixtureScript(t *testing.T, path, script string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := clitest.LinkScript(path, script); err != nil {
		t.Fatal(err)
	}
}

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
	runCLIWorlds(t, true, test)
}

func runCLIWorlds(t *testing.T, includeNative bool, test func(t *testing.T, w *cliProcessWorld)) {
	t.Helper()
	binary := filepath.Join(t.TempDir(), flavor.Binary)
	// A hard link to the cached build: no writable descriptor is ever open
	// on the executed inode, so a concurrent fork cannot make exec fail
	// with ETXTBSY (#7724).
	var flags []string
	if flavor.NativeCompatible {
		flags = append(flags, "-tags=nativecompat")
	}
	// A cold build must not consume the running world's deadline.
	build, stop := context.WithTimeout(t.Context(), time.Minute)
	err := clitest.LinkBuild(build, binary, "../../cmd/tmt", flags...)
	stop()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	t.Cleanup(cancel)
	for _, tc := range []struct{ name, executable, homeKey, database, binary string }{
		{"go", binary, flavor.EnvHome, home.DatabaseName, flavor.Binary},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Not t.TempDir, whose long name leaves a built-in terminal's
			// socket too little of its 100 bytes.
			sandbox, err := os.MkdirTemp("", "w-")
			if err != nil {
				t.Fatal(err)
			}
			// A terminal that is just ending may still write; what is left goes
			// with the run's folder.
			t.Cleanup(func() { _ = os.RemoveAll(sandbox) })
			// clitest refuses the default XDG_CONFIG_HOME/tmt root that
			// cli-process.ts uses as globalDir, so the root is explicit.
			root := filepath.Join(sandbox, "state")
			tripwireDir := filepath.Join(sandbox, "task-owned-tripwire")
			if err := os.Mkdir(tripwireDir, 0700); err != nil {
				t.Fatal(err)
			}
			script := "#!/bin/sh\nprintf \"%s\\n\" \"$*\" >> \"$TMT_TEST_TMUX_LOG\"\nexit 97\n"
			// A hard link to one written copy: no world opens the executed
			// tripwire for writing while other tests fork (#7731).
			if err := clitest.LinkScript(filepath.Join(tripwireDir, "tmux"), script); err != nil {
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
	res, err := w.runBounded(args)
	if err != nil {
		w.t.Fatalf("%v: %v", args, err)
	}
	return res
}

// runBounded runs one bounded CLI process; it never touches w.t, so concurrent
// callers may use it from their own goroutines.
func (w *cliProcessWorld) runBounded(args []string) (ports.Bounded, error) {
	env := make([]string, 0, len(w.env))
	for key, value := range w.env {
		env = append(env, key+"="+value)
	}
	slices.Sort(env)
	return clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: w.executable, Args: args, Dir: w.sandbox, Env: env,
		Timeout: 10 * time.Second, MaxOut: 1 << 20})
}

// jsonCommands runs every argument list at once, each in its own process,
// and returns their JSON documents in order. The processes start together
// in this test, never as parallel subtests that wait for a -parallel slot
// while the world's budget runs.
func (w *cliProcessWorld) jsonCommands(commands ...[]string) []map[string]any {
	w.t.Helper()
	results := make([]ports.Bounded, len(commands))
	errs := make([]error, len(commands))
	var wg sync.WaitGroup
	for i, args := range commands {
		wg.Go(func() { results[i], errs[i] = w.runBounded(append(slices.Clone(args), "--json")) })
	}
	wg.Wait()
	docs := make([]map[string]any, len(commands))
	for i, result := range results {
		if errs[i] != nil {
			w.t.Fatalf("%q: %v", commands[i], errs[i])
		}
		if result.ExitCode != 0 || result.Signal != 0 || result.Truncated || len(result.Stderr) != 0 || json.Unmarshal(result.Stdout, &docs[i]) != nil || docs[i] == nil {
			w.t.Fatalf("%q: exit %d stdout %q stderr %q", commands[i], result.ExitCode, result.Stdout, result.Stderr)
		}
	}
	return docs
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

func (w *cliProcessWorld) jsonCommand(args ...string) map[string]any {
	w.t.Helper()
	result := w.run(append(args, "--json")...)
	var doc map[string]any
	if result.ExitCode != 0 || result.Signal != 0 || result.Truncated || len(result.Stderr) != 0 || json.Unmarshal(result.Stdout, &doc) != nil || doc == nil {
		w.t.Fatalf("%q: exit %d stdout %q stderr %q", args, result.ExitCode, result.Stdout, result.Stderr)
	}
	return doc
}

func (w *cliProcessWorld) storedRows(statement string) []map[string]any {
	w.t.Helper()
	db, err := sql.Open("sqlite", storagetest.ReadOnlyOracleDSN(w.database))
	if err != nil {
		w.t.Fatal(err)
	}
	defer db.Close()
	return storagetest.QueryRows(w.t, w.ctx, db, statement)
}

func (w *cliProcessWorld) requireOutput(args []string, parts ...string) {
	w.t.Helper()
	result := w.run(args...)
	for _, part := range parts {
		if result.ExitCode != 0 || !strings.Contains(string(result.Stdout), part) {
			w.t.Fatalf("%q: expected %q, got exit %d %q %q", args, part, result.ExitCode, result.Stdout, result.Stderr)
		}
	}
}

func (w *cliProcessWorld) requireText(want string, args ...string) {
	w.t.Helper()
	got := w.run(args...)
	if got.ExitCode != 0 || len(got.Stderr) != 0 || string(got.Stdout) != want {
		w.t.Fatalf("%q: exit %d stdout %q stderr %q, want %q", args, got.ExitCode, got.Stdout, got.Stderr, want)
	}
}

func (w *cliProcessWorld) unchangedSandbox() func() {
	w.t.Helper()
	w.calibrateTripwire()
	before := snapshotInstallFixture(w.t, w.sandbox)
	return func() {
		w.t.Helper()
		if !maps.Equal(before, snapshotInstallFixture(w.t, w.sandbox)) {
			w.t.Fatal("command changed sandbox before admission")
		}
		w.requireNoDatabase()
		w.requireNoTmux()
	}
}

// Verify PATH selects the private tripwire and that both its exit and log
// are observable. Offline cases reject any subsequent invocation.
func (w *cliProcessWorld) calibrateTripwire() {
	w.t.Helper()
	path, ok := invoke.FindExecutable("tmux", w.env["PATH"])
	if !ok || path != filepath.Join(w.sandbox, "task-owned-tripwire", "tmux") {
		w.t.Fatalf("unexpected tmux path %q", path)
	}
	probe := *w
	probe.executable = path
	result := probe.run()
	log, err := os.ReadFile(w.tripwire)
	if result.ExitCode != 97 || len(result.Stdout)+len(result.Stderr) != 0 || err != nil || string(log) != "\n" {
		w.t.Fatalf("tripwire result %+v, log %q (%v)", result, log, err)
	}
	if err := os.Remove(w.tripwire); err != nil {
		w.t.Fatal(err)
	}
}

func (w *cliProcessWorld) preflightError(status int, code string, args ...string) string {
	w.t.Helper()
	return w.commandError(status, code, append(args, "--json")...)
}

func (w *cliProcessWorld) commandError(status int, code string, args ...string) string {
	w.t.Helper()
	result := w.run(args...)
	var doc struct {
		Error struct{ Code, Message string }
	}
	if result.ExitCode != status || result.Signal != 0 || result.Truncated || len(result.Stderr) != 0 || json.Unmarshal(result.Stdout, &doc) != nil || doc.Error.Code != code || doc.Error.Message == "" {
		w.t.Fatalf("%q: want exit %d and %s, got %+v stdout %q stderr %q", args, status, code, result, result.Stdout, result.Stderr)
	}
	if len(args) == 3 && args[0] == "identity" && args[1] == "show" && strings.Contains(string(result.Stdout), "--identity") {
		w.t.Fatalf("unexpected identity selector in %q", result.Stdout)
	}
	return doc.Error.Message
}

func (w *cliProcessWorld) requireEmptyTables(tables ...string) {
	w.t.Helper()
	db, err := sql.Open("sqlite", storagetest.ReadOnlyOracleDSN(w.database))
	if err != nil {
		w.t.Fatal(err)
	}
	defer db.Close()
	for _, table := range tables {
		var count int
		if err := db.QueryRowContext(w.ctx, "SELECT COUNT(*) FROM "+table).Scan(&count); err != nil || count != 0 {
			w.t.Fatalf("%s count %d (%v)", table, count, err)
		}
	}
}
