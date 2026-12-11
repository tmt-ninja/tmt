package tick

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func privateTimerPlan(t *testing.T, platform string) TimerPlan {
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

func TestUserTimerLiteralPreviewAndManagerOrder(t *testing.T) {
	for _, platform := range []string{"launchd", "systemd"} {
		t.Run(platform, func(t *testing.T) {
			plan := privateTimerPlan(t, platform)
			preview := plan.Preview()
			if preview.Scope != "user" || preview.IdleAlerts || !preview.RequiresConsent ||
				!slices.Equal(preview.Command, []string{plan.manifest.Executable, "tick", "--json"}) {
				t.Fatalf("preview = %+v", preview)
			}
			for _, path := range []string{plan.manifest.Root, plan.manifest.Directory} {
				if _, err := os.Lstat(path); !os.IsNotExist(err) {
					t.Fatalf("preview touched %q: %v", path, err)
				}
			}
			body := preview.Files[0].Contents
			if platform == "launchd" {
				if !strings.Contains(body, "%$&amp;&quot;") || !strings.Contains(body, "<key>StartCalendarInterval</key><dict/>") ||
					strings.Contains(body, "KeepAlive") {
					t.Fatalf("plist was not literal and finite: %s", body)
				}
			} else if !strings.Contains(body, `ExecStart=:"`) || !strings.Contains(body, `%%$&\"`) ||
				!strings.Contains(body, "KillMode=mixed") || !strings.Contains(preview.Files[1].Contents, "Persistent=false") {
				t.Fatalf("systemd plan was not literal and finite: %s", body)
			}
			fake := &fakeTimerManager{t: t}
			installed, err := plan.Apply(t.Context(), true, fake.run)
			if err != nil || !installed.Complete || installed.Action != "timer.install" {
				t.Fatalf("install = %+v, %v", installed, err)
			}
			for _, file := range preview.Files {
				data, err := os.ReadFile(file.Path)
				if err != nil || string(data) != file.Contents {
					t.Fatalf("installed file %s: %v", file.Path, err)
				}
				info, err := os.Lstat(file.Path)
				if err != nil || info.Mode().Perm() != 0600 {
					t.Fatalf("installed mode %s: %v, %v", file.Path, info, err)
				}
			}
			status, err := plan.Status(t.Context(), fake.run)
			if err != nil || status.ManagerState != "registered" || status.Files != "owned" ||
				status.Installed == nil || !reflect.DeepEqual(*status.Installed, preview) {
				t.Fatalf("status = %+v, %v", status, err)
			}
			retained, err := plan.ForRemoval()
			if err != nil {
				t.Fatal(err)
			}
			removed, err := retained.Apply(t.Context(), false, fake.run)
			if err != nil || !removed.Complete || removed.Action != "timer.remove" {
				t.Fatalf("remove = %+v, %v", removed, err)
			}
			for _, file := range preview.Files {
				if _, err := os.Lstat(file.Path); !os.IsNotExist(err) {
					t.Fatalf("removal left %s: %v", file.Path, err)
				}
			}
			want := [][]string{
				{"/bin/launchctl", "bootstrap", plan.guiDomain(), plan.files[0].Path},
				{"/bin/launchctl", "print", plan.guiLabel()},
				{"/bin/launchctl", "bootout", plan.guiLabel()},
			}
			if platform == "systemd" {
				want = [][]string{
					{"systemctl", "--user", "daemon-reload"},
					{"systemctl", "--user", "enable", "--now", plan.label + ".timer"},
					{"systemctl", "--user", "is-active", plan.label + ".timer"},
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

func TestUserTimerFencesOwnershipAndUncertainManager(t *testing.T) {
	plan := privateTimerPlan(t, "systemd")
	ctx := t.Context()
	fake := &fakeTimerManager{t: t, failAt: 2}
	if _, err := plan.Apply(ctx, true, fake.run); err == nil || len(fake.calls) != 2 {
		t.Fatalf("registration refusal: calls %v, err %v", fake.calls, err)
	}
	retained, err := plan.ForRemoval()
	if err != nil {
		t.Fatalf("uncertain registration lost the owned plan: %v", err)
	}
	fake.calls, fake.failAt = nil, 1
	if _, err := retained.Apply(ctx, false, fake.run); err == nil || len(fake.calls) != 1 {
		t.Fatalf("ordered stop refusal: calls %v, err %v", fake.calls, err)
	}
	for _, file := range plan.files {
		if data, err := os.ReadFile(file.Path); err != nil || string(data) != file.Contents {
			t.Fatalf("failed stop changed %s: %v", file.Path, err)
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
	if _, err := retained.Apply(ctx, false, fake.run); err == nil || len(fake.calls) != 0 {
		t.Fatalf("competing mutation: calls %v, err %v", fake.calls, err)
	}
	lock.Close()
	service := plan.files[0]
	replacement := "keep this edited unit"
	fake.onNext = func() {
		if err := os.WriteFile(service.Path, []byte(replacement), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := retained.Apply(ctx, false, fake.run); err == nil || len(fake.calls) != 2 {
		t.Fatalf("post-stop drift: calls %v, err %v", fake.calls, err)
	}
	if data, err := os.ReadFile(service.Path); err != nil || string(data) != replacement {
		t.Fatalf("edited file was lost: %q, %v", data, err)
	}
	if err := os.Remove(service.Path); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "kept")
	if err := os.WriteFile(outside, []byte(replacement), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, service.Path); err != nil {
		t.Fatal(err)
	}
	fake.calls = nil
	if _, err := retained.Apply(ctx, false, fake.run); err == nil || len(fake.calls) != 0 {
		t.Fatalf("symlink must refuse before manager: calls %v, err %v", fake.calls, err)
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != replacement {
		t.Fatalf("symlink target changed: %q, %v", data, err)
	}
}

func TestTickTimerPreviewMatchesNative(t *testing.T) {
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		t.Skip("set TMT_GO_PARITY_NATIVE to a rebuilt native tmt")
	}
	world := t.TempDir()
	root := home.Root{Dir: filepath.Join(world, "state %$&")}
	config := filepath.Join(world, "config")
	env := append(tmuxtest.GuardEnv(), "HOME="+world, "XDG_CONFIG_HOME="+config, "TMT_HOME="+root.Dir, "PATH=/usr/bin:/bin")
	values := map[string]string{"PATH": "/usr/bin:/bin", "XDG_CONFIG_HOME": config}
	lookup := func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	}
	plan, err := DiscoverTimer(root, native, world, lookup)
	if err != nil {
		t.Fatal(err)
	}
	// Preview is read-only in both executables. No status, install or remove
	// command runs against a real service manager.
	result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{Path: native, Args: []string{"tick", "timer", "preview", "--json"},
		Env: env, Timeout: 10 * time.Second, MaxOut: 256 << 10})
	var report TimerPreview
	if err != nil || result.ExitCode != 0 || json.Unmarshal(result.Stdout, &report) != nil {
		t.Fatalf("native preview = %d %s %s (%v)", result.ExitCode, result.Stdout, result.Stderr, err)
	}
	want := plan.Preview()
	if flavor.EnvHome != "TMT_HOME" {
		for i := range report.Files {
			report.Files[i].Contents = strings.ReplaceAll(report.Files[i].Contents, "TMT_HOME", flavor.EnvHome)
		}
	}
	if !reflect.DeepEqual(report, want) {
		t.Fatalf("native preview = %+v\nGo preview = %+v", report, want)
	}
	for _, path := range []string{root.Dir, plan.manifest.Directory} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("preview created %s: %v", path, err)
		}
	}
}
