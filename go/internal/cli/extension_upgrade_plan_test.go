package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func writeExtensionPlanRelease(t *testing.T, prefix, product, binary, pin string, executable []byte) string {
	t.Helper()
	const id = "7a2e0ba4-2e52-4954-90bc-ae72267d64e5"
	const version = "1.2.3-alpha.4"
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	namespace := filepath.Join(prefix, "lib", binary)
	active := filepath.Join(namespace, "releases", id)
	bin := filepath.Join(prefix, "bin")
	for _, directory := range []string{active, bin} {
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
	}
	hashes := map[string]string{}
	for _, name := range []string{binary, "LICENSE", "NATIVE-INSTALL.md", "THIRD-PARTY-NOTICES.txt"} {
		body, mode := []byte("private upgrade-plan fixture"), os.FileMode(0600)
		if name == binary {
			body, mode = executable, 0700
		}
		if err := os.WriteFile(filepath.Join(active, name), body, mode); err != nil {
			t.Fatal(err)
		}
		hashes[name] = fmt.Sprintf("%x", sha256.Sum256(body))
	}
	var pinnedVersion *string
	if pin != "" {
		pinnedVersion = &pin
	}
	receipt, err := json.Marshal(map[string]any{
		"schema_version": 1, "release_id": id, "prefix": prefix, "version": version,
		"channel": "alpha", "pinned_version": pinnedVersion, "target": target,
		"archive": "tmt-" + product + "-" + target + ".tar.gz", "archive_sha256": strings.Repeat("0", 64),
		"source": "local-archive", "file_sha256": hashes,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(active, "receipt.json"), receipt, 0600); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(bin, binary)
	for path, value := range map[string]string{
		filepath.Join(namespace, "current"): filepath.Join("releases", id),
		launcher:                            filepath.Join("..", "lib", binary, "current", binary),
	} {
		if err := os.Symlink(value, path); err != nil {
			t.Fatal(err)
		}
	}
	return launcher
}

func buildExtensionPlanCore(t *testing.T) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), flavor.Binary)
	buildPrivateFixture(t, t.Context(), path, "../../cmd/tmt-go")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestExtensionUpgradePlanUsesVerifiedPrefixAndBoundedDiscovery(t *testing.T) {
	if !flavor.NativeCompatible {
		t.Skip("shared installation workers require the merged nativecompat build")
	}
	if flavor.Trial {
		t.Skip("trial refuses the worker before reading its inputs")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	prefix := filepath.Join(world, "managed")
	payload := []byte("fixture executable. Planning must never run this.")
	core := writeExtensionPlanRelease(t, prefix, "cli", flavor.Binary, "", buildExtensionPlanCore(t))
	for _, product := range []string{"ops", "remote", "colab", "digest"} {
		pin := ""
		if product == "digest" {
			pin = "1.2.3-alpha.4"
		}
		writeExtensionPlanRelease(t, prefix, product, "tmt-"+product, pin, payload)
	}
	env := installProviderFixture(t, world)
	for key, value := range env {
		t.Setenv(key, value)
	}
	var lock sync.Mutex
	calls := make(map[string]int)
	app := application{hookFlusherExecutable: core, extensionLatest: func(_ context.Context, product string, channel release.NativeChannel) (string, error) {
		lock.Lock()
		defer lock.Unlock()
		if channel != release.NativeAlpha {
			t.Errorf("discovery %s/%s, want alpha", product, channel)
		}
		calls[product]++
		switch product {
		case "ops":
			return "1.2.3-alpha.11", nil
		case "remote":
			return "1.2.3-alpha.3", nil
		default:
			return "", errors.New("fixture discovery failed")
		}
	}}
	run := func(application application, want int, args ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if status := application.run(t.Context(), args, &stdout, &stderr); status != want || stderr.Len() != 0 {
			t.Fatalf("%v = %d, stdout %q, stderr %q", args, status, &stdout, &stderr)
		}
		return stdout.String()
	}
	before := snapshotInstallFixture(t, world)
	args := []string{"__native-upgrade-extensions", "--plan"}
	got := run(app, 0, args...)
	want := `{"products":[{"product":"remote","status":"unchanged","version":"1.2.3-alpha.4"},{"product":"colab","status":"failed","error":{"code":"EXTENSION_UPGRADE_FAILED","message":"fixture discovery failed Inspect with: tmt extension ls"}},{"product":"digest","status":"skippedPinned","version":"1.2.3-alpha.4","hint":"tmt extension upgrade digest --unpin","message":"digest 1.2.3-alpha.4 is pinned; nothing changed. Clear the pin with: tmt extension upgrade digest --unpin"}],"pending":[{"product":"ops","version":"1.2.3-alpha.4","selected":"1.2.3-alpha.11"}]}` + "\n"
	if got != want {
		t.Fatalf("plan = %s, want %s", got, want)
	}
	if !reflect.DeepEqual(calls, map[string]int{"ops": 1, "remote": 1, "colab": 1}) {
		t.Fatalf("discovery calls = %v", calls)
	}
	args = append(args, "--json")
	app.hookFlusherExecutable = filepath.Join(world, "outside")
	if got := run(app, 1, args...); !strings.Contains(got, "EXTENSION_INSTALLATION_INVALID") {
		t.Fatalf("unmanaged executable = %s", got)
	}
	active, err := filepath.EvalSymlinks(core)
	if err != nil {
		t.Fatal(err)
	}
	current := filepath.Join(prefix, "lib", flavor.Binary, "current")
	pointer, err := os.Readlink(current)
	if err != nil {
		t.Fatal(err)
	}
	setCurrent := func(target string) {
		t.Helper()
		if err := os.Remove(current); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, current); err != nil {
			t.Fatal(err)
		}
	}
	app.hookFlusherExecutable = active
	setCurrent("releases/713207d0-96ac-4d7c-bc8e-71d5412a066c")
	if got := run(app, 1, args...); !strings.Contains(got, "not the active managed release") {
		t.Fatalf("superseded executable = %s", got)
	}
	setCurrent(pointer)
	app.hookFlusherExecutable = core
	planInput := func(body string) string {
		t.Helper()
		input := filepath.Join(t.TempDir(), "prior-plan")
		if err := os.WriteFile(input, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		file, err := os.Open(input)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		app.stdin = file
		return run(app, 0, args...)
	}
	frozen := planInput(`{"products":[{"product":"remote","status":"unchanged","version":"1.2.3-alpha.4"}],"pending":[{"product":"ops","version":"1.0.0","selected":"1.2.3-alpha.9"}]}`)
	wantFrozen := strings.Replace(want, "fixture discovery failed Inspect", "Installation changed after approval. Inspect", 1)
	wantFrozen = strings.Replace(wantFrozen, "1.2.3-alpha.11", "1.2.3-alpha.9", 1)
	if frozen != wantFrozen || !reflect.DeepEqual(calls, map[string]int{"ops": 1, "remote": 1, "colab": 1}) {
		t.Fatalf("frozen plan = %s, discovery = %v, want %s", frozen, calls, wantFrozen)
	}
	if fallback := planInput(`{"products":[],"pending":[{"product":"ops"}]}`); fallback != got ||
		!reflect.DeepEqual(calls, map[string]int{"ops": 2, "remote": 2, "colab": 2}) {
		t.Fatalf("malformed-plan fallback = %s, discovery = %v, want %s", fallback, calls, got)
	}
	if !reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
		t.Fatal("read-only plan changed the install, provider or Core state")
	}
}

func TestExtensionUpgradePlanMatchesNativeWithoutDiscovery(t *testing.T) {
	if !flavor.NativeCompatible || flavor.Trial {
		t.Skip("native replacement only")
	}
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		t.Skip("main Rust executable not configured")
	}
	nativeBytes, err := os.ReadFile(native)
	if err != nil {
		t.Fatal(err)
	}
	prepare := func(t *testing.T, executable []byte) (string, string, map[string]string) {
		t.Helper()
		world, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		prefix := filepath.Join(world, "managed")
		env := installProviderFixture(t, world)
		env["HTTPS_PROXY"], env["HTTP_PROXY"], env["ALL_PROXY"] = "http://127.0.0.1:1", "http://127.0.0.1:1", "http://127.0.0.1:1"
		return world, writeExtensionPlanRelease(t, prefix, "cli", flavor.Binary, "", executable), env
	}
	makeInventory := func(t *testing.T, launcher string) {
		t.Helper()
		prefix := filepath.Dir(filepath.Dir(launcher))
		for _, product := range []string{"ops", "remote", "colab"} {
			path := writeExtensionPlanRelease(t, prefix, product, "tmt-"+product, "1.2.3-alpha.4", []byte("private fixture"))
			switch product {
			case "remote":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			case "colab":
				current := filepath.Join(prefix, "lib", "tmt-colab", "current")
				if err := os.Remove(current); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("foreign", current); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	nativeWorld, nativeCore, nativeEnv := prepare(t, nativeBytes)
	goWorld, goCore, goEnv := prepare(t, buildExtensionPlanCore(t))
	for _, inventory := range []bool{false, true} {
		if inventory {
			makeInventory(t, nativeCore)
			makeInventory(t, goCore)
		}
		beforeNative := snapshotInstallFixture(t, nativeWorld)
		beforeGo := snapshotInstallFixture(t, goWorld)
		args := []string{"__native-upgrade-extensions", "--plan", "--json"}
		want := runSetupFixtureCommand(t, nativeWorld, nativeEnv, nativeCore, 0, args...)
		got := runSetupFixtureCommand(t, goWorld, goEnv, goCore, 0, args...)
		if !bytes.Equal(want, got) {
			t.Fatalf("Go %s\nRust %s", got, want)
		}
		if !reflect.DeepEqual(beforeGo, snapshotInstallFixture(t, goWorld)) ||
			!reflect.DeepEqual(beforeNative, snapshotInstallFixture(t, nativeWorld)) {
			t.Fatal("plan changed private state")
		}
	}

	run := func(world, core string, env map[string]string, input, mode string, status int, extra ...string) ports.Bounded {
		t.Helper()
		environment := tmuxtest.GuardEnv()
		for key, value := range env {
			environment = append(environment, key+"="+value)
		}
		before := snapshotInstallFixture(t, world)
		result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
			Path: core, Dir: world, Env: environment, Args: append([]string{"__native-upgrade-extensions", mode, "--json"}, extra...),
			Stdin: []byte(input), Timeout: 8 * time.Second, MaxOut: 64 << 10,
		})
		if err != nil || result.ExitCode != status || result.Truncated || len(extra) == 0 && len(result.Stderr) != 0 {
			t.Fatalf("private frozen plan: %s %s (%v, status %d)", result.Stdout, result.Stderr, err, result.ExitCode)
		}
		if !reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
			t.Fatal("frozen plan changed the private world")
		}
		return result
	}
	t.Run("frozen-drift", func(t *testing.T) {
		goPrefix := filepath.Dir(filepath.Dir(goCore))
		nativePrefix := filepath.Dir(filepath.Dir(nativeCore))
		writeExtensionPlanRelease(t, goPrefix, "digest", "tmt-digest", "", []byte("private fixture"))
		writeExtensionPlanRelease(t, nativePrefix, "digest", "tmt-digest", "", []byte("private fixture"))

		for _, input := range []string{
			emptyExtensionPlan,
			`{"products":[],"pending":[{"product":"digest","version":"1.0.0","selected":"1.2.3-alpha.4+01"}]}`,
			`{"products":[],"pending":[{"product":"digest","version":"1.0.0","selected":"v1.2.3-alpha.4"}]}`,
			`{"products":[{"product":"digest","status":"unchanged","version":"1.2.3-alpha.4"}],"pending":[]}`,
		} {
			want := run(nativeWorld, nativeCore, nativeEnv, input, "--plan", 0).Stdout
			got := run(goWorld, goCore, goEnv, input, "--plan", 0).Stdout
			if !bytes.Equal(want, got) {
				t.Fatalf("prior input %s: Go %s\nRust %s", input, got, want)
			}
		}
	})
	t.Run("apply-refusal", func(t *testing.T) {
		for _, tc := range []struct {
			input  string
			status int
		}{
			{emptyExtensionPlan, 0},
			{"", 1},
			{`{"products":[{"product":"ops","status":"unchanged","version":"1.2.3-alpha.4"}],"pending":[]}`, 1},
			{`{"products":[],"pending":[{"product":"digest","version":"1.2.3-alpha.3","selected":"1.2.3-alpha.9"},{"product":"ops","version":"1.2.3-alpha.4","selected":"1.2.3-alpha.9"}]}`, 1},
		} {
			want := run(nativeWorld, nativeCore, nativeEnv, tc.input, "--yes", tc.status).Stdout
			got := run(goWorld, goCore, goEnv, tc.input, "--yes", tc.status).Stdout
			if !bytes.Equal(want, got) {
				t.Fatalf("apply input %q: Go %s\nRust %s", tc.input, got, want)
			}
		}
	})
	t.Run("progress", func(t *testing.T) {
		for _, tc := range []struct {
			input, mode, stderr string
			status              int
		}{
			{emptyExtensionPlan, "--plan", "{\"upgradeProgress\":1}\n", 0},
			{emptyExtensionPlan, "--yes", "", 0},
			{"", "--yes", "", 1},
			{`{"products":[],"pending":[{"product":"digest","version":"1.2.3-alpha.3","selected":"1.2.3-alpha.9"},{"product":"ops","version":"1.2.3-alpha.4","selected":"1.2.3-alpha.9"}]}`,
				"--yes", "{\"version\":1,\"product\":\"digest\",\"event\":{\"kind\":\"failed\"}}\n{\"version\":1,\"product\":\"ops\",\"event\":{\"kind\":\"failed\"}}\n", 1},
		} {
			native := run(nativeWorld, nativeCore, nativeEnv, tc.input, tc.mode, tc.status, "--progress")
			goResult := run(goWorld, goCore, goEnv, tc.input, tc.mode, tc.status, "--progress")
			plain := run(goWorld, goCore, goEnv, tc.input, tc.mode, tc.status)
			if string(native.Stderr) != tc.stderr || !bytes.Equal(native.Stderr, goResult.Stderr) ||
				!bytes.Equal(native.Stdout, goResult.Stdout) || !bytes.Equal(plain.Stdout, goResult.Stdout) {
				t.Fatalf("%s progress: native %s %q, Go %s %q, Go plain %s", tc.mode, native.Stdout, native.Stderr,
					goResult.Stdout, goResult.Stderr, plain.Stdout)
			}
		}
	})
	t.Run("complete", func(t *testing.T) {
		empty := completePlanFixture(emptyExtensionPlan, "", "")
		declined := completePlanFixture(emptyExtensionPlan, "", strings.Replace(completePlanClaude, `"selected":true`, `"selected":false`, 1))
		remaining := completePlanFixture(completePlanInstalled, completePlanMissingOps, "")
		for _, tc := range []struct {
			mode, input, stderr string
			status              int
		}{
			{"--plan", empty, completeExtensionUpgradeCapability, 0},
			{"--yes", empty, "", 0},
			{"--yes", declined, "", 0},
			{"--yes", remaining, "", 1},
			{"--yes", empty + strings.Repeat(" ", extensionUpgradePlanLimit-len(empty)), "", 0},
			{"--yes", empty + strings.Repeat(" ", extensionUpgradePlanLimit+1-len(empty)), "", 1},
			{"--yes", emptyExtensionPlan, "", 1},
		} {
			native := run(nativeWorld, nativeCore, nativeEnv, tc.input, tc.mode, tc.status, "--complete")
			goResult := run(goWorld, goCore, goEnv, tc.input, tc.mode, tc.status, "--complete")
			normalize := func(body []byte, launcher string) string {
				return strings.ReplaceAll(string(body), filepath.Dir(filepath.Dir(launcher)), "/fixture")
			}
			if string(native.Stderr) != tc.stderr || !bytes.Equal(native.Stderr, goResult.Stderr) ||
				normalize(native.Stdout, nativeCore) != normalize(goResult.Stdout, goCore) {
				t.Fatalf("complete %s: native %s %q, Go %s %q", tc.mode, native.Stdout, native.Stderr, goResult.Stdout, goResult.Stderr)
			}
			if tc.mode == "--plan" {
				progress := run(goWorld, goCore, goEnv, tc.input, tc.mode, tc.status, "--complete", "--progress")
				if !bytes.Equal(goResult.Stderr, progress.Stderr) || !bytes.Equal(goResult.Stdout, progress.Stdout) {
					t.Fatal("progress changed the v2 planning handshake")
				}
			}
		}
	})
}

const emptyExtensionPlan = `{"products":[],"pending":[]}`

func TestDecodeFrozenExtensionTargetsMatchesProtocolShape(t *testing.T) {
	const empty = emptyExtensionPlan
	ok := map[string]frozenExtensionTargets{
		empty: {},
		empty + strings.Repeat(" ", extensionUpgradePlanLimit-len(empty)): {},
		`{"products":[{"product":"ops","status":"notChecked","version":"v","reason":"cliPinned"},{"product":"digest","status":"failed","error":{"code":"x","message":"m","extra":true}}],"pending":[]}`: {},
		`{"products":[{"product":"ops","status":"unchanged","version":"1.2.3+ci","details":null}],"pending":[{"product":"remote","version":"1.2.3","selected":"1.2.4"}]}`:                               {"ops": "1.2.3+ci", "remote": "1.2.4"},
		`{"products":null,"products":[],"pending":[]}`: {},
	}
	for body, want := range ok {
		if got := decodeFrozenExtensionTargets([]byte(body)); !reflect.DeepEqual(got, want) {
			t.Errorf("decode %.256q = %v, want %v", body, got, want)
		}
	}
	for _, body := range []string{
		"", "{}",
		empty + strings.Repeat(" ", extensionUpgradePlanLimit+1-len(empty)),
		empty + "{}",
		`{"products":[],"pending":null}`,
		`{"products":[],"pending":[],"extra":0}`,
		`{"products":[{"product":"ops","status":"changed","version":"1.2.3"}],"pending":[]}`,
		`{"products":[{"product":"ops","status":"unchanged","version":"1.2.3","hint":null}],"pending":[]}`,
		`{"products":[{"product":"ops","status":"notChecked","version":"1.2.3"}],"pending":[]}`,
		`{"products":[{"product":"ops","status":"unchanged","version":"1.2.3","reason":"cliPinned"}],"pending":[]}`,
		`{"products":[{"product":"ops","status":"failed","error":{"code":1,"message":"m"}}],"pending":[]}`,
		`{"products":[{"product":"ops","status":"unchanged","version":"1.2.3","extra":false}],"pending":[]}`,
		`{"products":[{"product":"ops","status":"unchanged","version":"1.2.3"}],"pending":[{"product":"ops","version":"1.2.3","selected":"1.2.4"}]}`,
		`{"products":[],"pending":[{"product":"cli","version":"1.2.3","selected":"1.2.4"}]}`,
		`{"products":[],"pending":[{"product":"ops","version":"1.2.3","selected":"1.2.4?"}]}`,
		`{"products":[],"pending":[{"product":"ops","version":"1.2.3","selected":"` + strings.Repeat("1", 129) + `"}]}`,
		`{"products":[],"pending":[{"product":"ops","version":"1.2.3","selected":"1.2.4","extra":false}]}`,
	} {
		if got := decodeFrozenExtensionTargets([]byte(body)); got != nil {
			t.Errorf("invalid plan %.256q decoded to %v", body, got)
		}
	}
}

func TestExtensionUpgradeApplyBindsPredecessorAndFrozenTarget(t *testing.T) {
	if !flavor.NativeCompatible {
		t.Skip("shared installation workers require the merged nativecompat build")
	}
	if flavor.Trial {
		t.Skip("trial refuses the worker")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	prefix := filepath.Join(world, "managed")
	core := writeExtensionPlanRelease(t, prefix, "cli", flavor.Binary, "", buildExtensionPlanCore(t))
	command := writeExtensionPlanRelease(t, prefix, "ops", "tmt-ops", "", []byte("private predecessor"))
	writeExtensionPlanRelease(t, prefix, "colab", "tmt-colab", "1.2.3-alpha.4", []byte("private pinned predecessor"))
	oldPath, err := filepath.EvalSymlinks(command)
	if err != nil {
		t.Fatal(err)
	}
	oldRelease := filepath.Dir(oldPath)
	beforeOld := snapshotInstallFixture(t, oldRelease)
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	const previous, selected = "1.2.3-alpha.4", "1.2.3-alpha.11"
	archiveName := "tmt-ops-" + target + ".tar.gz"
	manifest, archive := privateOpsExtensionArchive(t, archiveName, target, selected, "")
	calls := 0
	offered := selected
	var drift func()
	app := application{hookFlusherExecutable: core}
	app.extensionLatest = func(context.Context, string, release.NativeChannel) (string, error) {
		t.Fatal("apply invoked discovery")
		return "", errors.New("unexpected discovery")
	}
	app.extensionAcquire = func(_ context.Context, product string, channel release.NativeChannel, exact, requestedTarget string,
		observe func(release.NativeProgress), checks release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
		calls++
		if product != "ops" || channel != release.NativeAlpha || exact != selected || requestedTarget != target {
			t.Fatalf("acquisition selection = %s %s %s %s", product, channel, exact, requestedTarget)
		}
		evidence := release.NativeReleaseEvidence{
			Version: offered, Channel: channel, Target: target, ArchiveName: archiveName, ReleaseID: 11,
			ArchiveSHA256: fmt.Sprintf("%x", sha256.Sum256(archive)), ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(manifest)),
		}
		if observe != nil {
			size := uint64(len(archive))
			observe(release.NativeProgress{Kind: "selected", Version: offered, ArchiveBytes: size})
			observe(release.NativeProgress{Kind: "download", ReceivedBytes: size, TotalBytes: &size})
			observe(release.NativeProgress{Kind: "downloaded"})
			observe(release.NativeProgress{Kind: "verifying"})
		}
		if err := checks.Verify(evidence, manifest, archive); err != nil {
			return evidence, err
		}
		if observe != nil {
			observe(release.NativeProgress{Kind: "verified"})
		}
		if drift != nil {
			drift()
		}
		return evidence, nil
	}
	var progress string
	run := func(input string, want int, extra ...string) []byte {
		t.Helper()
		path := filepath.Join(t.TempDir(), "approved")
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		stdin, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer stdin.Close()
		app.stdin = stdin
		var out, stderr bytes.Buffer
		args := append([]string{"__native-upgrade-extensions", "--yes", "--json"}, extra...)
		if status := app.run(t.Context(), args, &out, &stderr); status != want || len(extra) == 0 && stderr.Len() != 0 {
			t.Fatalf("apply status %d (want %d), out %s, stderr %s", status, want, &out, &stderr)
		}
		progress = stderr.String()
		return out.Bytes()
	}
	tuple := func(product, old, next string) string {
		return fmt.Sprintf(`{"products":[],"pending":[{"product":%q,"version":%q,"selected":%q}]}`, product, old, next)
	}
	before := snapshotInstallFixture(t, world)
	for _, tc := range []struct{ input, errorCode string }{
		{"", "EXTENSION_UPGRADE_PLAN_INVALID"},
		{`{"products":[{"product":"ops","status":"unchanged","version":"1"}],"pending":[]}`, "EXTENSION_UPGRADE_PLAN_INVALID"},
		{tuple("ops", "1.2.3-alpha.3", selected), "EXTENSION_UPGRADE_PLAN_INVALID"},
		{tuple("colab", previous, selected), "EXTENSION_UPGRADE_PLAN_INVALID"},
		{tuple("digest", previous, selected), "EXTENSION_INSTALLATION_INVALID"},
		{tuple("ops", previous, "x"), "EXTENSION_UPGRADE_FAILED"},
	} {
		if got := run(tc.input, 1); !bytes.Contains(got, []byte(tc.errorCode)) {
			t.Fatalf("refusal %s = %s", tc.input, got)
		}
	}
	if got := run(emptyExtensionPlan, 0); string(got) != `{"products":[]}`+"\n" {
		t.Fatalf("empty apply = %s", got)
	}
	if calls != 0 || !reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
		t.Fatal("a refused or empty plan acquired or changed private files")
	}

	approved := tuple("ops", previous, selected)
	offered = "1.2.3-alpha.12"
	if got := run(approved, 1); !bytes.Contains(got, []byte("candidate does not match the selected release")) ||
		!reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
		t.Fatalf("wrong selected candidate = %s", got)
	}
	offered = selected
	receipt := filepath.Join(oldRelease, "receipt.json")
	drift = func() {
		t.Helper()
		raw, err := os.ReadFile(receipt)
		if err != nil {
			t.Fatal(err)
		}
		newReceipt := receipt + ".fixture"
		if err := os.WriteFile(newReceipt, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(newReceipt, receipt); err != nil {
			t.Fatal(err)
		}
	}
	if got := run(approved, 1); !bytes.Contains(got, []byte("changed")) ||
		!reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
		t.Fatalf("same-byte receipt replacement did not fence publication: %s", got)
	}
	drift = nil
	// The approved worker can recover this exact command leaf after planning.
	if err := os.Remove(command); err != nil {
		t.Fatal(err)
	}
	got := run(approved, 0, "--progress")
	// Native native_progress.rs::child serializes this complete apply sequence.
	size := len(archive)
	wantProgress := fmt.Sprintf(extensionProgressSuccessFrames, selected, size, size, size)
	if progress != wantProgress {
		t.Fatalf("activation progress = %s, want %s", progress, wantProgress)
	}
	var report struct {
		Products []struct {
			Product, Status, Version string
			Details                  struct {
				Changed, Installed, SkippedPinned bool
				Version, RestartHint              string
			}
		}
	}
	if err := json.Unmarshal(got, &report); err != nil || len(report.Products) != 1 {
		t.Fatalf("apply report = %s, %v", got, err)
	}
	row := report.Products[0]
	if row.Product != "ops" || row.Status != "changed" || row.Version != selected || !row.Details.Changed ||
		!row.Details.Installed || row.Details.SkippedPinned || row.Details.Version != selected ||
		row.Details.RestartHint != "If an Ops board is open, restart it to use ops "+selected+"." {
		t.Fatalf("changed apply report = %s", got)
	}
	active, err := filepath.EvalSymlinks(command)
	if err != nil || active == oldPath || !reflect.DeepEqual(beforeOld, snapshotInstallFixture(t, oldRelease)) {
		t.Fatalf("publication changed or reused the former release: path %q, %v", active, err)
	}
	activeReceipt, err := os.ReadFile(filepath.Join(filepath.Dir(active), "receipt.json"))
	var receiptFields map[string]json.RawMessage
	if err != nil || json.Unmarshal(activeReceipt, &receiptFields) != nil ||
		string(receiptFields["version"]) != strconv.Quote(selected) || string(receiptFields["pinned_version"]) != "null" {
		t.Fatalf("frozen apply changed the pin or selected the wrong release: %s, %v", activeReceipt, err)
	}
	after := snapshotInstallFixture(t, world)
	if got := run(approved, 1); !bytes.Contains(got, []byte("EXTENSION_UPGRADE_PLAN_INVALID")) ||
		calls != 3 || !reflect.DeepEqual(after, snapshotInstallFixture(t, world)) {
		t.Fatalf("replay reached acquisition or modified the install: %s, calls=%d", got, calls)
	}
}

type extensionProgressWriter func([]byte) (int, error)

func (f extensionProgressWriter) Write(data []byte) (int, error) { return f(data) }

func TestExtensionUpgradeWorkerRefreshesExactOwnedSkills(t *testing.T) {
	if !flavor.NativeCompatible {
		t.Skip("shared installation workers require the merged nativecompat build")
	}
	if flavor.Trial {
		t.Skip("trial refuses the worker before activation")
	}
	const previous, selected = "1.2.3-alpha.4", "1.2.3-alpha.5"
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	name := "tmt-ops-" + target + ".tar.gz"
	oldManifest, oldArchive := privateExtensionArchive(t, "ops", name, target, previous, "", map[string]string{
		"skills/updated/SKILL.md": "old bytes", "skills/retired/SKILL.md": "retired", "skills/foreign/SKILL.md": "old bundled bytes",
	})
	manifest, archive := privateExtensionArchive(t, "ops", name, target, selected, "", map[string]string{
		"skills/updated/SKILL.md": "selected bytes", "skills/new/SKILL.md": "new",
	})
	for _, tc := range []struct{ name, status, warning string }{
		{"owned refresh", "current", ""},
		{"superseded release", "warning", "EXTENSION_INSTALLATION_INVALID"},
		{"foreign target", "warning", "EXTENSION_SKILLS_FAILED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			env := installProviderFixture(t, world)
			root := home.Root{Dir: filepath.Join(env["HOME"], "state")}
			env[flavor.EnvHome] = root.Dir
			for key, value := range env {
				t.Setenv(key, value)
			}
			for path, bytes := range map[string][]byte{name: oldArchive, "manifest.json": oldManifest} {
				if err := os.WriteFile(filepath.Join(world, path), bytes, 0600); err != nil {
					t.Fatal(err)
				}
			}
			prefix := env["PREFIX"]
			if _, err := install.InstallLocalExtension(t.Context(), "ops", prefix, filepath.Join(world, name),
				filepath.Join(world, "manifest.json"), release.NativeAlpha, Version, nil); err != nil {
				t.Fatal(err)
			}
			pointer := filepath.Join(prefix, "lib", "tmt-ops", "current")
			before, err := os.Readlink(pointer)
			if err != nil {
				t.Fatal(err)
			}
			owned := func(owner, name, content string) {
				t.Helper()
				_, err := install.InstallOwnedSkills(root, owner, []install.OwnedSkill{
					{Name: name, Files: []install.SkillFile{{Path: "SKILL.md", Content: content}}},
				}, false)
				if err != nil {
					t.Fatal(err)
				}
			}
			owned("ops", "updated", "old bytes")
			owned("ops", "retired", "retired")
			owned("colab", "foreign", "owned by colab")
			parent := filepath.Join(env["HOME"], ".agents", "skills")
			if tc.name == "foreign target" {
				owned("colab", "new", "keep colab bytes")
			}
			beforeHome := snapshotInstallFixture(t, env["HOME"])
			app := application{extensionAcquire: func(_ context.Context, product string, channel release.NativeChannel, exact, gotTarget string,
				_ func(release.NativeProgress), checks release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
				if product != "ops" || exact != selected || gotTarget != target || channel != release.NativeAlpha {
					t.Fatalf("worker acquired %s %s %s %s", product, exact, gotTarget, channel)
				}
				evidence := release.NativeReleaseEvidence{Version: exact, Channel: channel, Target: target, ReleaseID: 42, ArchiveName: name,
					ArchiveSHA256: fmt.Sprintf("%x", sha256.Sum256(archive)), ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(manifest))}
				return evidence, checks.Verify(evidence, manifest, archive)
			}}
			var progress bytes.Buffer
			writer := extensionProgressWriter(func(data []byte) (int, error) {
				if tc.name == "superseded release" && bytes.Contains(data, []byte(`"kind":"activated"`)) {
					active, err := os.Readlink(pointer)
					if err != nil || active == before {
						t.Fatalf("progress preceded activation: %s (%v)", active, err)
					}
					replacement := pointer + ".fixture"
					if err := os.Symlink(before, replacement); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(replacement, pointer); err != nil {
						t.Fatal(err)
					}
				}
				return progress.Write(data)
			})
			report, status := app.applyExtensionUpgradePlan(t.Context(), prefix, []extensionUpgradePlanPending{
				{Product: "ops", Version: previous, Selected: selected},
			}, writer)
			if status != 0 || len(report.Products) != 1 || report.Products[0].Status != "changed" || report.Products[0].Version != selected {
				t.Fatalf("skill settlement changed the release outcome: %d %+v", status, report)
			}
			row := report.Products[0]
			document, err := json.Marshal(row.Details)
			if err != nil {
				t.Fatal(err)
			}
			var details struct {
				Skills struct {
					Status  string
					Warning struct{ Code string }
					Removed []string
				}
			}
			if err := json.Unmarshal(document, &details); err != nil || details.Skills.Status != tc.status ||
				details.Skills.Warning.Code != tc.warning ||
				!strings.HasSuffix(progress.String(), fmt.Sprintf("{\"version\":1,\"product\":\"ops\",\"event\":{\"kind\":\"settled\",\"warning\":%t}}\n", tc.warning != "")) {
				t.Fatalf("details = %s, progress = %s (%v)", document, &progress, err)
			}
			if tc.warning != "" {
				if len(details.Skills.Removed) != 0 || !reflect.DeepEqual(beforeHome, snapshotInstallFixture(t, env["HOME"])) {
					t.Fatal("refused refresh modified the private skill home")
				}
				return
			}
			retired := filepath.Join(parent, "retired")
			if !reflect.DeepEqual(details.Skills.Removed, []string{retired}) {
				t.Fatalf("owned skill retirement = %s", document)
			}
			if _, err := os.Lstat(retired); !os.IsNotExist(err) {
				t.Fatalf("retired skill remains: %v", err)
			}
			for name, want := range map[string]string{"new": "new", "updated": "selected bytes", "foreign": "owned by colab"} {
				if got, err := os.ReadFile(filepath.Join(parent, name, "SKILL.md")); err != nil || string(got) != want {
					t.Fatalf("skill %s = %q (%v)", name, got, err)
				}
			}
		})
	}
}

func TestExtensionUpgradePrefetchRechecksAndActivatesInPlanOrder(t *testing.T) {
	if flavor.Trial {
		t.Skip("trial refuses the worker")
	}
	const previous, selected = "1.2.3-alpha.4", "1.2.3-alpha.5"
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	for _, scenario := range []string{"ordered", "refusal and drift", "cancel", "one eligible"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			env := installProviderFixture(t, world)
			for key, value := range env {
				t.Setenv(key, value)
			}
			prefix := env["PREFIX"]
			products := []string{"digest", "ops", "colab"}
			pending := make([]extensionUpgradePlanPending, 0, len(products))
			current := make(map[string]string)
			pointers := make(map[string]string)
			for _, product := range products {
				pin := ""
				if scenario == "one eligible" && product != "digest" {
					pin = previous
				}
				command := writeExtensionPlanRelease(t, prefix, product, "tmt-"+product, pin, []byte("private predecessor"))
				active, err := filepath.EvalSymlinks(command)
				if err != nil {
					t.Fatal(err)
				}
				current[product] = active
				pointers[product] = filepath.Join(prefix, "lib", "tmt-"+product, "current")
				pending = append(pending, extensionUpgradePlanPending{Product: product, Version: previous, Selected: selected})
			}
			before := snapshotInstallFixture(t, world)
			var lock sync.Mutex
			calls := make(map[string]int)
			buffered := make(chan struct{})
			app := application{extensionAcquire: func(ctx context.Context, product string, channel release.NativeChannel, exact, gotTarget string,
				observe func(release.NativeProgress), checks release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
				lock.Lock()
				calls[product]++
				lock.Unlock()
				if exact != selected || gotTarget != target || channel != release.NativeAlpha ||
					(observe != nil) != (scenario == "one eligible") {
					return release.NativeReleaseEvidence{}, fmt.Errorf("unexpected acquisition %s %s %s %s", product, exact, gotTarget, channel)
				}
				if !reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
					return release.NativeReleaseEvidence{}, errors.New("prefetch mutated the private installation before ordered activation")
				}
				if scenario == "refusal and drift" && product == "ops" {
					return release.NativeReleaseEvidence{}, errors.New("fixture archive refused")
				}
				if scenario == "cancel" && product != "digest" {
					select {
					case <-buffered:
						cancel()
					case <-ctx.Done():
					}
					return release.NativeReleaseEvidence{}, ctx.Err()
				}
				name := "tmt-" + product + "-" + target + ".tar.gz"
				manifest, archive := privateExtensionArchive(t, product, name, target, selected, "")
				evidence := release.NativeReleaseEvidence{Version: exact, Channel: channel, Target: target, ReleaseID: 51, ArchiveName: name,
					ArchiveSHA256: fmt.Sprintf("%x", sha256.Sum256(archive)), ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(manifest))}
				err := checks.Verify(evidence, manifest, archive)
				if scenario == "cancel" {
					close(buffered)
				}
				return evidence, err
			}}
			var applied []string
			progress := extensionProgressWriter(func(data []byte) (int, error) {
				record, valid := decodeExtensionProgressRecord(bytes.TrimSuffix(data, []byte("\n")))
				if !valid {
					t.Fatalf("invalid worker progress: %s", data)
				}
				if record.Event.Kind == "verifying" {
					applied = append(applied, record.Product)
				}
				if scenario == "refusal and drift" && record.Product == "digest" && record.Event.Kind == "activated" {
					// Replace the next product's same-version receipt only
					// after its payload has been downloaded and before apply.
					receipt := filepath.Join(filepath.Dir(current["colab"]), "receipt.json")
					body, err := os.ReadFile(receipt)
					if err == nil {
						err = os.WriteFile(receipt+".fixture", body, 0600)
					}
					if err == nil {
						err = os.Rename(receipt+".fixture", receipt)
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				return len(data), nil
			})
			report, status := app.applyExtensionUpgradePlan(ctx, prefix, pending, progress)
			if len(report.Products) != len(products) {
				t.Fatalf("incomplete apply result: %+v", report)
			}
			var wantApplied []string
			switch scenario {
			case "ordered":
				wantApplied = products
			case "refusal and drift":
				wantApplied = []string{"digest"}
				if report.Products[1].Error == nil || !strings.Contains(report.Products[1].Error.Message, "fixture archive refused") ||
					report.Products[2].Error == nil || report.Products[2].Error.Code != "EXTENSION_UPGRADE_PLAN_INVALID" {
					t.Fatalf("prefetch refusal or drift lost its error: %+v", report)
				}
			case "one eligible":
				if !reflect.DeepEqual(calls, map[string]int{"digest": 1}) {
					t.Fatalf("ineligible products reached acquisition: %v", calls)
				}
			case "cancel":
				if !reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
					t.Fatal("cancelled in-memory prefetch left a filesystem change")
				}
			}
			for i, row := range report.Products {
				product := products[i]
				if row.Product != product || calls[product] > 1 {
					t.Fatalf("report or acquisition order changed: %+v calls=%v", report, calls)
				}
				if scenario != "one eligible" && scenario != "cancel" && calls[product] != 1 {
					t.Fatalf("eligible product %s was not prefetched exactly once", product)
				}
				changed := (scenario == "one eligible" || scenario == "refusal and drift") && product == "digest" || scenario == "ordered"
				wantStatus := "failed"
				if changed {
					wantStatus = "changed"
				}
				path, err := filepath.EvalSymlinks(pointers[product])
				if err != nil || row.Status != wantStatus || (path != filepath.Dir(current[product])) != changed {
					t.Fatalf("%s activation = %+v, active %q (%v)", product, row, path, err)
				}
			}
			if (status == 0) != (scenario == "ordered") || !reflect.DeepEqual(applied, wantApplied) {
				t.Fatalf("ordered verification %v, exit %d, report %+v", applied, status, report)
			}
		})
	}
}
