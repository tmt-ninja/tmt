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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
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

	t.Run("frozen-drift", func(t *testing.T) {
		goPrefix := filepath.Dir(filepath.Dir(goCore))
		nativePrefix := filepath.Dir(filepath.Dir(nativeCore))
		writeExtensionPlanRelease(t, goPrefix, "digest", "tmt-digest", "", []byte("private fixture"))
		writeExtensionPlanRelease(t, nativePrefix, "digest", "tmt-digest", "", []byte("private fixture"))
		run := func(world, core string, env map[string]string, input string) []byte {
			t.Helper()
			environment := tmuxtest.GuardEnv()
			for key, value := range env {
				environment = append(environment, key+"="+value)
			}
			before := snapshotInstallFixture(t, world)
			result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
				Path: core, Dir: world, Env: environment, Args: []string{"__native-upgrade-extensions", "--plan", "--json"},
				Stdin: []byte(input), Timeout: 8 * time.Second, MaxOut: 64 << 10,
			})
			if err != nil || result.ExitCode != 0 || result.Truncated || len(result.Stderr) != 0 {
				t.Fatalf("private frozen plan: %s %s (%v, status %d)", result.Stdout, result.Stderr, err, result.ExitCode)
			}
			if !reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
				t.Fatal("frozen plan changed the private world")
			}
			return result.Stdout
		}
		for _, input := range []string{
			emptyExtensionPlan,
			`{"products":[],"pending":[{"product":"digest","version":"1.0.0","selected":"1.2.3-alpha.4+01"}]}`,
			`{"products":[],"pending":[{"product":"digest","version":"1.0.0","selected":"v1.2.3-alpha.4"}]}`,
			`{"products":[{"product":"digest","status":"unchanged","version":"1.2.3-alpha.4"}],"pending":[]}`,
		} {
			want := run(nativeWorld, nativeCore, nativeEnv, input)
			got := run(goWorld, goCore, goEnv, input)
			if !bytes.Equal(want, got) {
				t.Fatalf("prior input %s: Go %s\nRust %s", input, got, want)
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
