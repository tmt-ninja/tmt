package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/config"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native adapters/src/workspace/tests.rs:285
// disabled_capture_performs_no_host_work_and_preserves_opaque_config, its
// config half: setting workspace.snapshotEnabled keeps a member the
// program does not know and the other workspace setting as they were.
func TestConfigSetKeepsOpaqueMembersAndTheOtherWorkspaceSetting(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}
	if err := os.WriteFile(root.Config, []byte(`{"custom":{"kept":7},"workspace":{"snapshotEnabled":false,"snapshotIntervalMs":0}}`), 0600); err != nil {
		t.Fatal(err)
	}
	files, err := config.Resolve(root, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if report := setConfig(t.Context(), files, "workspace.snapshotEnabled", "true", true); report.ExitStatus() != 0 {
		t.Fatalf("config set = %+v", report)
	}
	body, err := os.ReadFile(root.Config)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Custom    struct{ Kept *int }
		Workspace struct {
			SnapshotEnabled    *bool
			SnapshotIntervalMs *int
		}
	}
	if err := json.Unmarshal(body, &document); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	if document.Custom.Kept == nil || *document.Custom.Kept != 7 ||
		document.Workspace.SnapshotIntervalMs == nil || *document.Workspace.SnapshotIntervalMs != 0 ||
		document.Workspace.SnapshotEnabled == nil || !*document.Workspace.SnapshotEnabled {
		t.Fatalf("after config set the file is %s; want custom.kept 7, snapshotIntervalMs 0, snapshotEnabled true", body)
	}
}
