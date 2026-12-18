package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

func TestUninstallEmptyPrivatePrefix(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (uninstall): they write provider or installation state, so they run only in GitHub Actions")
	}
	scratch := t.TempDir()
	goRoot := filepath.Join(scratch, flavor.Binary)
	prefix := filepath.Join(scratch, "absent-prefix")
	args := []string{"uninstall", "--prefix", prefix, "--json"}
	t.Setenv("HOME", scratch)
	t.Setenv("TMT_HOME", filepath.Join(scratch, "native"))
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
	want := fmt.Sprintf(`{"removed":[],"kept":[],"data":{"path":%q,"deleted":false}}`+"\n", goRoot)
	if stdout.String() != want {
		t.Fatalf("JSON = %s, want %s", &stdout, want)
	}
	if _, err := os.Lstat(prefix); !os.IsNotExist(err) {
		t.Fatalf("uninstall created missing prefix: %v", err)
	}
	if _, err := os.Lstat(goRoot); !os.IsNotExist(err) {
		t.Fatalf("uninstall created missing data root: %v", err)
	}
}
