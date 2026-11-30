package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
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
	if flavor.Trial {
		t.Skip("the trial refuses upgrade before installation discovery")
	}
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

func TestUpgradeRunsRenameCompactionAndIntegrationsInOrder(t *testing.T) {
	if !flavor.NativeCompatible || flavor.Trial {
		t.Skip("replacement flavor only")
	}
	root := home.Root{Dir: t.TempDir()}
	active := filepath.Join(root.Dir, "active")
	calls := 0
	worker := upgradeCompactionWorker(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		calls++
		if spec.Path != active || !slices.Contains(spec.Env, "TMT_HOME="+root.Dir) || len(spec.Args) != 2 || spec.Args[1] != "--json" {
			t.Fatalf("post-upgrade worker spec = %+v", spec)
		}
		switch {
		case calls == 1 && spec.Args[0] == "__native-rename-database" && spec.Timeout == 60*time.Second && spec.MaxOut == 16<<10:
			return ports.Bounded{Stdout: []byte(`{"status":"refused","reason":"two databases"}`)}, nil
		case calls == 2 && spec.Args[0] == "__native-compact-database" && spec.Timeout == 60*time.Second && spec.MaxOut == 16<<10:
			return ports.Bounded{Stdout: []byte(`{"status":"current"}`)}, nil
		case calls == 3 && spec.Args[0] == "__native-refresh-integrations" && spec.Timeout == 30*time.Second && spec.MaxOut == 4<<20:
			return ports.Bounded{Stdout: []byte(`{"integrations":[],"error":null}`)}, nil
		default:
			t.Fatalf("unexpected post-upgrade invocation %d: %q", calls, spec.Args)
			return ports.Bounded{}, nil
		}
	})
	report := upgradeReport{}
	report.observePostUpgradeWorkers(t.Context(), worker, root, "running", active)
	doc := report.JSON().(map[string]any)
	rename := report.databaseRename
	if calls != 3 || rename == nil || rename.Status != "refused" || rename.Reason == nil || *rename.Reason != "two databases" ||
		report.databaseCompaction.Status != "current" || doc["databaseRename"] != rename ||
		report.integrations == nil || report.integrations.Integrations == nil || report.ExitStatus() != 0 {
		t.Fatalf("upgrade report = %+v, %v", report, doc)
	}
}

func TestTrialWorkerDeclinesFormerNameAndAcceptsNativeLink(t *testing.T) {
	if !flavor.Trial {
		t.Skip("trial flavor only")
	}
	world := t.TempDir()
	env := installProviderFixture(t, world)
	for key, value := range env {
		t.Setenv(key, value)
	}
	dir := env[home.EnvHome]
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	former, current := filepath.Join(dir, "tmux-team.db"), filepath.Join(dir, "tmt.db")
	image := []byte("private trial fixture")
	writeRenameFixture(t, former, image)
	run := func() []byte {
		t.Helper()
		return runSetupFixtureCommand(t, world, env, "", 0, "__native-rename-database", "--json")
	}
	got := run()
	if string(got) != "{\"status\":\"refused\",\"reason\":\"run native tmt upgrade first to rename tmux-team.db to tmt.db\"}\n" {
		t.Fatalf("trial rename = %s", got)
	}
	if old, err := os.ReadFile(former); err != nil || !bytes.Equal(old, image) {
		t.Fatalf("trial changed former database: %v", err)
	}
	if _, err := os.Lstat(current); !os.IsNotExist(err) {
		t.Fatalf("trial created a new name: %v", err)
	}
	root := home.Root{Dir: dir, Database: current, TrialNative: true}
	worker := upgradeCompactionWorker(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		t.Fatal("trial delegated database rename to a replacement executable")
		return ports.Bounded{}, nil
	})
	report := runUpgradeRename(t.Context(), worker, root, "activated-replacement")
	if report.Status != "refused" || report.Reason == nil || !strings.Contains(*report.Reason, "run native tmt upgrade") {
		t.Fatalf("trial upgrade rename report = %+v", report)
	}
	if err := os.Rename(former, current); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("tmt.db", former); err != nil {
		t.Fatal(err)
	}
	if got := string(run()); got != "{\"status\":\"current\"}\n" {
		t.Fatalf("trial rejected native link: %s", got)
	}
	if target, err := os.Readlink(former); err != nil || target != "tmt.db" {
		t.Fatalf("trial changed native link = %q, %v", target, err)
	}
}

func TestNativeSchemaExport(t *testing.T) {
	source := strings.Repeat("a", 40)
	args := []string{"__native-schema", "--source-sha", source, "--json"}
	if !flavor.NativeCompatible || flavor.Trial {
		var stdout, stderr bytes.Buffer
		status := (application{}).run(t.Context(), args, &stdout, &stderr)
		code := "USAGE_ERROR"
		if flavor.Trial {
			code = "NATIVE_SCHEMA_EXPORT_FAILED"
		}
		if status != 1 || stderr.Len() != 0 || !strings.Contains(stdout.String(), code) {
			t.Fatalf("restricted exporter exit %d, stdout %q, stderr %q", status, stdout.String(), stderr.String())
		}
		return
	}

	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := installProviderFixture(t, world)
	binary := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, t.Context(), binary, "../../cmd/tmt-go")
	got := runSetupFixtureCommand(t, world, env, binary, 0, args...)
	if bytes.Count(got, []byte("\n")) != 1 || !bytes.HasSuffix(got, []byte("\n")) {
		t.Fatalf("export is not a single JSON line: %q", got)
	}
	var record map[string]json.RawMessage
	if err := json.Unmarshal(got, &record); err != nil {
		t.Fatal(err)
	}
	sources, err := storage.CompiledSchemaSources()
	if err != nil {
		t.Fatal(err)
	}
	var exported []storage.CompiledSchemaSource
	if err := json.Unmarshal(record["source_files"], &exported); err != nil || !slices.Equal(exported, sources) {
		t.Fatalf("compiled source files mismatch: %v", err)
	}
	delete(record, "source_files")
	want := map[string]any{
		"schema_version": float64(1), "product": "cli", "source_sha": source,
		"databases": []any{map[string]any{"domain": "tmt-core-db", "version": float64(storage.SchemaVersion)}},
	}
	envelope := func(record map[string]json.RawMessage) map[string]any {
		t.Helper()
		fields := make(map[string]any, len(record))
		for key, raw := range record {
			var value any
			if err := json.Unmarshal(raw, &value); err != nil {
				t.Fatal(err)
			}
			fields[key] = value
		}
		return fields
	}
	if gotEnvelope := envelope(record); !reflect.DeepEqual(gotEnvelope, want) {
		t.Fatalf("export envelope = %v, want %v", gotEnvelope, want)
	}
	invalidArguments := [][]string{
		{"__native-schema", "--json"},
		{"__native-schema", "--source-sha", strings.ToUpper(source), "--json"},
		{"__native-schema", "--source-sha", source[:39], "--json"},
	}
	var failures [][]byte
	for _, invalid := range invalidArguments {
		bad := runSetupFixtureCommand(t, world, env, binary, 1, invalid...)
		if !bytes.Contains(bad, []byte("USAGE_ERROR")) {
			t.Errorf("%v = %s, want USAGE_ERROR", invalid, bad)
		}
		failures = append(failures, bad)
	}
	// Native's CLI uses the last occurrence of a repeated value option.
	repeated := []string{"__native-schema", "--source-sha", strings.Repeat("b", 40), "--source-sha", source, "--json"}
	if output := runSetupFixtureCommand(t, world, env, binary, 0, repeated...); !bytes.Equal(output, got) {
		t.Fatal("repeated --source-sha did not keep the last value")
	}
	if _, failure := parse(args[:3]); failure == nil || failure.Code != "USAGE_ERROR" {
		t.Fatalf("omitting --json must be refused: %v", failure)
	}
	t.Run("native-wire", func(t *testing.T) {
		native := os.Getenv("TMT_GO_PARITY_NATIVE")
		if native == "" {
			t.Skip("main Rust executable not configured")
		}
		var nativeRecord map[string]json.RawMessage
		body := runSetupFixtureCommand(t, world, env, native, 0, args...)
		if err := json.Unmarshal(body, &nativeRecord); err != nil {
			t.Fatal(err)
		}
		var nativeSources []storage.CompiledSchemaSource
		if err := json.Unmarshal(nativeRecord["source_files"], &nativeSources); err != nil || len(nativeSources) == 0 {
			t.Fatalf("native source file shape: %v", err)
		}
		delete(nativeRecord, "source_files")
		if nativeEnvelope := envelope(nativeRecord); !reflect.DeepEqual(nativeEnvelope, want) {
			t.Fatalf("native export envelope = %v, want %v", nativeEnvelope, want)
		}
		for i, invalid := range invalidArguments {
			nativeFailure := runSetupFixtureCommand(t, world, env, native, 1, invalid...)
			if !bytes.Equal(nativeFailure, failures[i]) {
				t.Errorf("%v: Go %s, native %s", invalid, failures[i], nativeFailure)
			}
		}
		if repeatedBody := runSetupFixtureCommand(t, world, env, native, 0, repeated...); !bytes.Equal(repeatedBody, body) {
			t.Fatal("native repeated --source-sha did not keep the last value")
		}
	})
	for _, name := range []string{"state", "xdg", "xdg-data", "xdg-cache", "xdg-state"} {
		if _, err := os.Lstat(filepath.Join(world, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("export touched %s: %v", name, err)
		}
	}
}
