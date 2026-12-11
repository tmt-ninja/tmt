//go:build darwin || linux

package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

const bareVersionChildEnv = "TMT_GO_CLI_TEST_BARE_VERSION"

// A bare --version prints the version alone (native main.rs
// Invocation::Version) without completing the command grammar or decoding
// the help pages: a process that asks only for its version pays for neither.
func TestBareVersionBuildsNoGrammar(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), self, "-test.run=^$")
	world := t.TempDir()
	cmd.Env = append(tmuxtest.GuardEnv(), "TMPDIR="+os.TempDir(), "HOME="+world, "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
		"TMT_HOME="+filepath.Join(world, "state"), flavor.EnvHome+"="+filepath.Join(world, "state"), bareVersionChildEnv+"=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := clitest.Output(cmd)
	if err != nil || string(out) != Version+"\n" || stderr.String() != "grammar built=false\n" {
		t.Fatalf("bare --version: %v, stdout %q, stderr %q", err, out, &stderr)
	}
}
