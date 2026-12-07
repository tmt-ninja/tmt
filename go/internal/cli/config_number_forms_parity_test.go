package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// TestConfigReadNumberFormsOnBothArms is the read-side probe of the
// JavaScript number rule for the global config file: native reads it through
// json_document::parse (config/document.rs:151), so a whole value written as
// a float or with an exponent is that integer and a value outside binary64
// is null. Each arm's answer to `config --json` is logged per form
// (go/test/parity/pair-evidence.txt). Go's answers are pinned as observed;
// the native arm must give the same resolved value or the same refusal.
func TestConfigReadNumberFormsOnBothArms(t *testing.T) {
	if flavor.Trial {
		t.Skip("the trial build reads the native root only")
	}
	build := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if build.err != nil {
		t.Fatal(build.err)
	}
	type arm struct{ name, executable, rootKey string }
	arms := []arm{{"Go", build.path, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		arms = append(arms, arm{"Rust", native, "TMT_HOME"})
	}
	for _, form := range []string{"7", "7.0", "7e0", "0.7e1", "1e400", "7.5"} {
		answers := map[string]string{}
		for _, arm := range arms {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			root := filepath.Join(world, "root")
			for _, directory := range []string{filepath.Join(world, "home"), root} {
				if err := os.Mkdir(directory, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(root, "config.json"), []byte(`{"defaults":{"preambleEvery":`+form+`}}`), 0600); err != nil {
				t.Fatal(err)
			}
			result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
				Path: arm.executable, Args: []string{"config", "--json"}, Dir: world, Timeout: 30 * time.Second, MaxOut: 64 << 10,
				Env: []string{"HOME=" + filepath.Join(world, "home"), "XDG_CONFIG_HOME=" + filepath.Join(world, "xdg"),
					"TMT_HOME=" + filepath.Join(world, "unused-native"), "TMT_GO_HOME=" + filepath.Join(world, "unused-go"),
					arm.rootKey + "=" + root, "PATH=" + clitest.ToolPath, "NO_COLOR=1", "LC_ALL=C"},
			})
			if err != nil || result.Truncated {
				t.Fatalf("%s %s: %v", arm.name, form, err)
			}
			stdout := strings.ReplaceAll(strings.TrimSpace(string(result.Stdout)), world, "<world>")
			t.Logf("CONFIG_NUMBER_FORM arm=%s form=%s exit=%d stdout=%q stderr=%q", arm.name, form, result.ExitCode,
				stdout, strings.ReplaceAll(strings.TrimSpace(string(result.Stderr)), world, "<world>"))
			// What decides the comparison: the exit status and, on success,
			// the resolved value as printed; on a refusal, the document.
			answer := fmt.Sprintf("exit %d ", result.ExitCode)
			if _, rest, found := strings.Cut(stdout, `"preambleEvery":`); found && result.ExitCode == 0 {
				value, _, _ := strings.Cut(rest, ",")
				answer += "preambleEvery " + value
			} else {
				answer += strings.ReplaceAll(stdout, flavor.Binary+" ", "<tmt> ")
			}
			answers[arm.name] = answer
		}
		if want, pinned := configNumberForms[form]; !pinned || answers["Go"] != want {
			t.Errorf("Go reads %s as %q, pinned %q", form, answers["Go"], want)
		}
		if native, paired := answers["Rust"]; paired && native != answers["Go"] {
			t.Errorf("form %s: Go %q, native %q", form, answers["Go"], native)
		}
	}
}

// Go's answers, as observed on poc/go 24928171c7.
var configNumberForms = func() map[string]string {
	const refused = `exit 1 {"error":{"code":"CONFIG_ERROR","message":"Invalid configuration in <world>/root/config.json (defaults.preambleEvery): must be a safe non-negative integer."}}`
	return map[string]string{
		"7": "exit 0 preambleEvery 7", "7.0": "exit 0 preambleEvery 7", "7e0": "exit 0 preambleEvery 7",
		"0.7e1": "exit 0 preambleEvery 7", "1e400": refused, "7.5": refused,
	}
}()
