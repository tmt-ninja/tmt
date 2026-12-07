package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// TestConfigShowJSONBytesMatchNative compares the whole `config --json`
// document byte for byte. A JSON parser cannot see what differed before:
// native writes its members in source order (config_command.rs show_json
// :185-236, serde_json preserve_order) and every f64 setting with a fraction
// (180.0), where Go wrote a sorted map and bare numbers. Worlds: defaults
// only; a global file with an f64, an integer and a theme base; a local file
// overriding one key; a theme with several colours out of alphabetical
// order; a theme with two bad entries. Only each arm's world root is masked.
func TestConfigShowJSONBytesMatchNative(t *testing.T) {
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
	for _, world := range []struct{ name, global, local string }{
		{name: "defaults"},
		{name: "global file", global: `{"defaults":{"timeout":90.5,"pasteEnterDelayMs":250,"captureLines":40},"preambleMode":"disabled","theme":{"base":"mono"}}`},
		{name: "local override", global: `{"defaults":{"preambleEvery":5}}`, local: `{"$config":{"preambleEvery":9,"pasteEnterDelayMs":17}}`},
		// A theme keeps the order the file wrote it, and the first problem
		// in that order is the one reported (config/document.rs theme).
		{name: "theme order", global: `{"theme":{"working":"green","base":"mono","error":"bright red","accent":"#336699"}}`},
		{name: "theme problems", global: `{"theme":{"working":"not a colour","accent":"neither"}}`},
	} {
		t.Run(world.name, func(t *testing.T) {
			documents := map[string]string{}
			for _, arm := range arms {
				base, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				root, workspace := filepath.Join(base, "root"), filepath.Join(base, "workspace")
				for _, directory := range []string{filepath.Join(base, "home"), root, workspace} {
					if err := os.Mkdir(directory, 0700); err != nil {
						t.Fatal(err)
					}
				}
				for path, body := range map[string]string{
					filepath.Join(root, "config.json"): world.global, filepath.Join(workspace, flavor.WorkspaceFile): world.local,
				} {
					if body == "" {
						continue
					}
					if err := os.WriteFile(path, []byte(body), 0600); err != nil {
						t.Fatal(err)
					}
				}
				result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
					Path: arm.executable, Args: []string{"config", "--json"}, Dir: workspace, Timeout: 30 * time.Second, MaxOut: 64 << 10,
					Env: []string{"HOME=" + filepath.Join(base, "home"), "XDG_CONFIG_HOME=" + filepath.Join(base, "xdg"),
						"TMT_HOME=" + filepath.Join(base, "unused-native"), "TMT_GO_HOME=" + filepath.Join(base, "unused-go"),
						arm.rootKey + "=" + root, "PATH=" + clitest.ToolPath, "NO_COLOR=1", "LC_ALL=C"},
				})
				if err != nil || result.Truncated || result.ExitCode != 0 || len(result.Stderr) != 0 {
					t.Fatalf("%s: %v, exit %d, stdout %q stderr %q", arm.name, err, result.ExitCode, result.Stdout, result.Stderr)
				}
				document := strings.ReplaceAll(string(result.Stdout), base, "<world>")
				t.Logf("CONFIG_SHOW_BYTES arm=%s world=%q %q", arm.name, world.name, document)
				documents[arm.name] = document
			}
			if native, paired := documents["Rust"]; paired && native != documents["Go"] {
				t.Errorf("config --json differs:\n Go   %q\n Rust %q", documents["Go"], native)
			}
			// Go alone, from native's source: the order of the top-level
			// members and of "resolved", and an f64 setting's fraction.
			for _, piece := range []string{`{"resolved":{"preambleMode":`, `,"pasteEnterDelayMs":`, `"defaults":{"timeout":`,
				`,"pollInterval":1.0,"captureLines":`, `},"sources":{"preambleMode":`,
				`},"paths":{"global":"<world>/root/config.json","local":"<world>/workspace/` + flavor.WorkspaceFile + `"},"themeError":`} {
				if !strings.Contains(documents["Go"], piece) {
					t.Errorf("Go: no %q in %q", piece, documents["Go"])
				}
			}
			switch world.name {
			case "theme order":
				if want := `"theme":{"working":"green","base":"mono","error":"bright red","accent":"#336699"}}`; !strings.Contains(documents["Go"], want) {
					t.Errorf("Go: no %q in %q", want, documents["Go"])
				}
			case "theme problems":
				if want := `"themeError":{"key":"theme.working","message":`; !strings.Contains(documents["Go"], want) {
					t.Errorf("Go: no %q in %q", want, documents["Go"])
				}
			}
		})
	}
}
