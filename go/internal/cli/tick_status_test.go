package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tick"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestTickStatusReadsClockWithoutOpeningCoreDatabase(t *testing.T) {
	world := t.TempDir()
	root := home.Root{Dir: filepath.Join(world, "isolated")}
	root.Database = filepath.Join(root.Dir, home.DatabaseName)
	t.Setenv("HOME", world)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	t.Setenv("TMT_HOME", filepath.Join(world, "native"))
	t.Setenv(flavor.EnvHome, root.Dir)
	app := systemApplication()
	check := func(state string) tick.ClockStatus {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if code := app.run(t.Context(), []string{"tick", "status", "--json"}, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
			t.Fatalf("tick status exit %d, stdout %q stderr %q", code, &stdout, &stderr)
		}
		var status tick.ClockStatus
		if err := json.Unmarshal(stdout.Bytes(), &status); err != nil || status.SchemaVersion != 1 || status.State != state {
			t.Fatalf("clock status %q, err %v", &stdout, err)
		}
		return status
	}
	if check("stopped").Holder != nil {
		t.Fatal("absent root returned a holder")
	}
	if _, err := os.Stat(root.Dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("status created a root: %v", err)
	}
	lease, err := tick.Acquire(root, "run", "test", nil, uint64(wallClock{}.NowMs()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := lease.Close(); err != nil {
			t.Error(err)
		}
	})
	if status := check("running"); status.Holder == nil || status.Holder.PID != uint32(os.Getpid()) {
		t.Fatalf("wrong clock holder: %+v", status)
	}
	if _, err := os.Stat(root.Database); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("status opened Core storage: %v", err)
	}
}
