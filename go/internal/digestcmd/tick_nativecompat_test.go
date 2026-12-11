//go:build nativecompat && digestparity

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

func TestManagedDigestTickLockAndStatusMatchNative(t *testing.T) {
	var native map[string]any
	for arm, executable := range []string{os.Getenv("TMT_GO_PARITY_DIGEST_NATIVE"), os.Getenv("TMT_GO_PARITY_DIGEST_GO")} {
		if !filepath.IsAbs(executable) {
			t.Fatal("Digest parity requires both verified absolute executable paths")
		}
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
			t.Fatalf("arm %d: locked tick = %+v", arm, got)
		}
		trace := filepath.Join(root, "calls")
		if body, err := os.ReadFile(trace); err != nil || string(body) != "api\napi\napi\n" {
			t.Fatalf("arm %d: locked tick calls = %q, %v", arm, body, err)
		}
		if stamp := digest.ReadComponentTick(root); stamp != nil {
			t.Fatalf("arm %d: locked tick published liveness = %v", arm, stamp)
		}
		from := uint64(time.Now().UnixMilli())
		failed := run()
		if failed.code != 1 || failed.stdout != "" || !strings.Contains(failed.stderr, "flushCount") {
			t.Fatalf("arm %d: bad settings = %+v", arm, failed)
		}
		released, err := digest.AcquireComponentTick(root)
		if err != nil || released == nil {
			t.Fatalf("arm %d: failed tick kept the lock: %v", arm, err)
		}
		released.Close()
		last := digest.ReadComponentTick(root)
		if last == nil || *last < from || *last > uint64(time.Now().UnixMilli()) {
			t.Fatalf("arm %d: failed tick did not record private liveness: %v", arm, last)
		}
		if body, err := os.ReadFile(config); err != nil || string(body) != invalid {
			t.Fatalf("arm %d: tick changed settings: %q, %v", arm, body, err)
		}
		const settings = "default = \"30m\"\nflushCount = 5\n"
		if err := os.WriteFile(config, []byte(settings), 0600); err != nil {
			t.Fatal(err)
		}
		start := time.Now().UnixMilli()
		status := runDigestExecutable(t, root, env, executable, "status", "--json")
		if status.code != 0 || status.stderr != "" {
			t.Fatalf("arm %d: status = %+v", arm, status)
		}
		var document map[string]any
		if err := json.Unmarshal([]byte(status.stdout), &document); err != nil {
			t.Fatal(err)
		}
		now, ok := document["observedAtMs"].(float64)
		if !ok || int64(now) < start || int64(now) > time.Now().UnixMilli() {
			t.Fatalf("arm %d: status clock = %v", arm, document["observedAtMs"])
		}
		tick, ok := document["tick"].(map[string]any)
		if !ok || !reflect.DeepEqual(tick, map[string]any{"lastAtMs": float64(*last)}) {
			t.Fatalf("arm %d: status liveness = %v", arm, document["tick"])
		}
		delete(document, "observedAtMs")
		delete(tick, "lastAtMs")
		if arm == 0 {
			native = document
		} else {
			assertUsageJSON(t, document, mustFixtureJSON(t, native))
		}
	}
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
