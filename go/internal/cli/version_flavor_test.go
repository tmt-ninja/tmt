package cli

import (
	"bytes"
	"os"
	"regexp"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// A build without -X cli.Version reports its flavor's dev version: the
// shipped tmt reports native's workspace version as a native dev build does,
// and the development tmt-go keeps its own.
func TestVersionWithoutInjectionIsTheFlavorDevVersion(t *testing.T) {
	if Version != flavor.DevVersion {
		t.Fatalf("Version = %q, want the flavor's dev version %q", Version, flavor.DevVersion)
	}
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv(flavor.EnvHome, t.TempDir())
	var stdout, stderr bytes.Buffer
	if status := Main([]string{"--version"}, &stdout, &stderr); status != 0 || stdout.String() != flavor.DevVersion+"\n" || stderr.Len() != 0 {
		t.Fatalf("exit %d, stdout %q, stderr %q", status, &stdout, &stderr)
	}
	if !flavor.NativeCompatible {
		if flavor.DevVersion != "0.0.0-go-dev" {
			t.Fatalf("isolated dev version %q", flavor.DevVersion)
		}
		return
	}
	manifest, err := os.ReadFile("../../../rust/Cargo.toml")
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`(?m)^\[workspace\.package\]\n(?:[^\[\n].*\n)*?version = "([^"]+)"`).FindSubmatch(manifest)
	if match == nil || string(match[1]) != flavor.DevVersion {
		t.Fatalf("native workspace version %q, the shipped tmt's dev version %q", match, flavor.DevVersion)
	}
}
