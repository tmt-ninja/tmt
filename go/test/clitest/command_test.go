package clitest

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestMain(m *testing.M) { os.Exit(tmuxtest.RunGuarded(m)) }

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
