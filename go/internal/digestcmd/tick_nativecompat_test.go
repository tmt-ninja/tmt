//go:build nativecompat

package digestcmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
)

func TestManagedDigestTickLockAndStatus(t *testing.T) {
	executable := digestExecutable(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, "digest.toml")
	const invalid = "flushCount = 0\n"
	if err := os.WriteFile(config, []byte(invalid), 0600); err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(root, "core")
	if err := os.WriteFile(fixture, []byte(managedTickExecutableCore(root)), 0700); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + root, "TMT_HOME=" + filepath.Join(root, "native"), "TMT_GO_HOME=" + filepath.Join(root, "go"),
		"TMT_EXECUTABLE=" + fixture, "TMT_DIGEST_PRICING_URL=off", "NO_COLOR=1", "LC_ALL=C"}
	run := func() executableResult {
		until := strconv.FormatInt(time.Now().Add(time.Minute).UnixMilli(), 10)
		return runDigestExecutable(t, root, env, executable, "tick", "--component-lease", "fixture-clock", "--component-until-ms", until)
	}
	held, err := digest.AcquireComponentTick(root)
	if err != nil || held == nil {
		t.Fatalf("fixture lock: %v", err)
	}
	got := run()
	held.Close()
	if got != (executableResult{}) {
		t.Fatalf("locked tick = %+v", got)
	}
	trace := filepath.Join(root, "calls")
	if body, err := os.ReadFile(trace); err != nil || string(body) != "api\napi\napi\n" {
		t.Fatalf("locked tick calls = %q, %v", body, err)
	}
	if stamp := digest.ReadComponentTick(root); stamp != nil {
		t.Fatalf("locked tick published liveness = %v", stamp)
	}
	from := uint64(time.Now().UnixMilli())
	failed := run()
	if failed.code != 1 || failed.stdout != "" || !strings.Contains(failed.stderr, "flushCount") {
		t.Fatalf("bad settings = %+v", failed)
	}
	released, err := digest.AcquireComponentTick(root)
	if err != nil || released == nil {
		t.Fatalf("failed tick kept the lock: %v", err)
	}
	released.Close()
	last := digest.ReadComponentTick(root)
	if last == nil || *last < from || *last > uint64(time.Now().UnixMilli()) {
		t.Fatalf("failed tick did not record private liveness: %v", last)
	}
	if body, err := os.ReadFile(config); err != nil || string(body) != invalid {
		t.Fatalf("tick changed settings: %q, %v", body, err)
	}
	const settings = "default = \"30m\"\nflushCount = 5\n"
	if err := os.WriteFile(config, []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UnixMilli()
	status := runDigestExecutable(t, root, env, executable, "status", "--json")
	if status.code != 0 || status.stderr != "" {
		t.Fatalf("status = %+v", status)
	}
	var document map[string]any
	if err := json.Unmarshal([]byte(status.stdout), &document); err != nil {
		t.Fatal(err)
	}
	now, ok := document["observedAtMs"].(float64)
	if !ok || int64(now) < start || int64(now) > time.Now().UnixMilli() {
		t.Fatalf("status clock = %v", document["observedAtMs"])
	}
	tick, ok := document["tick"].(map[string]any)
	if !ok || !reflect.DeepEqual(tick, map[string]any{"lastAtMs": float64(*last)}) {
		t.Fatalf("status liveness = %v", document["tick"])
	}
	delete(document, "observedAtMs")
	delete(tick, "lastAtMs")
	assertUsageJSON(t, document, digestFixture(t, "status"))
}

func managedTickExecutableCore(root string) string {
	return "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$HOME/calls\"\ncase \"$*\" in\n" +
		"  'identity ls --json') printf '%s\\n' '{\"identities\":[{\"id\":\"10000000-0000-4000-8000-000000000001\",\"name\":\"worker\"}]}' ;;\n" +
		"  'config show --json') printf '%s\\n' '{\"paths\":{\"global\":" + strconv.Quote(filepath.Join(root, "config.json")) + "}}' ;;\n" +
		"  api) read -r request || :; case \"$request\" in\n" +
		"    *'\"operation\":\"capabilities\"'*) printf '%s\\n' '{\"version\":1}' ;;\n" +
		"    *'\"operation\":\"tick.status\"'*) printf '%s\\n' '{\"schemaVersion\":1,\"state\":\"running\",\"holder\":{\"token\":\"fixture-clock\",\"pid\":" + strconv.Itoa(os.Getpid()) + "}}' ;;\n" +
		"    *'\"operation\":\"storage.root\"'*) printf '%s\\n' '{\"dataRoot\":" + strconv.Quote(root) + "}' ;;\n" +
		"    *'\"operation\":\"digest.stats.show\"'*) printf '%s\\n' '{\"stats\":[{\"identityId\":\"10000000-0000-4000-8000-000000000001\",\"heldCount\":0,\"oldestHeldAgeMs\":null,\"deliveredDigests\":2,\"observedAtMs\":123}]}' ;;\n" +
		"    *) exit 9;; esac;;\n  *) exit 9;;\nesac\n"
}
