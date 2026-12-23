package install

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/userstate"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// The user's records of a data directory go with it, and only with it.
func TestUninstallDeletesTheRecordsOfDeletedData(t *testing.T) {
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (uninstall): they write provider or installation state, so they run only in GitHub Actions")
	}
	world := t.TempDir()
	t.Setenv("HOME", world)
	t.Setenv("XDG_STATE_HOME", filepath.Join(world, "state"))
	data := home.Root{Dir: filepath.Join(world, "data", flavor.Binary)}
	other := home.Root{Dir: filepath.Join(world, "other", flavor.Binary)}
	for _, root := range []home.Root{data, other} {
		if err := errors.Join(os.MkdirAll(root.Dir, 0700), userstate.Write(root, "note", "text")); err != nil {
			t.Fatal(err)
		}
	}
	recorded := func(root home.Root) bool {
		t.Helper()
		var text string
		found, err := userstate.Read(root, "note", &text)
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	for _, purge := range []bool{false, true} {
		info, err := os.Lstat(data.Dir)
		if err != nil {
			t.Fatal(err)
		}
		// Only the data step: no provider, launcher or skill takes part.
		plan := NativeUninstallPlan{Data: data.Dir, root: data}
		if purge {
			plan.dataInfo, plan.dataTarget = info, data.Dir
		}
		result, err := plan.Apply(t.Context())
		if err != nil || result.Deleted != purge {
			t.Fatalf("purge %t = %+v, %v", purge, result, err)
		}
		if recorded(data) == purge || !recorded(other) {
			t.Fatalf("purge %t: records of the data %t, of other data %t", purge, recorded(data), recorded(other))
		}
		if purge && (len(result.Removed) != 2 || !slices.Contains(result.Removed, data.Dir)) {
			t.Fatalf("removed = %v", result.Removed)
		}
	}
}
