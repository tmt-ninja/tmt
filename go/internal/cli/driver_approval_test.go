//go:build darwin || linux

package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestFixedPathDriverInstallUsesPrivateConsentAndNativeProbe(t *testing.T) {
	world := t.TempDir()
	launcher := filepath.Join(world, flavor.Binary)
	if output, err := privateFixtureBuild(t.Context(), launcher, "../../cmd/tmt-go").CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %v %s", err, output)
	}
	candidate := filepath.Join(world, "candidate")
	script := `#!/bin/sh
[ "$1/$2/$3" = '__tmt-driver/1/capabilities' ] || exit 92
[ "$TMT_DRIVER_CALL" = 1 ] && [ "$APPROVAL_FIXTURE" = only-private ] || exit 93
# The request is JSON without a newline. POSIX read assigns it before EOF.
IFS= read -r request || [ -n "$request" ] || exit 94
printf '%s\n%s\n%s' "$PWD" "$HOME" "$request" > "$APPROVAL_TRACE"
printf '%s\n' '{"ok":{"protocols":[1],"kind":"host","name":"fixture","version":"0.1","ops":["snapshot"],"paneId":{"prefix":"fixture-"},"launch":["fixture-open","{session}","{command}"]}}'
`
	if err := os.WriteFile(candidate, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	runtimeCandidate := filepath.Join(world, "runtime-candidate")
	runtimeScript := `#!/bin/sh
[ "$1/$2" = '__tmt-driver/1' ] && [ "$TMT_DRIVER_CALL" = 1 ] || exit 92
case "$3" in
capabilities)
  printf '%s\n' '{"ok":{"protocols":[1],"kind":"runtime","name":"fixture-runtime","version":"0.1","ops":["locations"],"executables":["fixture-exec"],"env":["APPROVAL_FIXTURE"]}}'
  ;;
locations)
  # Keep the one-second locations probe in this process through EOF.
  IFS= read -r request || [ -n "$request" ] || exit 94
  printf '%s' "$request" > "$APPROVAL_TRACE.locations"
  skills="$HOME/allowed/skills"
  if [ -f "$APPROVAL_TRACE.bad" ]; then skills="$HOME/unrelated/skills"; fi
  printf '{"ok":{"configDirs":["%s/allowed"],"skills":"%s","hookSettings":null,"transcriptRoot":null}}\n' "$HOME" "$skills"
  ;;
*) exit 93 ;;
esac
`
	if err := os.WriteFile(runtimeCandidate, []byte(runtimeScript), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ flavor, executable, rootKey string }{
		{"go", launcher, flavor.EnvHome},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME"},
	} {
		if tc.executable == "" || (tc.flavor == "native" && !flavor.NativeCompatible) {
			continue
		}
		t.Run(tc.flavor, func(t *testing.T) {
			private := t.TempDir()
			root, home, trace := filepath.Join(private, "state"), filepath.Join(private, "home"), filepath.Join(private, "trace")
			for _, dir := range []string{home, root} {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			runCore := func(t *testing.T, executable string, status int, args ...string) []byte {
				t.Helper()
				var stderr bytes.Buffer
				cmd := exec.CommandContext(t.Context(), executable, args...)
				cmd.Dir, cmd.Stderr = private, &stderr
				cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+home, tc.rootKey+"="+root,
					"XDG_CONFIG_HOME="+filepath.Join(private, "config"), "PATH="+clitest.ToolPath,
					"APPROVAL_TRACE="+trace, "APPROVAL_FIXTURE=only-private")
				output, err := clitest.Output(cmd)
				actual := 0
				if err != nil {
					var exit *exec.ExitError
					if !errors.As(err, &exit) {
						t.Fatal(err)
					}
					actual = exit.ExitCode()
				}
				if actual != status || stderr.Len() != 0 {
					t.Fatalf("%q exit %d: %s %s", args, actual, output, &stderr)
				}
				return output
			}
			run := func(t *testing.T, status int, args ...string) []byte {
				t.Helper()
				return runCore(t, tc.executable, status, args...)
			}
			registry := filepath.Join(root, "drivers.json")
			withoutYes := run(t, 1, "driver", "install", candidate, "--json")
			if string(withoutYes) != `{"error":{"code":"DRIVER_CONSENT_REQUIRED","message":"Approving host driver fixture requires explicit --yes; nothing changed."}}`+"\n" {
				t.Fatalf("consent refusal: %s", withoutYes)
			}
			if _, err := os.Stat(registry); !os.IsNotExist(err) {
				t.Fatalf("refused consent wrote approval: %v", err)
			}
			probed, err := os.ReadFile(trace)
			physical, physicalErr := filepath.EvalSymlinks(private)
			if err != nil || physicalErr != nil {
				t.Fatalf("probe evidence: %v %v", err, physicalErr)
			}
			lines := strings.SplitN(string(probed), "\n", 3)
			if len(lines) != 3 || (lines[0] != private && lines[0] != physical) ||
				(lines[1] != home && lines[1] != filepath.Join(physical, "home")) ||
				strings.TrimSpace(lines[2]) != `{"deadlineMs":1000}` {
				t.Fatalf("probe cwd, environment or request mismatch: %q", probed)
			}
			var output struct {
				Approved struct {
					Name         string
					ApprovedAtMs uint64
					CallerEnv    []string
					Launch       []string
				}
			}
			data := run(t, 0, "driver", "install", candidate, "--yes", "--json")
			if err := json.Unmarshal(data, &output); err != nil || output.Approved.Name != "fixture" ||
				output.Approved.ApprovedAtMs == 0 || output.Approved.CallerEnv == nil || len(output.Approved.Launch) != 3 {
				t.Fatalf("approved declaration: %s (%v)", data, err)
			}
			listed := run(t, 0, "driver", "ls", "--json")
			if !bytes.Contains(listed, []byte(`"state":"ok"`)) {
				t.Fatalf("committed approval not current: %s", listed)
			}
			if native := os.Getenv("TMT_GO_PARITY_NATIVE"); tc.flavor == "go" && flavor.NativeCompatible && native != "" {
				expected := runCore(t, native, 0, "driver", "ls", "--json")
				var ours, theirs any
				goErr := json.Unmarshal(listed, &ours)
				nativeErr := json.Unmarshal(expected, &theirs)
				if goErr != nil || nativeErr != nil || !reflect.DeepEqual(ours, theirs) {
					t.Fatalf("native sees a different Go-written approval: Go=%s (%v) native=%s (%v)", listed, goErr, expected, nativeErr)
				}
				// The same registry listed by both: also the same text, so the
				// member order of each row is native's (driver_command.rs
				// record_json :36-63, state and reason last).
				if !bytes.Equal(listed, expected) {
					t.Fatalf("driver ls --json differs as text:\n Go   %s\n Rust %s", listed, expected)
				}
				t.Logf("DRIVER_LS_TEXT both arms %q", listed)
			}
			info, err := os.Stat(registry)
			if err != nil || info.Mode().Perm() != 0600 {
				t.Fatalf("approval registry is not private: %v (%v)", info, err)
			}
			t.Run("runtime", func(t *testing.T) {
				before, err := os.ReadFile(registry)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(trace+".bad", nil, 0600); err != nil {
					t.Fatal(err)
				}
				bad := run(t, 1, "driver", "install", runtimeCandidate, "--yes", "--json")
				if !bytes.Contains(bad, []byte(`"code":"DRIVER_REFUSED"`)) ||
					!bytes.Contains(bad, []byte("skills must lie inside configDirs")) {
					t.Fatalf("runtime location refusal: %s", bad)
				}
				after, err := os.ReadFile(registry)
				if err != nil || !bytes.Equal(before, after) {
					t.Fatalf("invalid runtime location changed registry: %v", err)
				}
				if err := os.Remove(trace + ".bad"); err != nil {
					t.Fatal(err)
				}
				data := run(t, 0, "driver", "install", runtimeCandidate, "--yes", "--json")
				var installed struct {
					Approved struct {
						Name      string
						Kind      string
						Claims    bool
						Locations struct{ Skills string }
					}
				}
				if err := json.Unmarshal(data, &installed); err != nil || installed.Approved.Name != "fixture-runtime" ||
					installed.Approved.Kind != "runtime" || !installed.Approved.Claims ||
					installed.Approved.Locations.Skills != filepath.Join(home, "allowed", "skills") {
					t.Fatalf("runtime approval: %s (%v)", data, err)
				}
				raw, err := os.ReadFile(trace + ".locations")
				if err != nil {
					t.Fatal(err)
				}
				var request struct {
					DeadlineMs uint64
					Home       string
					Env        map[string]string
				}
				if err := json.Unmarshal(raw, &request); err != nil || request.Home != home ||
					request.DeadlineMs == 0 || request.DeadlineMs > 1000 ||
					!reflect.DeepEqual(request.Env, map[string]string{"APPROVAL_FIXTURE": "only-private"}) {
					t.Fatalf("runtime locations request: %s (%v)", raw, err)
				}
				if _, err := os.Lstat(filepath.Join(home, "allowed")); !os.IsNotExist(err) {
					t.Fatalf("runtime approval created a provider path: %v", err)
				}
			})

		})
	}
}

func TestShippedHerdrApprovalPinsActivePrivateReceipt(t *testing.T) {
	launcher := filepath.Join(t.TempDir(), flavor.Binary)
	if output, err := privateFixtureBuild(t.Context(), launcher, "../../cmd/tmt-go").CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %v %s", err, output)
	}
	for _, tc := range []struct{ name, executable, rootKey string }{
		{"go", launcher, flavor.EnvHome},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME"},
	} {
		if tc.executable == "" || tc.name == "native" && !flavor.NativeCompatible {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			prefix, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			root, trace := filepath.Join(prefix, "state"), filepath.Join(prefix, "probed")
			id := "b28484aa-b05d-45ed-a4da-915f7d943cc6"
			namespace := filepath.Join(prefix, "lib", flavor.Binary)
			directory := filepath.Join(namespace, "releases", id)
			bin := filepath.Join(prefix, "bin")
			for _, path := range []string{directory, bin} {
				if err := os.MkdirAll(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(filepath.Join("releases", id), filepath.Join(namespace, "current")); err != nil {
				t.Fatal(err)
			}
			binary := filepath.Join(bin, flavor.Binary)
			if err := os.Symlink(filepath.Join("..", "lib", flavor.Binary, "current", flavor.Binary), binary); err != nil {
				t.Fatal(err)
			}
			coreBytes, err := os.ReadFile(tc.executable)
			if err != nil {
				t.Fatal(err)
			}
			hashes := make(map[string]string)
			for name, data := range map[string][]byte{
				flavor.Binary: coreBytes,
				"LICENSE":     []byte("private fixture"), "NATIVE-INSTALL.md": []byte("private fixture"),
				"THIRD-PARTY-NOTICES.txt": []byte("private fixture"),
				"tmt-driver-herdr": []byte(`#!/bin/sh
[ "$TMT_DRIVER_CALL/$3" = '1/capabilities' ] || exit 91
: > "$APPROVAL_TRACE"
printf '%s\n' '{"ok":{"protocols":[1],"kind":"host","name":"herdr","version":"0.1","ops":["snapshot"],"paneId":{"prefix":"herdr-"}}}'
`),
			} {
				mode := os.FileMode(0600)
				if name == flavor.Binary || name == "tmt-driver-herdr" {
					mode = 0700
				}
				if err := os.WriteFile(filepath.Join(directory, name), data, mode); err != nil {
					t.Fatal(err)
				}
				hashes[name] = fmt.Sprintf("%x", sha256.Sum256(data))
			}
			target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
			if !ok {
				t.Fatal("unknown fixture target")
			}
			writeReceipt := func(companionDigest string) {
				t.Helper()
				hashes["tmt-driver-herdr"] = companionDigest
				data, err := json.Marshal(map[string]any{
					"schema_version": 1, "release_id": id, "prefix": prefix, "version": "1.2.3-alpha.4",
					"channel": "alpha", "pinned_version": "1.2.3-alpha.4",
					"archive": "tmt-cli-" + target + ".tar.gz", "archive_sha256": strings.Repeat("0", 64),
					"target": target, "file_sha256": hashes, "source": "local-archive",
				})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(directory, "receipt.json"), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			run := func(args ...string) ([]byte, error) {
				t.Helper()
				cmd := exec.CommandContext(t.Context(), binary, args...)
				cmd.Dir = prefix
				cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(prefix, "home"), tc.rootKey+"="+root,
					"XDG_CONFIG_HOME="+filepath.Join(prefix, "config"), "PATH="+clitest.ToolPath, "APPROVAL_TRACE="+trace)
				return clitest.Output(cmd)
			}
			correct := hashes["tmt-driver-herdr"]
			writeReceipt(strings.Repeat("0", 64))
			data, err := run("driver", "install", "herdr", "--yes", "--json")
			if err == nil || !bytes.Contains(data, []byte(`"code":"DRIVER_UNSAFE"`)) {
				t.Fatalf("receipt digest refusal: %s (%v)", data, err)
			}
			if _, err := os.Stat(trace); !os.IsNotExist(err) {
				t.Fatalf("probe ran before receipt verification: %v", err)
			}
			writeReceipt(correct)
			data, err = run("driver", "install", "herdr", "--json")
			if err == nil || !bytes.Contains(data, []byte(`"code":"DRIVER_CONSENT_REQUIRED"`)) {
				t.Fatalf("explicit approval required: %s (%v)", data, err)
			}
			registry := filepath.Join(root, "drivers.json")
			if _, err := os.Stat(registry); !os.IsNotExist(err) {
				t.Fatalf("missing consent wrote registry: %v", err)
			}
			data, err = run("driver", "install", "herdr", "--yes", "--json")
			if err != nil || !bytes.Contains(data, []byte(`"name":"herdr"`)) {
				t.Fatalf("shipped approval: %s (%v)", data, err)
			}
			saved, err := os.ReadFile(registry)
			var registryDoc struct {
				Drivers []struct{ Name, Source, Digest string }
			}
			if err != nil || json.Unmarshal(saved, &registryDoc) != nil || len(registryDoc.Drivers) != 1 ||
				registryDoc.Drivers[0].Name != "herdr" || registryDoc.Drivers[0].Source != "firstParty" ||
				registryDoc.Drivers[0].Digest != correct {
				t.Fatalf("stored shipped approval: %s (%v)", saved, err)
			}
		})
	}
}

func TestShippedHostApprovalEligibility(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{args: []string{"host", "templates", "--json"}, want: true},
		{args: []string{"config", "show"}, want: true},
		{args: []string{"driver", "ls", "--json"}},
		{args: []string{"driver", "rm", "herdr"}},
		{args: []string{"discover", "--host", "herdr"}},
		{args: []string{"workspace", "show"}},
		{args: []string{"ls", "--detected"}},
		{args: []string{"api", "--help"}},
		{args: []string{"__flush", "fixture"}},
		{args: []string{"--version"}},
	} {
		inv, failure := parse(tc.args)
		if failure != nil {
			t.Fatalf("parse %v: %+v", tc.args, failure)
		}
		if got := shippedHostApprovalEligible(inv); got != tc.want {
			t.Fatalf("eligible %v = %t, want %t", tc.args, got, tc.want)
		}
	}
	if shippedHostApprovalEligible(invocation{path: []string{"add"}, options: map[string]string{"expect": "fixture"}}) {
		t.Fatal("guarded add reached automatic approval")
	}
}
