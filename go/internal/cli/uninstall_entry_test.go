package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestUninstallEmptyPrivatePrefixMatchesMainJSON(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (uninstall): they write provider or installation state, so they run only in GitHub Actions")
	}
	oracle := os.Getenv("TMT_GO_PARITY_NATIVE")
	if oracle == "" {
		t.Skip("main Rust executable not configured")
	}
	scratch := t.TempDir()
	native := filepath.Join(scratch, "tmt")
	goRoot := filepath.Join(scratch, flavor.Binary)
	prefix := filepath.Join(scratch, "absent-prefix")
	args := []string{"uninstall", "--prefix", prefix, "--json"}
	env := []string{
		"HOME=" + scratch, "PATH=" + scratch + ":/usr/bin:/bin", "TMUX_TMPDIR=" + scratch,
		"TMT_HOME=" + native, "XDG_CONFIG_HOME=" + filepath.Join(scratch, "config"),
		"XDG_DATA_HOME=" + filepath.Join(scratch, "data"), "XDG_STATE_HOME=" + filepath.Join(scratch, "state"),
		"XDG_CACHE_HOME=" + filepath.Join(scratch, "cache"),
	}
	want, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
		Path: oracle, Args: args, Dir: scratch, Env: env, Timeout: 8 * time.Second, MaxOut: 16 << 10,
	})
	if err != nil || want.ExitCode != 0 || len(want.Stderr) != 0 {
		t.Fatalf("native uninstall = %+v (%v)", want, err)
	}
	t.Setenv("HOME", scratch)
	t.Setenv("TMT_HOME", native)
	t.Setenv(flavor.EnvHome, goRoot)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(scratch, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(scratch, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(scratch, "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(scratch, "cache"))
	var stdout, stderr bytes.Buffer
	app := application{hookFlusherExecutable: filepath.Join(scratch, "unmanaged")}
	if status := app.run(t.Context(), args, &stdout, &stderr); status != 0 || stderr.Len() != 0 {
		t.Fatalf("Go uninstall status %d, stdout %s, stderr %s", status, stdout.String(), stderr.String())
	}
	want.Stdout = bytes.Replace(want.Stdout, []byte(native+`"`), []byte(goRoot+`"`), 1)
	if !bytes.Equal(stdout.Bytes(), want.Stdout) {
		t.Fatalf("Go JSON = %s\nmain JSON = %s", stdout.Bytes(), want.Stdout)
	}
	if _, err := os.Lstat(prefix); !os.IsNotExist(err) {
		t.Fatalf("uninstall created missing prefix: %v", err)
	}
	if _, err := os.Lstat(goRoot); !os.IsNotExist(err) {
		t.Fatalf("uninstall created missing data root: %v", err)
	}
}
