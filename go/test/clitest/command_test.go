package clitest

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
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
