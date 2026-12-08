package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// TestUpgradeHumanRefusalsMatchNative pairs the human form of the upgrade
// refusals a user sees from an unmanaged install or a mistyped selection:
// the exit status and the exact stdout and stderr. Both runtimes get a
// private HOME, XDG, TMT_HOME and TMT_GO_HOME and a loopback-only proxy, so
// any release request would fail rather than reach the network. Only the
// world root and the binary name are masked. After each arm the real
// home's guidance targets must be unchanged.
func TestUpgradeHumanRefusalsMatchNative(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (upgrade): they write provider or installation state, so they run only in GitHub Actions")
	}
	if flavor.Trial {
		t.Skip("the trial refuses upgrade before installation discovery")
	}
	realHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	before := realGuidanceSnapshot(realHome)
	rows := [][]string{
		{"upgrade"},
		{"update"},
		{"update", "--channel", "beta"},
		{"upgrade", "--to", "5.0.0", "--unpin"},
		{"upgrade", "--channel", "pr01"},
		{"upgrade", "--channel", "pr2147483648"},
		{"upgrade", "--channel", "PR2"},
		// An unmanaged executable is refused as such whatever was selected,
		// after the schema-ahead warning.
		{"upgrade", "--channel", "pr5"},
		{"upgrade", "--allow-schema-ahead"},
		{"upgrade", "--channel", "pr5", "--allow-schema-ahead"},
		{"upgrade", "--channel", "stable"},
		{"upgrade", "--channel", "alpha"},
		{"upgrade", "--to", "5.0.0"},
		{"upgrade", "--to", "not-a-version"},
		{"upgrade", "--unpin"},
		{"upgrade", "--yes"},
		{"update", "--unpin"},
	}
	world := func(t *testing.T) (string, map[string]string) {
		root := t.TempDir()
		return root, map[string]string{
			"HOME": root, "PATH": root + ":/usr/bin:/bin", "TMUX_TMPDIR": root,
			"TMT_HOME": filepath.Join(root, "native"), "TMT_GO_HOME": filepath.Join(root, "go"),
			"XDG_CONFIG_HOME": filepath.Join(root, "config"), "XDG_DATA_HOME": filepath.Join(root, "data"),
			"XDG_CACHE_HOME": filepath.Join(root, "cache"), "XDG_STATE_HOME": filepath.Join(root, "state"),
			"HTTPS_PROXY": "http://127.0.0.1:1", "HTTP_PROXY": "http://127.0.0.1:1",
		}
	}
	answer := func(root string, status int, stdout, stderr []byte, binary string) string {
		mask := strings.NewReplacer(root, "<world>", "Usage: "+binary+" ", "Usage: <tmt> ", "run "+binary+" ", "run <tmt> ")
		return fmt.Sprintf("%d stdout=%q stderr=%q", status, mask.Replace(string(stdout)), mask.Replace(string(stderr)))
	}
	goAnswers := make([]string, len(rows))
	for i, argv := range rows {
		root, env := world(t)
		for name, value := range env {
			t.Setenv(name, value)
		}
		var stdout, stderr bytes.Buffer
		app := application{hookFlusherExecutable: filepath.Join(root, "unmanaged")}
		status := app.run(t.Context(), argv, &stdout, &stderr)
		goAnswers[i] = answer(root, status, stdout.Bytes(), stderr.Bytes(), flavor.Binary)
	}
	if after := realGuidanceSnapshot(realHome); after != before {
		t.Fatalf("the Go arm changed the real home's guidance targets:\nbefore %s\nafter  %s", before, after)
	}
	oracle := os.Getenv("TMT_GO_PARITY_NATIVE")
	if oracle == "" {
		for i, argv := range rows {
			t.Logf("go: %v -> %s", argv, goAnswers[i])
		}
		return
	}
	for i, argv := range rows {
		root, env := world(t)
		var list []string
		for name, value := range env {
			list = append(list, name+"="+value)
		}
		res, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
			Path: oracle, Args: argv, Dir: root, Env: list, Timeout: 8 * time.Second, MaxOut: 128 << 10,
		})
		if err != nil {
			t.Fatalf("native %v: %v", argv, err)
		}
		if native := answer(root, res.ExitCode, res.Stdout, res.Stderr, "tmt"); native != goAnswers[i] {
			t.Errorf("%v differs\n    go: %s\nnative: %s", argv, goAnswers[i], native)
		}
	}
	if after := realGuidanceSnapshot(realHome); after != before {
		t.Fatalf("the native arm changed the real home's guidance targets:\nbefore %s\nafter  %s", before, after)
	}
}
