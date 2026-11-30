//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// Native answers.rs:87 open_requests takes Option<u64>: no --limit selects
// INBOX_LIMIT, while an explicit 0 or a value above INBOX_MAX_LIMIT is
// refused. Go's parser keeps unset and 0 apart (1..200); both runtimes
// refuse --limit 0 and 201 with the same status and text.
func TestInboxLimitBoundsMatchNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	results := map[string]map[string]string{}
	for _, rt := range runtimes {
		world := t.TempDir()
		root := storagetest.Seed(t, filepath.Join(world, "state"))
		env := clitest.RequireEnvironment(t, []string{"HOME=" + world, "XDG_CONFIG_HOME=" + filepath.Join(world, "config"),
			rt.rootKey + "=" + root.Dir, flavor.EnvHome + "=" + root.Dir, "PATH=" + clitest.ToolPath})
		results[rt.name] = map[string]string{}
		for _, limit := range []string{"0", "201"} {
			cmd := exec.CommandContext(ctx, rt.executable, "inbox", "--identity", "worker", "--limit", limit)
			cmd.Env = env
			out, err := clitest.CombinedOutput(cmd)
			status := 0
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				status = exit.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			text := strings.ReplaceAll(strings.TrimSpace(string(out)), filepath.Base(rt.executable)+" ", "<tmt> ")
			results[rt.name][limit] = "status=" + strconv.Itoa(status) + " " + text
		}
		t.Logf("%s: %v", rt.name, results[rt.name])
	}
	for limit, got := range results["go"] {
		if strings.HasPrefix(got, "status=0") {
			t.Fatalf("Go inbox --limit %s was accepted: %s", limit, got)
		}
		if native, ok := results["native"]; ok && native[limit] != got {
			t.Fatalf("inbox --limit %s\nGo:     %s\nnative: %s", limit, got, native[limit])
		}
	}
}
