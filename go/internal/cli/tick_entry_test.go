package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tick"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestTickCompetingClockLeavesHolderAndCoreDatabaseUntouched(t *testing.T) {
	world := t.TempDir()
	root := home.Root{Dir: filepath.Join(world, "isolated")}
	root.Database = filepath.Join(root.Dir, home.DatabaseName)
	t.Setenv("HOME", world)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	t.Setenv("TMT_HOME", filepath.Join(world, "native"))
	t.Setenv(flavor.EnvHome, root.Dir)
	app := systemApplication()
	invoke := func(status int, args ...string) []byte {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if got := app.run(t.Context(), args, &stdout, &stderr); got != status || stderr.Len() != 0 {
			t.Fatalf("%v exit %d, stdout %q stderr %q", args, got, &stdout, &stderr)
		}
		return stdout.Bytes()
	}
	checkStatus := func(state string) tick.ClockStatus {
		t.Helper()
		body := invoke(0, "tick", "status", "--json")
		var status tick.ClockStatus
		if err := json.Unmarshal(body, &status); err != nil || status.SchemaVersion != 1 || status.State != state {
			t.Fatalf("clock status %s, err %v", body, err)
		}
		return status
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
	holder := checkStatus("running").Holder
	if holder == nil || holder.PID != uint32(os.Getpid()) {
		t.Fatalf("wrong clock holder: %+v", holder)
	}
	for _, args := range [][]string{{"tick", "--json"}, {"tick", "run", "--json"}} {
		body := invoke(5, args...)
		var failure struct {
			Error struct{ Code string }
		}
		if err := json.Unmarshal(body, &failure); err != nil || failure.Error.Code != "TICK_CLOCK_RUNNING" {
			t.Fatalf("competing clock %v: %s, %v", args, body, err)
		}
	}
	if current := checkStatus("running").Holder; current == nil || current.Token != holder.Token {
		t.Fatalf("competing invocation changed the clock holder: %+v", current)
	}
	if _, err := os.Stat(root.Database); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("competing clock opened Core storage: %v", err)
	}
}

func TestTickTimerCLIPreviewAndExplicitConsentAreReadOnly(t *testing.T) {
	root := filepath.Join(t.TempDir(), "absent")
	t.Setenv(flavor.EnvHome, root)
	app := systemApplication()
	app.timerManager = func(context.Context, string, []string) error {
		t.Fatal("preview or unapproved install called a manager")
		return nil
	}
	for _, sample := range []struct {
		action string
		status int
		key    string
	}{
		{"preview", 0, `"action":"timer.preview"`}, {"install", 1, `"code":"TICK_TIMER_CONSENT_REQUIRED"`},
	} {
		var stdout, stderr bytes.Buffer
		status := app.run(t.Context(), []string{"tick", "timer", sample.action, "--json"}, &stdout, &stderr)
		if status != sample.status || !strings.Contains(stdout.String(), sample.key) {
			t.Fatalf("timer %s: exit %d out %s err %s", sample.action, status, stdout.Bytes(), stderr.Bytes())
		}
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("timer preview or consent refusal provisioned storage: %v", err)
	}
}
