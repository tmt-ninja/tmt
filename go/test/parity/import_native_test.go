package parity

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// The native binary writes a root (Rust SQLite: tmt.db and hook-writes.db),
// the isolated tmt-go imports it, and tmt-go then lists the same identities
// native does. The native root is unchanged by the import.
func TestImportNativeReadsARootNativeWrote(t *testing.T) {
	native := nativeExecutable(t)
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	nativeHome, goRoot := filepath.Join(world, "native"), filepath.Join(world, "go")
	for _, name := range []string{"reviewer", "builder"} {
		runNative(t, native, nativeHome, "identity", "create", name, "--json")
	}
	runNative(t, native, nativeHome, "identity", "meta", "set", "team", "infra", "--identity", "reviewer", "--json")
	nativeIdentities := importedIdentityNames(t, runImportCLI(t, native, world, nativeHome, goRoot, "identity", "ls", "--json"))
	if !slices.Equal(nativeIdentities, []string{"builder", "reviewer"}) {
		t.Fatalf("native identities = %v", nativeIdentities)
	}
	before := importRootListing(t, nativeHome)

	isolated := filepath.Join(world, "bin", "tmt-go")
	if out, err := clitest.FixtureBuild(t.Context(), "-o", isolated, "../../cmd/tmt-go").CombinedOutput(); err != nil {
		t.Fatalf("build the isolated tmt-go: %v\n%s", err, out)
	}
	var result struct {
		Source, Destination string
		SchemaVersion       int
		Identities          int
		Store, HookQueue    struct{ Source, Destination string }
	}
	out := runImportCLI(t, isolated, world, nativeHome, goRoot, "import-native", "--json")
	if err := json.Unmarshal(out, &result); err != nil || result.Source != nativeHome || result.Destination != goRoot ||
		result.Identities != 2 || result.Store.Source != filepath.Join(nativeHome, "tmt.db") ||
		result.HookQueue.Source != filepath.Join(nativeHome, "hook-writes.db") ||
		result.Store.Destination != filepath.Join(goRoot, "tmt-go.db") {
		t.Fatalf("import-native: %v\n%s", err, out)
	}
	t.Logf("import-native: %s", out)
	if after := importRootListing(t, nativeHome); after != before {
		t.Fatalf("the native root changed:\nbefore %s\nafter  %s", before, after)
	}
	goIdentities := importedIdentityNames(t, runImportCLI(t, isolated, world, nativeHome, goRoot, "identity", "ls", "--json"))
	if !slices.Equal(goIdentities, nativeIdentities) {
		t.Fatalf("tmt-go lists %v after the import, native %v", goIdentities, nativeIdentities)
	}
	meta := runImportCLI(t, isolated, world, nativeHome, goRoot, "identity", "ls", "--where", "team=infra", "--json")
	if names := importedIdentityNames(t, meta); !slices.Equal(names, []string{"reviewer"}) {
		t.Fatalf("tmt-go metadata filter after the import = %v\n%s", names, meta)
	}
}

func runImportCLI(t *testing.T, executable, world, nativeHome, goRoot string, args ...string) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = world
	cmd.Env = append(tmuxtest.GuardEnv(),
		"PATH=/usr/bin:/bin",
		"HOME="+world,
		"TMT_HOME="+nativeHome,
		"TMT_GO_HOME="+goRoot,
		"XDG_CONFIG_HOME="+filepath.Join(world, ".config"),
	)
	out, err := clitest.Output(cmd)
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", filepath.Base(executable), args, err, out)
	}
	return out
}

func importedIdentityNames(t *testing.T, out []byte) []string {
	t.Helper()
	var listing struct {
		Identities []struct{ Name string }
	}
	if err := json.Unmarshal(out, &listing); err != nil {
		t.Fatalf("identity listing: %v\n%s", err, out)
	}
	var names []string
	for _, identity := range listing.Identities {
		names = append(names, identity.Name)
	}
	slices.Sort(names)
	return names
}

func importRootListing(t *testing.T, dir string) string {
	t.Helper()
	var listing []string
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		relative, _ := filepath.Rel(dir, path)
		listing = append(listing, fmt.Sprintf("%s %v %d %d", relative, info.Mode(), info.Size(), info.ModTime().UnixNano()))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprint(listing)
}
