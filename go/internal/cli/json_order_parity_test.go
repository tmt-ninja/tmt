package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// TestJSONDocumentsKeepNativeMemberOrder compares whole --json documents as
// text for commands whose document Go used to print from a map (sorted keys)
// where native writes a fixed order (serde_json preserve_order). A parser
// sees no difference, so only a byte comparison can hold the order.
//
// Each arm runs in its own world. Masked, because they differ per arm or per
// run and are not what the row is about: the world root, identity UUIDs,
// SHA-256 digests, and the sizes and counts of each arm's own database.
func TestJSONDocumentsKeepNativeMemberOrder(t *testing.T) {
	if flavor.Trial {
		t.Skip("the trial build never creates a store")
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
	uuid := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	digest := regexp.MustCompile(`[0-9a-f]{64}`)
	number := regexp.MustCompile(`:[0-9]+`)
	for _, row := range []struct {
		name    string
		seed    [][]string
		args    []string
		status  int
		sizes   bool     // mask every integer: the arms' databases differ in size
		ordered []string // Go alone: these pieces, in native's order
	}{
		{name: "identity meta set", seed: [][]string{{"identity", "create", "Ada", "--json"}},
			args:    []string{"identity", "meta", "set", "team", "infra", "--identity", "Ada", "--json"},
			ordered: []string{`{"identityId":"<uuid>","key":"team","value":"infra","changed":true}`}},
		{name: "storage", seed: [][]string{{"identity", "create", "Ada", "--json"}},
			args: []string{"storage", "--json"}, sizes: true,
			ordered: []string{`{"dataRoot":`, `,"database":{"path":`, `,"present":true,"bytes":N,"walBytes":N,"pageSize":N,"pageCount":N,"freePages":N,"freeBytes":N,"autoVacuum":`,
				`,"notes":{"path":`, `,"colab":{"path":`, `,"compaction":{"pending":`, `,"command":`}},
	} {
		t.Run(row.name, func(t *testing.T) {
			documents := map[string]string{}
			for _, arm := range arms {
				world, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				root := filepath.Join(world, "root")
				if err := os.Mkdir(filepath.Join(world, "home"), 0700); err != nil {
					t.Fatal(err)
				}
				env := []string{"HOME=" + filepath.Join(world, "home"), "XDG_CONFIG_HOME=" + filepath.Join(world, "xdg"),
					"TMT_HOME=" + filepath.Join(world, "unused-native"), "TMT_GO_HOME=" + filepath.Join(world, "unused-go"),
					arm.rootKey + "=" + root, "PATH=" + clitest.ToolPath, "NO_COLOR=1", "LC_ALL=C"}
				run := func(args []string, want int) string {
					t.Helper()
					result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
						Path: arm.executable, Args: args, Dir: world, Env: env, Timeout: 30 * time.Second, MaxOut: 256 << 10,
					})
					if err != nil || result.Truncated || result.ExitCode != want {
						t.Fatalf("%s %q: %v, exit %d, stdout %q stderr %q", arm.name, args, err, result.ExitCode, result.Stdout, result.Stderr)
					}
					return string(result.Stdout)
				}
				for _, seed := range row.seed {
					run(seed, 0)
				}
				document := strings.ReplaceAll(run(row.args, row.status), world, "<world>")
				document = digest.ReplaceAllString(uuid.ReplaceAllString(document, "<uuid>"), "<sha256>")
				if row.sizes {
					document = number.ReplaceAllString(document, ":N")
				}
				t.Logf("JSON_MEMBER_ORDER arm=%s command=%q %q", arm.name, row.name, document)
				documents[arm.name] = document
			}
			if native, paired := documents["Rust"]; paired && native != documents["Go"] {
				t.Errorf("%s --json differs:\n Go   %q\n Rust %q", row.name, documents["Go"], native)
			}
			at := 0
			for _, piece := range row.ordered {
				next := strings.Index(documents["Go"][at:], piece)
				if next < 0 {
					t.Fatalf("Go: no %q after offset %d in %q", piece, at, documents["Go"])
				}
				at += next + len(piece)
			}
		})
	}
}
