package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// The row as native builds it (setup.rs Entry::facts, list_upgrade.rs
// :272-343) and then publishes it: onPath is removed from every row after the
// guidance is projected (:399-401), and serde_json's remove under
// preserve_order is a swap remove (serde_json map.rs :150-162), so the row's
// LAST member stands where onPath stood, after commands.
func TestExtensionListRowFollowsNativeMemberOrder(t *testing.T) {
	version, channel := "1.2.3", "alpha"
	base := extensionListRow{Name: "ops", Official: true, Dependencies: []string{}, Commands: []string{"tmt-ops"}, ShadowedBy: []string{}}
	plain := base
	plain.Installed, plain.Version, plain.Channel, plain.onPath, plain.Update = true, &version, &channel, true, "current"
	plain.CLI = &install.ExtensionCLICompatibility{}
	partial := base
	partial.Status, partial.Hint, partial.Detail = "partiallyRemoved", "h", "not printed"
	issue := base
	issue.Status, issue.Path, issue.Hint = "invalid", "/p", "h"
	issue.CLI = &install.ExtensionCLICompatibility{}
	cli, err := json.Marshal(install.ExtensionCLICompatibility{})
	if err != nil {
		t.Fatal(err)
	}
	const facts = `"official":true,"installed":false,"version":null,"missing":false,"dependencies":[],"channel":null,"pinned":null,"commands":["tmt-ops"]`
	bare := base
	for _, row := range []struct {
		name string
		row  extensionListRow
		want string
	}{
		{"plain", plain, `{"name":"ops","official":true,"installed":true,"version":"1.2.3","missing":false,"dependencies":[],"channel":"alpha","pinned":null,` +
			`"commands":["tmt-ops"],"cli":` + string(cli) + `,"shadowedBy":[],"update":"current"}`},
		{"nothing after shadowedBy", bare, `{"name":"ops",` + facts + `,"shadowedBy":[]}`},
		{"partial removal", partial, `{"name":"ops",` + facts + `,"hint":"h","shadowedBy":[],"status":"partiallyRemoved"}`},
		{"issue", issue, `{"name":"ops",` + facts + `,"hint":"h","shadowedBy":[],"cli":` + string(cli) + `,"status":"invalid","path":"/p","detail":""}`},
	} {
		got, err := json.Marshal(row.row)
		if err != nil || string(got) != row.want {
			t.Errorf("%s (%v):\n got  %s\n want %s", row.name, err, got, row.want)
		}
	}
}

// TestExtensionListJSONBytesMatchNative compares `extension ls --json` as
// text on a private prefix: nothing installed; ops installed from a private
// archive with no skills and its command first on PATH; the same after its
// command link is removed (a partial removal); and a foreign file where the
// command would be (an issue). Go's row had no onPath member and a different
// member order, which no parsed comparison showed.
//
// Each arm has its own world. Masked: the world, and the running CLI version
// inside a row's cli member, which is each arm's own.
func TestExtensionListJSONBytesMatchNative(t *testing.T) {
	if !flavor.NativeCompatible || flavor.Trial {
		t.Skip("the merged build's extension inventory is the one native's is paired with")
	}
	build := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if build.err != nil {
		t.Fatal(build.err)
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported archive target")
	}
	type arm struct{ name, executable string }
	arms := []arm{{"Go", build.path}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); native != "" {
		arms = append(arms, arm{"Rust", native})
	}
	running := regexp.MustCompile(`"running":"[^"]*"`)
	worlds := []string{"empty", "installed", "partially removed", "foreign command"}
	documents := map[string]map[string]string{}
	for _, arm := range arms {
		documents[arm.name] = map[string]string{}
		for _, state := range worlds {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			home, prefix := filepath.Join(world, "home"), filepath.Join(world, "prefix")
			for _, dir := range []string{home, filepath.Join(prefix, "bin")} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			env := []string{"HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(world, "xdg"),
				"TMT_HOME=" + filepath.Join(world, "root"), "TMT_GO_HOME=" + filepath.Join(world, "unused-go"),
				"PATH=" + filepath.Join(prefix, "bin") + string(os.PathListSeparator) + clitest.ToolPath, "NO_COLOR=1", "LC_ALL=C"}
			run := func(want int, args ...string) string {
				t.Helper()
				result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
					Path: arm.executable, Args: args, Dir: world, Env: env, Timeout: 30 * time.Second, MaxOut: 256 << 10,
				})
				if err != nil || result.Truncated || result.ExitCode != want {
					t.Fatalf("%s %s %q: %v, exit %d, stdout %q stderr %q", arm.name, state, args, err, result.ExitCode, result.Stdout, result.Stderr)
				}
				return string(result.Stdout)
			}
			command := filepath.Join(prefix, "bin", "tmt-ops")
			if state == "installed" || state == "partially removed" {
				name := "tmt-ops-" + target + ".tar.gz"
				manifest, archive := privateExtensionArchive(t, "ops", name, target, "1.2.3-alpha.4", "")
				manifestPath, archivePath := filepath.Join(world, "manifest.json"), filepath.Join(world, name)
				for path, body := range map[string][]byte{manifestPath: manifest, archivePath: archive} {
					if err := os.WriteFile(path, body, 0600); err != nil {
						t.Fatal(err)
					}
				}
				run(0, "extension", "install", "ops", "--prefix", prefix, "--archive", archivePath, "--manifest", manifestPath, "--yes")
			}
			switch state {
			case "partially removed":
				if err := os.Remove(command); err != nil {
					t.Fatal(err)
				}
			case "foreign command":
				if err := os.WriteFile(command, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			document := running.ReplaceAllString(strings.ReplaceAll(run(0, "extension", "ls", "--prefix", prefix, "--json"), world, "<world>"), `"running":"<version>"`)
			t.Logf("EXTENSION_LS_JSON arm=%s state=%q %q", arm.name, state, document)
			documents[arm.name][state] = document
		}
	}
	for _, state := range worlds {
		got := documents["Go"][state]
		// Native removes onPath before it publishes the rows.
		if strings.Contains(got, `"onPath"`) {
			t.Errorf("Go, %s: a row publishes onPath in %q", state, got)
		}
		if native, paired := documents["Rust"]; paired && native[state] != got {
			t.Errorf("extension ls --json, %s, differs:\n Go   %q\n Rust %q", state, got, native[state])
		}
	}
}
