package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestUpgradeAliasAndSelectionMatchNativeParser(t *testing.T) {
	for _, alias := range []string{"upgrade", "update"} {
		t.Run(alias, func(t *testing.T) {
			inv, failure := parse([]string{alias, "--channel", "alpha", "--to", "5.0.0-alpha.3", "--json", "--yes"})
			if failure != nil {
				t.Fatal(failure)
			}
			channel, exact, unpin, failure := upgradeIntent(inv)
			if failure != nil || !reflect.DeepEqual(inv.path, []string{"upgrade"}) || !inv.json ||
				!inv.has("yes") || channel != release.NativeAlpha || exact != "5.0.0-alpha.3" || unpin {
				t.Fatalf("parsed upgrade = %+v, %q %q %t (%v)", inv, channel, exact, unpin, failure)
			}
			inv, failure = parse([]string{alias, "--unpin"})
			if failure != nil {
				t.Fatal(failure)
			}
			channel, exact, unpin, failure = upgradeIntent(inv)
			if failure != nil || channel != "" || exact != "" || !unpin {
				t.Fatalf("parsed unpin = %q %q %t (%v)", channel, exact, unpin, failure)
			}
		})
	}
	for _, args := range [][]string{{"run", "--channel", "codex"}, {"resume", "--channel", "Saved"}} {
		inv, failure := parse(args)
		if failure != nil || !inv.has("channel") || !reflect.DeepEqual(inv.operands, args[2:]) {
			t.Fatalf("existing run channel flag changed: %+v (%v)", inv, failure)
		}
	}
}

func TestUpgradeUnmanagedAndInvalidArgumentsMatchMainWithoutReleaseRequests(t *testing.T) {
	oracle := os.Getenv("TMT_GO_PARITY_NATIVE")
	if oracle == "" {
		t.Skip("main Rust executable not configured")
	}
	for _, argv := range [][]string{
		{"upgrade", "--json"},
		{"update", "--channel", "beta", "--json"},
		{"upgrade", "--to", "5.0.0", "--unpin", "--json"},
		{"upgrade", "--channel", "pr01", "--json"},
		{"upgrade", "--channel", "pr2147483648", "--json"},
		{"upgrade", "--channel", "PR2", "--json"},
	} {
		t.Run(argv[0]+"/"+argv[1], func(t *testing.T) {
			root := t.TempDir()
			// Unmanaged and syntactically invalid invocations stop before release
			// discovery. A loopback-only proxy also fences any regression.
			env := []string{
				"HOME=" + root, "PATH=" + root + ":/usr/bin:/bin", "TMUX_TMPDIR=" + root,
				"TMT_HOME=" + filepath.Join(root, "native"), "XDG_CONFIG_HOME=" + filepath.Join(root, "config"),
				"XDG_DATA_HOME=" + filepath.Join(root, "data"), "XDG_CACHE_HOME=" + filepath.Join(root, "cache"),
				"XDG_STATE_HOME=" + filepath.Join(root, "state"),
				"HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1",
			}
			expected, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
				Path: oracle, Args: argv, Dir: root, Env: env, Timeout: 8 * time.Second, MaxOut: 128 << 10,
			})
			if err != nil || expected.ExitCode != 1 || len(expected.Stderr) != 0 {
				t.Fatalf("native upgrade response = %+v (%v)", expected, err)
			}
			var out, diagnostics bytes.Buffer
			app := application{hookFlusherExecutable: filepath.Join(root, "unmanaged")}
			status := app.run(t.Context(), argv, &out, &diagnostics)
			if status != 1 || diagnostics.Len() != 0 {
				t.Fatalf("Go exit %d, stderr %q, stdout %q", status, diagnostics.String(), out.String())
			}
			var got, want map[string]any
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(expected.Stdout, &want); err != nil {
				t.Fatal(err)
			}
			if native, ok := want["error"].(map[string]any); ok {
				if message, ok := native["message"].(string); ok {
					native["message"] = strings.Replace(message, "\nUsage: tmt upgrade ", "\nUsage: "+flavor.Binary+" upgrade ", 1)
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("Go JSON: %s\nmain JSON: %s", out.String(), expected.Stdout)
			}
		})
	}
}

type upgradeCompactionWorker func(context.Context, ports.ProcessSpec) (ports.Bounded, error)

func (worker upgradeCompactionWorker) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	return worker(ctx, spec)
}

func TestUpgradeCompactionUsesExactActivatedExecutableAndAdvisoryReport(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: filepath.Join(dir, "data")}
	active := filepath.Join(dir, "active", flavor.Binary)
	running := filepath.Join(dir, "previous", flavor.Binary)
	for _, tc := range []struct {
		name, output, status, reason string
		stderr                       string
		exit                         int
		err                          error
	}{
		{name: "absent", output: `{"status":"absent"}`, status: "absent"},
		{name: "current", output: `{"status":"current"}`, status: "current"},
		{name: "compacted", output: `{"status":"compacted","bytesBefore":40,"bytesAfter":8}`, status: "compacted"},
		{name: "in use", output: `{"status":"in-use"}`, status: "in-use"},
		{name: "refused", output: `{"status":"refused","reason":"low space"}`, status: "refused", reason: "low space"},
		{name: "worker error", output: `{"error":{"message":"worker detail"}}`, exit: 1, status: "failed", reason: "worker detail"},
		{name: "unrecognized result", output: `{"status":"current","reason":"extra"}`, status: "failed", reason: "the new executable returned an invalid report"},
		{name: "null count", output: `{"status":"compacted","bytesBefore":null,"bytesAfter":8}`, status: "failed", reason: "the new executable returned an invalid report"},
		{name: "diagnostics on stderr", output: `{"status":"absent"}`, stderr: "unexpected", status: "failed", reason: "the new executable returned an invalid report"},
		{name: "time budget", err: context.DeadlineExceeded, status: "failed", reason: "the new executable did not complete"},
		{name: "unexpected exit", exit: 2, status: "failed", reason: "the new executable did not complete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			worker := upgradeCompactionWorker(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if spec.Path != active || !slices.Equal(spec.Args, []string{"__native-compact-database", "--json"}) ||
					spec.Timeout != 60*time.Second || spec.MaxOut != 16<<10 ||
					!slices.Contains(spec.Env, home.EnvHome+"="+root.Dir) {
					t.Fatalf("unexpected worker invocation: %s %q with bounds %v/%d", spec.Path, spec.Args, spec.Timeout, spec.MaxOut)
				}
				return ports.Bounded{ExitCode: tc.exit, Stdout: []byte(tc.output), Stderr: []byte(tc.stderr)}, tc.err
			})
			result := runUpgradeCompaction(t.Context(), worker, root, running, active)
			reason := ""
			if result.Reason != nil {
				reason = *result.Reason
			}
			if result.Status != tc.status || reason != tc.reason {
				t.Fatalf("worker response = %+v with reason %q", result, reason)
			}
			if tc.status == "compacted" && (result.BytesBefore == nil || result.BytesAfter == nil || *result.BytesBefore != 40 || *result.BytesAfter != 8) {
				t.Fatalf("worker counts = %+v", result)
			}
			report := upgradeReport{databaseCompaction: result}
			doc := report.JSON().(map[string]any)
			if report.ExitStatus() != 0 || doc["databaseCompaction"] != result || doc["error"] != nil {
				t.Fatalf("worker outcome was not advisory: %v", doc)
			}
			var human bytes.Buffer
			if err := report.Human(&human); err != nil || strings.Contains(human.String(), "one-time") !=
				(tc.status == "failed" || tc.status == "in-use" || tc.status == "refused") {
				t.Fatalf("human output = %q, %v", human.String(), err)
			}
		})
	}
}

func TestUpgradeCompactionDoesNotUseChangedExecutableUnderTrial(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: filepath.Join(dir, "data"), TrialNative: true}
	running := filepath.Join(dir, "trial", flavor.Binary)
	active := filepath.Join(dir, "new", flavor.Binary)
	worker := upgradeCompactionWorker(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		if spec.Path != running {
			t.Fatalf("trial delegated compaction to %q", spec.Path)
		}
		return ports.Bounded{Stdout: []byte(`{"status":"current"}`)}, nil
	})
	if result := runUpgradeCompaction(t.Context(), worker, root, running, active); result.Status != "failed" {
		t.Fatalf("changed trial result = %+v", result)
	}
	if result := runUpgradeCompaction(t.Context(), worker, root, running, running); result.Status != "current" {
		t.Fatalf("same trial result = %+v", result)
	}
}

func TestUpgradeCompactionRunsGuardedWorkerOnPrivateDatabase(t *testing.T) {
	dir := t.TempDir()
	env := installProviderFixture(t, dir)
	worker := filepath.Join(env["PATH"], flavor.Binary)
	buildPrivateFixture(t, t.Context(), worker, "../../cmd/tmt-go")
	for key, value := range env {
		t.Setenv(key, value)
	}
	t.Setenv("TMUX_TMPDIR", t.TempDir())
	root := storagetest.Seed(t, filepath.Join(dir, "worker-data"))
	runner := upgradeCompactionWorker(clitest.RunSpec)
	result := runUpgradeCompaction(t.Context(), runner, root, worker, worker)
	if result.Status != "compacted" || result.BytesBefore == nil || result.BytesAfter == nil {
		t.Fatalf("worker on private data returned %+v", result)
	}
	result = runUpgradeCompaction(t.Context(), runner, root, worker, worker)
	if result.Status != "current" {
		t.Fatalf("replayed private compaction returned %+v", result)
	}
	if _, err := os.Stat(env["TMT_HOME"]); !os.IsNotExist(err) {
		t.Fatalf("worker touched the caller's other fixture root: %v", err)
	}
}
