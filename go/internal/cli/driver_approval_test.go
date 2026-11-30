//go:build darwin || linux

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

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
printf '%s\n' "$PWD" "$HOME" > "$APPROVAL_TRACE"
cat >> "$APPROVAL_TRACE"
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
  cat > "$APPROVAL_TRACE.locations"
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
			runCore := func(executable string, status int, args ...string) []byte {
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
			run := func(status int, args ...string) []byte { return runCore(tc.executable, status, args...) }
			registry := filepath.Join(root, "drivers.json")
			withoutYes := run(1, "driver", "install", candidate, "--json")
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
			data := run(0, "driver", "install", candidate, "--yes", "--json")
			if err := json.Unmarshal(data, &output); err != nil || output.Approved.Name != "fixture" ||
				output.Approved.ApprovedAtMs == 0 || output.Approved.CallerEnv == nil || len(output.Approved.Launch) != 3 {
				t.Fatalf("approved declaration: %s (%v)", data, err)
			}
			listed := run(0, "driver", "ls", "--json")
			if !bytes.Contains(listed, []byte(`"state":"ok"`)) {
				t.Fatalf("committed approval not current: %s", listed)
			}
			if native := os.Getenv("TMT_GO_PARITY_NATIVE"); tc.flavor == "go" && flavor.NativeCompatible && native != "" {
				expected := runCore(native, 0, "driver", "ls", "--json")
				var ours, theirs any
				goErr := json.Unmarshal(listed, &ours)
				nativeErr := json.Unmarshal(expected, &theirs)
				if goErr != nil || nativeErr != nil || !reflect.DeepEqual(ours, theirs) {
					t.Fatalf("native sees a different Go-written approval: Go=%s (%v) native=%s (%v)", listed, goErr, expected, nativeErr)
				}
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
				bad := run(1, "driver", "install", runtimeCandidate, "--yes", "--json")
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
				data := run(0, "driver", "install", runtimeCandidate, "--yes", "--json")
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
