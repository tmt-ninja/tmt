package clitest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestMain(m *testing.M) { os.Exit(RunGuarded(m, false)) }

func TestCoreSubprocessRefusesDefaultsAndUnprovedPaths(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "home")
	data := filepath.Join(dir, "db")
	config := filepath.Join(dir, "config")
	link := filepath.Join(dir, "linked")
	if err := os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "launched")
	valid := []string{"HOME=" + home, "TMT_HOME=" + data, "XDG_CONFIG_HOME=" + config, "PATH=/usr/bin:/bin"}
	for _, tc := range []struct {
		name string
		env  []string
	}{
		{"ambient", nil},
		{"no HOME", valid[1:]},
		{"no data root", append([]string(nil), valid[0], valid[2], valid[3])},
		{"native home default", append(append([]string(nil), valid...), "TMT_HOME="+filepath.Join(home, ".config", "tmt"))},
		{"native XDG default", append(append([]string(nil), valid...), "TMT_HOME="+filepath.Join(config, "tmt"))},
		{"isolated Go default", append(append([]string(nil), valid...), "TMT_GO_HOME="+filepath.Join(home, ".local", "share", "tmt-go"))},
		{"outside temporary roots", append(append([]string(nil), valid...), "TMT_HOME=/no-core-test-root")},
		{"symlink", append(append([]string(nil), valid...), "TMT_HOME="+link)},
		{"untrusted Codex home", append(append([]string(nil), valid...), "CODEX_HOME=/no-provider-home")},
		{"untrusted Gemini home", append(append([]string(nil), valid...), "GEMINI_CLI_HOME=/no-provider-home")},
		{"untrusted Pi home", append(append([]string(nil), valid...), "PI_CODING_AGENT_DIR="+link)},
		{"untrusted path", append(append([]string(nil), valid...), "PATH=relative:/bin")},
		{"untrusted state", append(append([]string(nil), valid...), "XDG_STATE_HOME=/no-core-test-state")},
		{"untrusted XDG", append(append([]string(nil), valid...), "XDG_CONFIG_HOME=/no-core-test-config")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", `printf ran >"$1"`, "fixture", marker)
			cmd.Env = tc.env
			if err := Run(cmd); err == nil {
				t.Fatal("unguarded launch was admitted")
			}
			if _, err := os.Lstat(marker); !os.IsNotExist(err) {
				t.Fatalf("refused command reached the fixture marker: %v", err)
			}
		})
	}

	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c",
		`printf '%s\n' "$HOME" "$XDG_CONFIG_HOME" "$TMT_HOME" "$TMT_GO_HOME" "$PATH"`)
	cmd.Env = valid
	want := home + "\n" + config + "\n" + data + "\n" + filepath.Join(home, ".clitest-tmt_go_home") + "\n/usr/bin:/bin\n"
	if got, err := Output(cmd); err != nil || string(got) != want {
		t.Fatalf("valid isolated child: %q %v", got, err)
	}
}

// A Core child built from scratch must stay in the test's private tmux
// namespace: with no TMUX_TMPDIR, a caller probe with no TMUX would otherwise
// select the host's default server (go-2's 12-03 slip). The child inherits
// the guard root and marker; a host TMUX or TMUX_TMPDIR is refused.
func TestEnvironmentPinsThePrivateTmuxNamespace(t *testing.T) {
	home := t.TempDir()
	base := []string{"HOME=" + home, "TMT_GO_HOME=" + filepath.Join(home, "tmt-go")}
	lookup := func(env []string, key string) string {
		value := ""
		for _, entry := range env {
			if v, ok := strings.CutPrefix(entry, key+"="); ok {
				value = v
			}
		}
		return value
	}
	env, err := Environment(base)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := lookup(env, "TMUX_TMPDIR"), os.Getenv("TMUX_TMPDIR"); got == "" || got != want {
		t.Fatalf("child TMUX_TMPDIR = %q, want the guard root %q", got, want)
	}
	if got := lookup(env, invoke.TmuxGuardEnv); got == "" || got != os.Getenv(invoke.TmuxGuardEnv) {
		t.Fatalf("child guard marker = %q", got)
	}
	private := t.TempDir()
	if _, err := Environment(append(slices.Clone(base), "TMUX_TMPDIR="+private, "TMUX="+filepath.Join(private, "s")+",1,0")); err != nil {
		t.Fatalf("a private namespace was refused: %v", err)
	}
	hostDefault := tmuxtestHostDefault()
	for name, extra := range map[string]string{
		"host TMUX":            "TMUX=" + hostDefault + ",1,0",
		"host TMUX_TMPDIR":     "TMUX_TMPDIR=" + filepath.Dir(filepath.Dir(hostDefault)),
		"foreign guard marker": invoke.TmuxGuardEnv + "=" + filepath.Join(private, "other"),
	} {
		if _, err := Environment(append(slices.Clone(base), extra)); err == nil {
			t.Fatalf("%s was admitted", name)
		}
	}
}

// tmuxtestHostDefault is the host's default socket path (never contacted).
func tmuxtestHostDefault() string {
	return filepath.Join("/tmp", "tmux-"+strconv.Itoa(os.Getuid()), "default")
}

func TestHostedOnlyRowsAreNamedFromArgv(t *testing.T) {
	for _, row := range []struct {
		argv []string
		want string
	}{
		{[]string{"install"}, "install"},
		{[]string{"install", "claude", "--yes"}, "install"},
		{[]string{"--json", "install"}, "install"},
		{[]string{"uninstall", "--yes"}, "uninstall"},
		{[]string{"setup"}, "setup"},
		{[]string{"setup", "claude", "--yes"}, "setup"},
		{[]string{"extension", "install", "ops", "--skills"}, "extension install --skills"},
		{[]string{"extension", "install", "--skills=all", "ops"}, "extension install --skills"},
		{[]string{"__native-install", "/prefix"}, "__native-install"},
		{[]string{"__native-refresh-skills"}, "__native-refresh-skills"},
		{[]string{"__native-upgrade-extensions"}, "__native-upgrade-extensions"},
		{[]string{"api", "skills.install"}, "api skills.install"},
		{[]string{"api", "skills.remove"}, "api skills.remove"},
		{[]string{"skills", "install"}, "skills install"},
		{[]string{"skills", "uninstall", "tmt"}, "skills uninstall"},
		{[]string{"skills", "rm", "tmt"}, "skills rm"},
		{[]string{"skills", "remove"}, "skills remove"},
		{[]string{"upgrade"}, "upgrade"},
		{[]string{"update", "--channel", "alpha"}, "update"},
		{[]string{"extension", "rm", "ops"}, "extension rm"},
		{[]string{"extension", "uninstall", "ops", "--yes"}, "extension uninstall"},
		{[]string{"extension", "upgrade", "ops"}, "extension upgrade"},
		{[]string{"extension", "update", "ops"}, "extension update"},
		// Neighbours: they read, or write something else.
		{[]string{"upgrade", "--help"}, ""},
		{[]string{"extension", "rm", "--help"}, ""},
		{[]string{"extension", "ls"}, ""},
		{[]string{"extension", "hooks", "enable", "ops"}, ""},
		{[]string{"extension"}, ""},
		{nil, ""},
		{[]string{"setup", "--status"}, ""},
		{[]string{"setup", "claude", "--status", "--json"}, ""},
		{[]string{"setup", "--help"}, ""},
		{[]string{"install", "--help"}, ""},
		{[]string{"uninstall", "-h"}, ""},
		{[]string{"extension", "install", "ops"}, ""},
		{[]string{"extension", "install", "--skills", "--help"}, ""},
		{[]string{"driver", "install", "herdr"}, ""},
		{[]string{"driver", "setup"}, ""},
		{[]string{"api", "skills.list"}, ""},
		{[]string{"api", "storage.root"}, ""},
		{[]string{"api"}, ""},
		{[]string{"api", "--session"}, ""},
		{[]string{"skills", "ls"}, ""},
		{[]string{"learn", "--skill", "install"}, ""},
		{[]string{"talk", "Ada", "install"}, ""},
		{[]string{"-c", `printf ran >"$1"`, "fixture", "install"}, ""},
	} {
		if got := hostedOnlyRow(row.argv); got != row.want {
			t.Errorf("hostedOnlyRow(%q) = %q, want %q", row.argv, got, row.want)
		}
	}
}

func TestHostedOnlyRowIsRefusedAtBothDoorsOutsideActions(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "launched")
	// A stand-in for the CLI: /bin/sh runs the file its first operand names in
	// this directory, which records the words it was given.
	for _, name := range []string{"uninstall", "setup"} {
		body := "printf '%s\\n' \"$0 $*\" >>'" + marker + "'\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"HOME=" + filepath.Join(dir, "home"), "TMT_HOME=" + filepath.Join(dir, "db"),
		"XDG_CONFIG_HOME=" + filepath.Join(dir, "config"), "PATH=/usr/bin:/bin"}
	doors := map[string]func(args ...string) error{
		"Run": func(args ...string) error {
			cmd := exec.CommandContext(t.Context(), "/bin/sh", args...)
			cmd.Env, cmd.Dir = env, dir
			return Run(cmd)
		},
		"Start": func(args ...string) error {
			cmd := exec.CommandContext(t.Context(), "/bin/sh", args...)
			cmd.Env, cmd.Dir = env, dir
			if err := Start(cmd); err != nil {
				return err
			}
			return cmd.Wait()
		},
		"Output": func(args ...string) error {
			cmd := exec.CommandContext(t.Context(), "/bin/sh", args...)
			cmd.Env, cmd.Dir = env, dir
			_, err := Output(cmd)
			return err
		},
		"CombinedOutput": func(args ...string) error {
			cmd := exec.CommandContext(t.Context(), "/bin/sh", args...)
			cmd.Env, cmd.Dir = env, dir
			_, err := CombinedOutput(cmd)
			return err
		},
		"RunSpec": func(args ...string) error {
			out, err := RunSpec(t.Context(), ports.ProcessSpec{Path: "/bin/sh", Args: args, Dir: dir, Env: env,
				Timeout: 5 * time.Second, MaxOut: 64})
			if err == nil && out.ExitCode != 0 {
				return fmt.Errorf("exit %d: %s", out.ExitCode, out.Stderr)
			}
			return err
		},
	}
	ran := func() string {
		body, err := os.ReadFile(marker)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return string(body)
	}
	for name, door := range doors {
		t.Run(name, func(t *testing.T) {
			if err := os.Remove(marker); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			t.Setenv("GITHUB_ACTIONS", "")
			err := door("uninstall", "--yes")
			if err == nil || !strings.Contains(err.Error(), `"uninstall --yes" is a hosted-only row (uninstall)`) ||
				!strings.Contains(err.Error(), "runs only in GitHub Actions") {
				t.Fatalf("local uninstall: %v", err)
			}
			if got := ran(); got != "" {
				t.Fatalf("the refused command ran: %q", got)
			}
			// A neighbour is admitted here, and the row itself in Actions.
			if err := door("setup", "--status"); err != nil {
				t.Fatalf("setup --status: %v", err)
			}
			t.Setenv("GITHUB_ACTIONS", "true")
			if err := door("uninstall", "--yes"); err != nil {
				t.Fatalf("hosted uninstall: %v", err)
			}
			if got := ran(); got != "setup --status\nuninstall --yes\n" {
				t.Fatalf("admitted commands = %q", got)
			}
		})
	}
}

func TestCachedBuildSeparatesFlagsAndPrivateCopies(t *testing.T) {
	const pkg = "../fixtures/fakehookcaller"
	ctx := t.Context()
	first, err := CachedBuild(ctx, pkg)
	if err != nil {
		t.Fatal(err)
	}
	again, err := CachedBuild(ctx, pkg)
	if err != nil || first != again {
		t.Fatalf("same build = %q, %v, want %q", again, err, first)
	}
	tagged, err := CachedBuild(ctx, pkg, "-tags=nativecompat")
	if err != nil || first == tagged {
		t.Fatalf("tagged build = %q, %v", tagged, err)
	}
	dst := filepath.Join(t.TempDir(), "copy")
	if err := CopyBuild(ctx, dst, pkg); err != nil {
		t.Fatal(err)
	}
	original, err := os.Stat(first)
	if err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(t.TempDir(), "read-only")
	if err := LinkBuild(ctx, linked, pkg); err != nil {
		t.Fatal(err)
	}
	linkInfo, err := os.Stat(linked)
	if err != nil || !os.SameFile(original, linkInfo) {
		t.Fatalf("read-only fixture must use the completed build: %v", err)
	}
	if err := LinkBuild(ctx, dst, pkg); !os.IsExist(err) {
		t.Fatalf("link over private copy: %v", err)
	}
	copyInfo, err := os.Stat(dst)
	if err != nil || os.SameFile(original, copyInfo) || copyInfo.Size() != original.Size() || copyInfo.Mode()&0100 == 0 {
		t.Fatalf("private executable = %v, %v", copyInfo, err)
	}
}
