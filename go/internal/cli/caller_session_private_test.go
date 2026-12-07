package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestCallerSessionRefusalCacheIsSharedWithNative pins native
// caller_session_command.rs observe and runtime/caller_refusals.rs across
// runtimes on one root. In a bound private tmux pane, a Claude caller
// marker whose CLAUDE_PID is the pane shell (no Claude runs) makes the
// writer's worker refuse and cache that layer; the reader, on the same root
// with TMT_CALLER_SESSION_DEBUG=1, must hit the cached hint with the same
// layer and leave the file's bytes unchanged. Every writer/reader pair of
// Go and native runs, so a Go-written file is read by native and the reverse.
func TestCallerSessionRefusalCacheIsSharedWithNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmuxPath, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	executables := map[string]string{"go": launcher}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		executables["native"] = native
	}
	results := map[string]string{}
	for writer := range executables {
		for reader := range executables {
			name := writer + "->" + reader
			results[name] = callerSessionCacheOutcome(t, ctx, bin, executables[writer], executables[reader])
			t.Logf("%s: %s", name, results[name])
		}
	}
	got := results["go->go"]
	if !strings.HasPrefix(got, "target=binding layer=") || !strings.Contains(got, " reader=hit unchanged=true") {
		t.Fatalf("Go writer and reader = %q", got)
	}
	for name, outcome := range results {
		if outcome != got {
			t.Fatalf("%s = %q, go->go = %q", name, outcome, got)
		}
	}
}

func callerSessionCacheOutcome(t *testing.T, ctx context.Context, bin, writer, reader string) string {
	t.Helper()
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	env := append(tmuxtest.GuardEnv(), "HOME="+world, flavor.EnvHome+"="+root.Dir, "PATH="+bin+":"+clitest.ToolPath)
	if flavor.NativeCompatible {
		// Native reads the same root; an isolated Go build refuses a root
		// that overlaps native's.
		env = append(env, "TMT_HOME="+root.Dir)
	}
	panePath, err := providerblock.Guard(bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	steps := filepath.Join(world, "step")
	const session = "50fec1a2-581c-4adc-924d-15c31cef4da4"
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "cs", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$3"; export PATH
"$1" name Worker > "$2.name" 2>&1 || { printf 'name\n' > "$2.out"; exit; }
CLAUDE_CODE_SESSION_ID="$5" CLAUDE_PID="$$" "$1" config show > /dev/null 2> "$2.w.err"
cp "$6" "$2.cache.before" 2> /dev/null
CLAUDE_CODE_SESSION_ID="$5" CLAUDE_PID="$$" TMT_CALLER_SESSION_DEBUG=1 "$4" config show > /dev/null 2> "$2.r.err"
printf 'done\n' > "$2.out"
IFS= read -r keep
`, "fixture", writer, steps, panePath, reader, session, filepath.Join(root.Dir, "caller-session-refusals.json")},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		if data, err := os.ReadFile(steps + ".out"); err == nil {
			if strings.TrimSpace(string(data)) != "done" {
				out, _ := os.ReadFile(steps + ".name")
				t.Fatalf("%s name Worker failed: %s", filepath.Base(writer), out)
			}
			break
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			t.Fatalf("%s -> %s: pane never finished: %q", filepath.Base(writer), filepath.Base(reader),
				server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
		time.Sleep(25 * time.Millisecond)
	}
	before, err := os.ReadFile(steps + ".cache.before")
	if err != nil {
		writerErr, _ := os.ReadFile(steps + ".w.err")
		return fmt.Sprintf("no cache written; writer stderr %q", writerErr)
	}
	var doc struct {
		Version int `json:"version"`
		Entries []struct {
			Key struct {
				Harness string                     `json:"harness"`
				Target  map[string]json.RawMessage `json:"target"`
			} `json:"key"`
			Layer string `json:"layer"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(before, &doc); err != nil || len(doc.Entries) != 1 {
		return fmt.Sprintf("cache %s (%v)", before, err)
	}
	entry := doc.Entries[0]
	kinds := make([]string, 0, len(entry.Key.Target))
	for kind := range entry.Key.Target {
		kinds = append(kinds, kind)
	}
	readerErr, _ := os.ReadFile(steps + ".r.err")
	hit := "miss"
	if strings.Contains(string(readerErr), "caller session not recorded: "+entry.Layer) {
		hit = "hit"
	}
	after, _ := os.ReadFile(filepath.Join(root.Dir, "caller-session-refusals.json"))
	return fmt.Sprintf("target=%s layer=%s harness=%s version=%d reader=%s unchanged=%v",
		strings.Join(kinds, ","), entry.Layer, entry.Key.Harness, doc.Version, hit, string(after) == string(before))
}
