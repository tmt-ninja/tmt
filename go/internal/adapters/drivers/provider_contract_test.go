//go:build providercontract

package drivers_test

import (
	"flag"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

var claudePath = flag.String("claude", "", "absolute Claude Code executable")
var codexPath = flag.String("codex", "", "absolute Codex executable")

// Only probe explicitly selected executables, with private settings and no model invocation.
func providerOutput(t *testing.T, path string, limit int, args ...string) string {
	t.Helper()
	if !filepath.IsAbs(path) {
		t.Fatal("supply an absolute provider executable")
	}
	dir := t.TempDir()
	out, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
		Path: path, Args: args, Dir: dir, Timeout: 10 * time.Second, MaxOut: limit,
		Env: []string{"HOME=" + dir, "TMT_HOME=" + dir + "/tmt", "TMT_GO_HOME=" + dir + "/go", "PATH=" + clitest.ToolPath, "XDG_CONFIG_HOME=" + dir + "/config", "CODEX_HOME=" + dir + "/codex", "CLAUDE_CONFIG_DIR=" + dir + "/claude"},
	})
	if err != nil || out.ExitCode != 0 || out.Truncated || !utf8.Valid(out.Stdout) {
		t.Fatalf("provider probe failed: exit=%d truncated=%v err=%v", out.ExitCode, out.Truncated, err)
	}
	return strings.TrimSpace(string(out.Stdout))
}

func TestProviderResumeContract(t *testing.T) {
	c := codex.Driver{Executable: *codexPath}
	for _, tc := range []struct {
		name, path, version, syntax string
		launch                      func(ports.AgentLaunch) (ports.ProcessSpec, error)
	}{
		{"claude", *claudePath, "2.1.283 (Claude Code)", "--resume", claude.Driver{Executable: *claudePath}.LaunchCommand},
		{"codex-shared", *codexPath, "codex-cli 0.157.1", "[SESSION_ID]", c.ChannelLaunchCommand},
		{"codex-embedded", *codexPath, "codex-cli 0.157.1", "[SESSION_ID]", c.LaunchCommand},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if version := providerOutput(t, tc.path, 128<<10, "--version"); version != tc.version {
				t.Fatalf("expected %q, got %q", tc.version, version)
			}
			spec, err := tc.launch(ports.AgentLaunch{HomeDir: t.TempDir(), Resume: session})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(providerOutput(t, spec.Path, 128<<10, append(spec.Args, "--help")...), tc.syntax) {
				t.Fatalf("resume syntax %q missing from help", tc.syntax)
			}
		})
	}
}

func TestProviderChannelContract(t *testing.T) {
	version := providerOutput(t, *claudePath, 256<<10, "--version")
	switch channel.ClaudeBuild(version) {
	case channel.BuildTested:
	case channel.BuildUntested:
		t.Logf("%s accepted but untested", version)
	default:
		t.Fatalf("unsupported channel version %q", version)
	}
	if !strings.Contains(providerOutput(t, *claudePath, 256<<10, "--help"), "--mcp-config") {
		t.Fatal("--mcp-config missing from help")
	}
}
