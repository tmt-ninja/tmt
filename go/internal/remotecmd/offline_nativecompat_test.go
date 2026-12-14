//go:build nativecompat && remoteparity

package remotecmd

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestRemoteOfflineMatchesNative(t *testing.T) {
	for _, arm := range []struct{ name, executable string }{
		{"native", os.Getenv("TMT_GO_PARITY_REMOTE_NATIVE")},
		{"go", os.Getenv("TMT_GO_PARITY_REMOTE_GO")},
	} {
		t.Run(arm.name, func(t *testing.T) {
			if !filepath.IsAbs(arm.executable) {
				t.Fatal("Remote parity requires an absolute verified executable path")
			}
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			run := func(args ...string) string {
				t.Helper()
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, arm.executable, args...)
				cmd.Dir = root
				cmd.Env = []string{"HOME=" + root, "TMT_HOME=" + filepath.Join(root, "native"),
					"TMT_GO_HOME=" + filepath.Join(root, "go"), "TMT_EXECUTABLE=relative", "NO_COLOR=1", "LC_ALL=C"}
				var out, stderr bytes.Buffer
				cmd.Stdout, cmd.Stderr = &out, &stderr
				if err := clitest.Run(cmd); err != nil || stderr.Len() != 0 {
					t.Fatalf("%q = %v, stderr %q", args, err, stderr.String())
				}
				return out.String()
			}
			for _, flag := range []string{"--version", "-V"} {
				if got := run(flag); got != "remote "+Version+"\n" {
					t.Fatalf("%s = %q", flag, got)
				}
			}
			rootHelp := run("--help")
			for _, alias := range []string{"-h", "help"} {
				if got := run(alias); got != rootHelp {
					t.Fatalf("%q differs from --help", alias)
				}
			}
			for _, text := range []string{"Usage: tmt remote", "Optional local remote door (pilot)", "Core never listens.", "Examples:"} {
				if !strings.Contains(rootHelp, text) {
					t.Fatalf("help missing %q: %s", text, rootHelp)
				}
			}
			if got := run("help", "status"); got != run("status", "--help") {
				t.Fatalf("status's help route changed: %q", got)
			}
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
				t.Fatalf("offline commands changed the private root: %v, %v", entries, err)
			}
		})
	}
}

// Transitional cross-executable evidence for R7. Each arm uses a new
// private root and the opposite CLI for discovery, opening, pairing,
// diagnostics, members, foreground restart admission and stop.
func TestRemoteServeInterop(t *testing.T) {
	native, candidate := os.Getenv("TMT_GO_PARITY_REMOTE_NATIVE"), os.Getenv("TMT_GO_PARITY_REMOTE_GO")
	if !filepath.IsAbs(native) || !filepath.IsAbs(candidate) || native == candidate {
		t.Fatal("distinct Remote executables required")
	}
	for _, arm := range []struct{ name, server, client string }{{"go", candidate, native}, {"native", native, candidate}} {
		t.Run(arm.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			verifyLifecycle(t, ctx, arm.server, arm.client)
		})
	}
}
