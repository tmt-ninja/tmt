package cli

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// TestAbsentExtensionCommandsListWhatTheyCreate runs `extension rm` and
// `extension upgrade` for a product that is not installed, on an empty prefix
// and with no data root yet, and lists everything that exists afterwards with
// its mode. Such a command changes no installation, so what it leaves behind,
// above all a data root it created, is the whole subject.
//
// Every arm's list is logged as an EXTENSION_ABSENT_ROOT line (the pairs job
// prints it: go/test/parity/pair-evidence.txt). Each arm is pinned to what it
// was observed to do (run 47846592515): native's removal creates the data
// root with the skill lock and an empty owner ledger, and so does the merged
// Go build, with one recorded divergence: native makes the root 0755, Go
// 0700. The upgrade creates nothing on either arm, and the isolated flavor
// creates nothing at all, also not under the native root.
func TestAbsentExtensionCommandsListWhatTheyCreate(t *testing.T) {
	if flavor.Trial {
		t.Skip("the trial refuses installation commands")
	}
	build := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if build.err != nil {
		t.Fatal(build.err)
	}
	type arm struct{ name, executable string }
	arms := []arm{{"Go", build.path}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		arms = append(arms, arm{"Rust", native})
	}
	root := "go" // the directory TMT_GO_HOME names
	if flavor.NativeCompatible {
		root = "native" // the directory TMT_HOME names
	}
	for _, command := range []string{"rm", "upgrade"} {
		for _, arm := range arms {
			t.Run(command+"/"+arm.name, func(t *testing.T) {
				world, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				prefix := filepath.Join(world, "prefix")
				for _, directory := range []string{filepath.Join(world, "home"), prefix} {
					if err := os.Mkdir(directory, 0700); err != nil {
						t.Fatal(err)
					}
				}
				// Neither root exists yet. No proxy can be reached, so a
				// command that tried the network would fail, not leave.
				const closed = "http://127.0.0.1:1"
				env := []string{
					"HOME=" + filepath.Join(world, "home"), "XDG_CONFIG_HOME=" + filepath.Join(world, "xdg"),
					"TMT_HOME=" + filepath.Join(world, "native"), "TMT_GO_HOME=" + filepath.Join(world, "go"),
					"PATH=" + clitest.ToolPath, "NO_COLOR=1", "LC_ALL=C",
					"HTTP_PROXY=" + closed, "HTTPS_PROXY=" + closed, "ALL_PROXY=" + closed,
					"http_proxy=" + closed, "https_proxy=" + closed, "all_proxy=" + closed,
					"NO_PROXY=", "no_proxy=",
				}
				result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
					Path: arm.executable, Args: []string{"extension", command, "ops", "--prefix", prefix, "--yes", "--json"},
					Dir: world, Env: env, Timeout: 30 * time.Second, MaxOut: 64 << 10,
				})
				if err != nil || result.Truncated {
					t.Fatalf("did not complete: %v, stdout %q stderr %q", err, result.Stdout, result.Stderr)
				}
				var created []string
				err = filepath.WalkDir(world, func(path string, entry fs.DirEntry, err error) error {
					if err != nil {
						return err
					}
					relative, _ := filepath.Rel(world, path)
					if relative == "." || relative == "home" || relative == "prefix" {
						return nil
					}
					info, err := entry.Info()
					if err != nil {
						return err
					}
					size := ""
					if info.Mode().IsRegular() {
						size = fmt.Sprintf(" %d bytes", info.Size())
					}
					created = append(created, fmt.Sprintf("%s %v%s", relative, info.Mode(), size))
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				slices.Sort(created)
				document := strings.TrimSpace(string(result.Stdout))
				t.Logf("EXTENSION_ABSENT_ROOT arm=%s flavor-root=%s command=%s exit=%d created=%q stdout=%q stderr=%q",
					arm.name, root, command, result.ExitCode, created, document, strings.TrimSpace(string(result.Stderr)))
				want := absentExtensionCommandEffects[root+"/"+command]
				if arm.name == "Rust" && command == "rm" {
					want.created = []string{"native drwxr-xr-x", "native/skill-install.lock -rw------- 0 bytes", "native/skill-owners.json -rw------- 25 bytes"}
				}
				if result.ExitCode != want.exit || document != want.document || !slices.Equal(created, want.created) {
					t.Errorf("exit %d, document %q, created %q;\nwant exit %d, document %q, created %q",
						result.ExitCode, document, created, want.exit, want.document, want.created)
				}
			})
		}
	}
}

// What the Go arm does, per flavor root and command; native differs only in
// the mode of the root its removal creates (set where the row runs).
var absentExtensionCommandEffects = map[string]struct {
	exit     int
	document string
	created  []string
}{
	"go/rm":      {0, `{"extension":"ops","installed":false,"changed":false,"skillsRemoved":[],"skillsKept":[],"kept":["releases","hookConsent"]}`, nil},
	"go/upgrade": {1, `{"error":{"code":"EXTENSION_NOT_INSTALLED","message":"ops is not installed. Install it with: tmt-go extension install ops"}}`, nil},
	"native/rm": {0, `{"extension":"ops","installed":false,"changed":false,"skillsRemoved":[],"skillsKept":[],"kept":["releases","hookConsent"]}`,
		[]string{"native drwx------", "native/skill-install.lock -rw------- 0 bytes", "native/skill-owners.json -rw------- 25 bytes"}},
	"native/upgrade": {1, `{"error":{"code":"EXTENSION_NOT_INSTALLED","message":"ops is not installed. Install it with: tmt extension install ops"}}`, nil},
}
