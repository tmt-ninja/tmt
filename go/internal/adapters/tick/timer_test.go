package tick

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func privateTimerPlan(t *testing.T, platform string) timerPlan {
	t.Helper()
	root := t.TempDir()
	p, err := makeTimerPlan(timerManifest{Version: 1, Platform: platform, UID: os.Geteuid(),
		Root: filepath.Join(root, "data %$&"), Home: filepath.Join(root, "user home"),
		Directory: filepath.Join(root, "units"), Executable: filepath.Join(root, `bin/tmt %$&"`),
		Path: "/scratch bin $x%:/usr/bin"})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

type fakeTimerManager struct {
	t      *testing.T
	calls  [][]string
	failAt int
	onNext func()
}

func (m *fakeTimerManager) run(ctx context.Context, program string, args []string) error {
	m.t.Helper()
	deadline, ok := ctx.Deadline()
	if !ok || ctx.Err() != nil || time.Until(deadline) > timerManagerBudget {
		m.t.Fatalf("invalid manager deadline: %s (%v)", deadline, ctx.Err())
	}
	m.calls = append(m.calls, append([]string{program}, args...))
	if edit := m.onNext; edit != nil {
		m.onNext = nil
		edit()
	}
	if m.failAt == len(m.calls) {
		return errors.New("fake manager refused")
	}
	return nil
}

// installOldTimer leaves the files as an earlier release wrote them.
func installOldTimer(t *testing.T, plan timerPlan) {
	t.Helper()
	if err := os.MkdirAll(plan.manifest.Directory, 0700); err != nil {
		t.Fatal(err)
	}
	for _, file := range plan.files {
		if err := os.WriteFile(file.Path, []byte(file.Contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

// otherReader is the plan that a later release makes for the same root.
func otherReader(t *testing.T, plan timerPlan) timerPlan {
	t.Helper()
	m := plan.manifest
	m.Executable, m.Path = filepath.Join(m.Home, "tmt"), ""
	reader, err := makeTimerPlan(m)
	if err != nil {
		t.Fatal(err)
	}
	return reader
}

func TestOldTimerIsRemovedOnce(t *testing.T) {
	for _, platform := range []string{"launchd", "systemd"} {
		t.Run(platform, func(t *testing.T) {
			plan := privateTimerPlan(t, platform)
			reader := otherReader(t, plan)
			fake := &fakeTimerManager{t: t}
			if path, err := reader.remove(t.Context(), fake.run); path != "" || err != nil || len(fake.calls) != 0 {
				t.Fatalf("without a timer: %q, %v, calls %v", path, err, fake.calls)
			}
			if _, err := os.Lstat(plan.manifest.Root); !os.IsNotExist(err) {
				t.Fatalf("a look for a timer created state: %v", err)
			}
			installOldTimer(t, plan)
			if path, err := reader.remove(t.Context(), fake.run); path != plan.files[0].Path || err != nil {
				t.Fatalf("remove = %q, %v", path, err)
			}
			for _, file := range plan.files {
				if _, err := os.Lstat(file.Path); !os.IsNotExist(err) {
					t.Fatalf("removal left %s: %v", file.Path, err)
				}
			}
			want := [][]string{{"/bin/launchctl", "bootout", plan.guiLabel()}}
			if platform == "systemd" {
				want = [][]string{
					{"systemctl", "--user", "disable", "--now", plan.label + ".timer"},
					{"systemctl", "--user", "stop", plan.label + ".service"},
					{"systemctl", "--user", "daemon-reload"},
				}
			}
			if !reflect.DeepEqual(fake.calls, want) {
				t.Fatalf("manager calls = %v, want %v", fake.calls, want)
			}
		})
	}
}

func TestOldTimerThatIsNotCertainStays(t *testing.T) {
	plan := privateTimerPlan(t, "systemd")
	ctx := t.Context()
	installOldTimer(t, plan)
	fake := &fakeTimerManager{t: t, failAt: 1}
	if _, err := plan.remove(ctx, fake.run); err == nil || len(fake.calls) != 1 {
		t.Fatalf("refused stop: calls %v, err %v", fake.calls, err)
	}
	for _, file := range plan.files {
		if data, err := os.ReadFile(file.Path); err != nil || string(data) != file.Contents {
			t.Fatalf("a refused stop changed %s: %v", file.Path, err)
		}
	}
	lock, err := os.Open(filepath.Join(plan.manifest.Root, "tick", "timer.lock"))
	if err != nil {
		t.Fatal(err)
	}
	locked, err := sys.TryLockExclusive(lock)
	if err != nil || !locked {
		t.Fatalf("lock fixture = %t, %v", locked, err)
	}
	fake.calls, fake.failAt = nil, 0
	if _, err := plan.remove(ctx, fake.run); err == nil || len(fake.calls) != 0 {
		t.Fatalf("competing removal: calls %v, err %v", fake.calls, err)
	}
	lock.Close()
	service := plan.files[0]
	const replacement = "keep this edited unit"
	fake.onNext = func() {
		if err := os.WriteFile(service.Path, []byte(replacement), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := plan.remove(ctx, fake.run); err == nil || len(fake.calls) != 2 {
		t.Fatalf("edit after the stop: calls %v, err %v", fake.calls, err)
	}
	fake.calls = nil
	if path, err := plan.remove(ctx, fake.run); path != service.Path || err == nil || len(fake.calls) != 0 {
		t.Fatalf("edited file = %q, calls %v, err %v", path, fake.calls, err)
	}
	if data, err := os.ReadFile(service.Path); err != nil || string(data) != replacement {
		t.Fatalf("edited file was lost: %q, %v", data, err)
	}
	outside := filepath.Join(t.TempDir(), "kept")
	if err := errors.Join(os.Remove(service.Path), os.WriteFile(outside, []byte(replacement), 0600), os.Symlink(outside, service.Path)); err != nil {
		t.Fatal(err)
	}
	if _, err := plan.remove(ctx, fake.run); err == nil || len(fake.calls) != 0 {
		t.Fatalf("a link reached the manager: calls %v, err %v", fake.calls, err)
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != replacement {
		t.Fatalf("link target changed: %q, %v", data, err)
	}
}
