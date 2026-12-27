//go:build darwin || linux

package cli

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tick"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// installFixture puts the built binary in the layout of a real installation.
// Only an installation may start a clock by itself.
func installFixture(t *testing.T, prefix string) string {
	t.Helper()
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	const id = "44444444-4444-4444-8444-444444444444"
	library := filepath.Join(prefix, "lib", flavor.Binary)
	directory := filepath.Join(library, "releases", id)
	bin := filepath.Join(prefix, "bin")
	for _, dir := range []string{directory, bin} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	buildPrivateFixture(t, t.Context(), filepath.Join(directory, flavor.Binary), "../../cmd/tmt")
	digests := map[string]string{}
	for _, name := range []string{flavor.Binary, "LICENSE", "NATIVE-INSTALL.md", "THIRD-PARTY-NOTICES.txt"} {
		path := filepath.Join(directory, name)
		if name != flavor.Binary {
			if err := os.WriteFile(path, []byte("fixture "+name), 0644); err != nil {
				t.Fatal(err)
			}
		}
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		digests[name] = fmt.Sprintf("%x", sha256.Sum256(body))
	}
	receipt, err := json.Marshal(map[string]any{
		"schema_version": 1, "release_id": id, "prefix": prefix, "version": "1.2.3-alpha.4", "channel": "alpha",
		"pinned_version": nil, "archive": "tmt-cli-" + target + ".tar.gz", "archive_sha256": strings.Repeat("0", 64),
		"target": target, "file_sha256": digests, "source": "local-archive",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "receipt.json"), receipt, 0600); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(bin, flavor.Binary)
	if err := os.Symlink(filepath.Join("releases", id), filepath.Join(library, "current")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "lib", flavor.Binary, "current", flavor.Binary), launcher); err != nil {
		t.Fatal(err)
	}
	return launcher
}

type serviceWorld struct {
	*testing.T
	ctx      context.Context
	launcher string
	root     home.Root
	env      []string
}

func newServiceWorld(t *testing.T) *serviceWorld {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	t.Cleanup(cancel)
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &serviceWorld{T: t, ctx: ctx, root: storagetest.Seed(t, filepath.Join(world, "state"))}
	w.launcher = installFixture(t, filepath.Join(world, "prefix"))
	w.env = append(slices.DeleteFunc(privateTickEnv(world, w.root.Dir), func(entry string) bool { return strings.HasPrefix(entry, "PATH=") }),
		"PATH="+filepath.Dir(w.launcher)+":/usr/bin:/bin")
	// No test may leave a clock behind.
	t.Cleanup(func() {
		if err := tick.StopService(w.root, uint64(time.Now().UnixMilli())); err != nil {
			t.Error(err)
		}
		for deadline := time.Now().Add(25 * time.Second); len(w.processes()) != 0; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				for _, pid := range w.processes() {
					if child, err := os.FindProcess(pid); err == nil {
						_ = child.Kill()
					}
				}
				t.Error("a background clock outlived its test")
				return
			}
		}
	})
	return w
}

// inspectHost runs a read-only system tool.
func inspectHost(t *testing.T, path string, args ...string) string {
	t.Helper()
	result, err := process.Runner{}.Run(context.WithoutCancel(t.Context()), ports.ProcessSpec{Path: path, Args: args,
		Env: []string{"LC_ALL=C"}, Timeout: 10 * time.Second, MaxOut: 4 << 20})
	if err != nil || result.ExitCode != 0 || result.Truncated {
		t.Fatalf("%s: status %d, %v", path, result.ExitCode, err)
	}
	return string(result.Stdout)
}

// processes lists the clocks that run this world's own binary.
func (w *serviceWorld) processes() []int {
	w.Helper()
	out := inspectHost(w.T, "/bin/ps", "-axww", "-o", "pid=,command=")
	var pids []int
	for line := range strings.Lines(out) {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[1] == w.launcher && fields[2] == tick.BackgroundCommand {
			pid, err := strconv.Atoi(fields[0])
			if err != nil {
				w.Fatal(err)
			}
			pids = append(pids, pid)
		}
	}
	return pids
}

func (w *serviceWorld) run(input string, env []string, args ...string) ports.Bounded {
	w.Helper()
	result, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: w.launcher, Args: args, Env: append(slices.Clone(w.env), env...),
		Stdin: []byte(input), Timeout: 15 * time.Second, MaxOut: 256 << 10})
	if err != nil || result.Truncated {
		w.Fatalf("%v: %+v, %v", args, result, err)
	}
	return result
}

func (w *serviceWorld) service(verb string) tick.ServiceStatus {
	w.Helper()
	result := w.run("", nil, "service", verb, "--json")
	var status tick.ServiceStatus
	if err := json.Unmarshal(result.Stdout, &status); err != nil || status.State == "" {
		w.Fatalf("service %s = %d %s%s", verb, result.ExitCode, result.Stdout, result.Stderr)
	}
	return status
}

func (w *serviceWorld) waitFor(state string) tick.ServiceStatus {
	w.Helper()
	// A stop may take 20 seconds.
	for deadline := time.Now().Add(25 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		status := w.service("status")
		if status.State == state {
			return status
		}
		if time.Now().After(deadline) {
			record, err := tick.ReadService(w.root)
			w.Fatalf("waiting for %s: %+v, last error %+v; record %+v, %v", state, status, status.LastError, record, err)
		}
	}
}

const ensureRequest = `{"version":1,"operation":"service.ensure","input":{}}`

// automaticStarts uses every path that may start a clock without a person's
// request, each as if no start had been tried before.
func (w *serviceWorld) automaticStarts() {
	w.Helper()
	for name, start := range map[string]func() ports.Bounded{
		"board":        func() ports.Bounded { return w.run(ensureRequest, nil, "api") },
		"session hook": func() ports.Bounded { return w.run("{}", nil, "__hook", "claude") },
		"duty": func() ports.Bounded {
			return w.run(`{"version":1,"operation":"service.duty","input":{"name":"idle-scan","active":true}}`, nil, "api")
		},
	} {
		if _, err := tick.ChangeService(w.root, func(r *tick.ServiceRecord) bool { r.AttemptAtMs = nil; return true }); err != nil {
			w.Fatal(err)
		}
		if result := start(); name != "session hook" && result.ExitCode != 0 {
			w.Fatalf("%s: %+v", name, result)
		}
	}
}

func (w *serviceWorld) requireNoClock(step string) {
	w.Helper()
	// A clock that was started by mistake needs a moment to show itself.
	time.Sleep(300 * time.Millisecond)
	if pids := w.processes(); len(pids) != 0 {
		w.Fatalf("%s: clocks %v run", step, pids)
	}
}

func (w *serviceWorld) addJob() {
	w.Helper()
	store, err := storage.Open(w.ctx, w.root)
	if err != nil {
		w.Fatal(err)
	}
	defer store.Close()
	owner := core.Identity{ID: "22222222-2222-4222-8222-222222222222", Name: "Owner", CanonicalName: "owner", Lifetime: core.LifetimeSaved}
	if err := store.Write(w.ctx, func(tx ports.StoreTx) error { return tx.Identities().Insert(owner, hookNowMs()) }); err != nil {
		w.Fatal(err)
	}
	fence, err := store.ReadJobWriteFence(w.ctx, core.OrchJobWriteQuery{})
	if err != nil {
		w.Fatal(err)
	}
	if added, err := store.ApplyJobWrite(w.ctx, core.OrchJobWrite{Actor: &core.JobActor{RecordedUser: true}, Expected: fence, Definition: &core.OrchJobDefinition{
		OwnerID: &owner.ID, Message: "hourly", Schedule: core.OrchJobSchedule{Kind: core.OrchJobEvery, Zone: "UTC", Seconds: 3600,
			AnchorMs: time.Now().Add(-30 * time.Minute).UnixMilli()}, // no test is near a run by itself
	}}); err != nil || added.Job == nil {
		w.Fatalf("job fixture %+v, %v", added, err)
	}
}

func TestBackgroundClockStartsOnceAndStaysStopped(t *testing.T) {
	w := newServiceWorld(t)
	if result := w.run("", nil, "config", "set", "service.mode", "manual", "--global"); result.ExitCode != 0 {
		t.Fatalf("manual mode: %+v", result)
	}
	w.addJob()
	w.automaticStarts()
	w.requireNoClock("manual mode")
	if status := w.service("status"); status.State != "stopped" || !status.Scheduled || status.Mode != tick.ServiceManual {
		t.Fatalf("manual mode = %+v", status)
	}

	if result := w.run("", nil, "config", "set", "service.mode", "auto", "--global"); result.ExitCode != 0 {
		t.Fatalf("automatic mode: %+v", result)
	}
	if result := w.run(ensureRequest, []string{"CODEX_SANDBOX=seatbelt"}, "api"); result.ExitCode != 0 {
		t.Fatalf("ensure in a sandbox: %+v", result)
	}
	w.requireNoClock("sandbox")
	if result := w.run("", []string{"CODEX_SANDBOX=seatbelt"}, "service", "start", "--json"); result.ExitCode != 1 || !strings.Contains(string(result.Stdout), "SERVICE_SANDBOXED") {
		t.Fatalf("start in a sandbox: %+v", result)
	}

	var starts sync.WaitGroup
	for range 10 {
		starts.Go(func() {
			if result, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: w.launcher, Args: []string{"api"}, Env: w.env,
				Stdin: []byte(ensureRequest), Timeout: 15 * time.Second, MaxOut: 64 << 10}); err != nil || result.ExitCode != 0 {
				t.Errorf("ensure: %+v, %v", result, err)
			}
		})
	}
	starts.Wait()
	status := w.waitFor("running")
	if pids := w.processes(); len(pids) != 1 || uint32(pids[0]) != status.Holder.PID || status.Holder.Kind != "background" {
		t.Fatalf("clocks %v, holder %+v", pids, status.Holder)
	}
	requireNoNetwork(t, int(status.Holder.PID))

	if stopped := w.service("stop"); stopped.StoppedAtMs == nil {
		t.Fatalf("stop = %+v", stopped)
	}
	w.waitFor("stopped_by_user")
	w.automaticStarts()
	w.requireNoClock("after a stop")
	if status := w.service("status"); status.State != "stopped_by_user" || status.LastError != nil ||
		!strings.Contains(status.Hint, "do not start it") || !strings.Contains(status.Hint, flavor.Binary+" service start") {
		t.Fatalf("after a stop = %+v", status)
	}

	if status := w.service("start"); status.State != "running" || status.Holder.Kind != "background" || status.StoppedAtMs != nil || status.Hint != "" {
		t.Fatalf("start = %+v", status)
	}
	if again := w.service("start"); again.State != "running" || len(w.processes()) != 1 {
		t.Fatalf("second start = %+v, clocks %v", again, w.processes())
	}

	// The end of an installation is not a person's stop.
	endClockForUninstall(w.root)
	if status := w.service("status"); status.State != "stopped" || status.StoppedAtMs != nil {
		t.Fatalf("after an uninstall = %+v", status)
	}
}

// change edits the clock's record and forgets the last attempt.
func (w *serviceWorld) change(edit func(*tick.ServiceRecord)) {
	w.Helper()
	if _, err := tick.ChangeService(w.root, func(r *tick.ServiceRecord) bool { r.AttemptAtMs = nil; edit(r); return true }); err != nil {
		w.Fatal(err)
	}
}

// messages counts what the jobs of this world sent.
func (w *serviceWorld) messages() int {
	w.Helper()
	var jobs struct {
		Jobs []struct {
			RecentRuns []json.RawMessage `json:"recentRuns"`
		} `json:"jobs"`
	}
	result := w.run("", nil, "orch", "job", "ls", "--json")
	if err := json.Unmarshal(result.Stdout, &jobs); err != nil || len(jobs.Jobs) != 1 {
		w.Fatalf("jobs = %s, %v", result.Stdout, err)
	}
	return len(jobs.Jobs[0].RecentRuns)
}

func TestACrashedOrHungClockComesBackAndRunsAMissedJobOnce(t *testing.T) {
	w := newServiceWorld(t)
	w.addJob()
	ensure := func() {
		t.Helper()
		if result := w.run(ensureRequest, nil, "api"); result.ExitCode != 0 {
			t.Fatalf("ensure: %+v", result)
		}
	}
	signal := func(name string, pid uint32) {
		t.Helper()
		inspectHost(t, "/bin/kill", "-"+name, strconv.Itoa(int(pid)))
	}
	// hang stops the clock while the test holds the lock of its record. A clock
	// that hangs with that lock is TestAStartReplacesAClockThatHangsInItsRecord.
	hang := func(pid uint32) {
		t.Helper()
		if _, err := tick.ChangeService(w.root, func(*tick.ServiceRecord) bool { signal("STOP", pid); return false }); err != nil {
			t.Fatal(err)
		}
	}
	ensure()
	first := w.waitFor("running")
	if first.EndedAtMs != nil || first.Holder.LeaseExpired {
		t.Fatalf("a running clock = %+v", first)
	}

	// The job was made long ago, and the clock is gone since two hours.
	signal("KILL", first.Holder.PID)
	gone := w.waitFor("stopped")
	if gone.EndedAtMs == nil || *gone.EndedAtMs < first.Holder.StartedAtMs {
		t.Fatalf("after a crash = %+v", gone)
	}
	long := *gone.EndedAtMs - 2*3_600_000
	w.shiftClock(2 * 3_600_000)
	w.oldJobs()
	w.change(func(*tick.ServiceRecord) {})
	if status := w.service("status"); status.EndedAtMs == nil || *status.EndedAtMs > long+60_000 {
		t.Fatalf("the fixture did not move the end: %+v", status)
	}
	ensure()
	second := w.waitFor("running")
	for deadline := time.Now().Add(20 * time.Second); w.messages() == 0; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the missed job did not run")
		}
	}

	// A stopped process keeps its lock, as a hung one does.
	hang(second.Holder.PID)
	w.shiftClock(60_000)
	if status := w.service("status"); status.State != "unconfirmed" || !status.Holder.LeaseExpired {
		t.Fatalf("a hang = %+v", status)
	}
	w.change(func(*tick.ServiceRecord) {})
	ensure() // the first look
	if pids := w.processes(); len(pids) != 1 || uint32(pids[0]) != second.Holder.PID {
		t.Fatalf("replaced at the first look: %v", pids)
	}
	w.change(func(r *tick.ServiceRecord) {
		if r.Hang == nil {
			t.Fatal("the first look was not recorded")
		}
		r.Hang.SeenAwakeMs -= 60_000
	})
	ensure()
	third := w.waitFor("running")
	if pids := w.processes(); len(pids) != 1 || uint32(pids[0]) != third.Holder.PID || third.Holder.PID == second.Holder.PID {
		t.Fatalf("after a hang: clocks %v, %+v", pids, third.Holder)
	}
	if got := w.messages(); got != 1 {
		t.Fatalf("the missed job ran %d times", got)
	}

	// A person's start does not wait.
	hang(third.Holder.PID)
	w.shiftClock(60_000)
	if status := w.service("start"); status.State != "running" || status.Holder.PID == third.Holder.PID || len(w.processes()) != 1 {
		t.Fatalf("start against a hang = %+v, clocks %v", status, w.processes())
	}
}

// oldJobs makes the jobs older than the last change on record.
func (w *serviceWorld) oldJobs() {
	w.Helper()
	db, err := sql.Open("sqlite", "file:"+w.root.Database+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		w.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(w.ctx, "UPDATE orchestration_jobs SET changed_ms=NULL"); err != nil {
		w.Fatal(err)
	}
}

// shiftClock makes the clock that is gone or stands still look older.
func (w *serviceWorld) shiftClock(by uint64) {
	w.Helper()
	path := filepath.Join(w.root.Dir, "tick", "clock.json")
	body, err := os.ReadFile(path)
	if err != nil {
		w.Fatal(err)
	}
	var holder tick.Holder
	if err := json.Unmarshal(body, &holder); err != nil {
		w.Fatal(err)
	}
	holder.StartedAtMs, holder.HeartbeatAtMs, holder.ExpiresAtMs = holder.StartedAtMs-by, holder.HeartbeatAtMs-by, holder.ExpiresAtMs-by
	if body, err = json.Marshal(holder); err != nil {
		w.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0600); err != nil {
		w.Fatal(err)
	}
}

// The clock may be about to end without work while the job is written.
func TestAJobWriteEndsTheRestOfTheClock(t *testing.T) {
	w := newServiceWorld(t)
	w.addJob()
	write := func(action string) {
		t.Helper()
		if result := w.run("", nil, "orch", "job", action, "j1", "--identity", "Owner", "--yes", "--json"); result.ExitCode != 0 {
			t.Fatalf("%s: %s", action, result.Stdout)
		}
	}
	write("pause")
	now := uint64(time.Now().UnixMilli())
	w.change(func(r *tick.ServiceRecord) {
		r.Clock, r.EndedAtMs, r.AtRest = &tick.ClockProcess{Token: "33333333-3333-4333-8333-333333333333", PID: 1}, &now, true
		r.AttemptAtMs = &now // the write itself starts no clock
	})
	write("resume")
	if record, err := tick.ReadService(w.root); err != nil || record.AtRest {
		t.Fatalf("record = %+v, %v", record, err)
	}
}

func TestUpgradeMovesToTheBackgroundClock(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", world)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	root := home.Root{Dir: filepath.Join(world, "state")}
	app := application{timerManager: func(context.Context, string, []string) error {
		t.Error("a timer that TMT does not own reached the manager")
		return nil
	}}
	if row := app.moveToBackgroundClock(root); row != nil {
		t.Fatalf("without a timer = %+v", row)
	}
	if _, err := os.Lstat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("an upgrade without a clock created state: %v", err)
	}

	stamp := sha256.Sum256([]byte(root.Dir))
	path := filepath.Join(world, "Library", "LaunchAgents", fmt.Sprintf("io.tmt.tick.%x.plist", stamp[:12]))
	if runtime.GOOS == "linux" {
		path = filepath.Join(world, "config", "systemd", "user", fmt.Sprintf("io.tmt.tick.%x.service", stamp[:12]))
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("a person's own file"), 0600); err != nil {
		t.Fatal(err)
	}
	row := app.moveToBackgroundClock(root)
	if row == nil || row.Status != "skipped" || row.SettingsPath != path {
		t.Fatalf("a changed timer = %+v", row)
	}
	if body, err := os.ReadFile(path); err != nil || string(body) != "a person's own file" {
		t.Fatalf("a changed timer was touched: %q, %v", body, err)
	}
	// Every release must be able to read and print the row.
	raw, err := json.Marshal(install.IntegrationRefreshReport{Integrations: []install.IntegrationRefreshRow{*row}})
	if err != nil {
		t.Fatal(err)
	}
	report, ok := parseIntegrationRefresh(raw)
	if hints := upgradeIntegrationHints(&report); !ok || len(hints) != 1 || !strings.Contains(hints[0], "minute timer") {
		t.Fatalf("report = %s, hints %v", raw, hints)
	}

	now := uint64(time.Now().UnixMilli())
	lease, err := tick.Acquire(root, "run", "older-build", nil, now)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	status, err := tick.Status(root, now)
	if err != nil || status.Holder == nil {
		t.Fatalf("lease = %+v, %v", status, err)
	}
	if _, err := tick.ChangeService(root, func(r *tick.ServiceRecord) bool { r.Background = status.Holder.Token; return true }); err != nil {
		t.Fatal(err)
	}
	app.moveToBackgroundClock(root)
	if record, err := tick.ReadService(root); err != nil || record.EndToken != status.Holder.Token || record.StoppedAtMs != nil {
		t.Fatalf("a clock of another build = %+v, %v", record, err)
	}
}

// requireNoNetwork proves that a process has no internet socket at all.
func requireNoNetwork(t *testing.T, pid int) {
	t.Helper()
	if runtime.GOOS == "darwin" {
		out := inspectHost(t, "/usr/sbin/lsof", "-nP", "-a", "-p", strconv.Itoa(pid), "-d", "0-65535")
		if !strings.Contains(out, strconv.Itoa(pid)) {
			t.Fatalf("lsof did not find the clock: %s", out)
		}
		if strings.Contains(out, "IPv4") || strings.Contains(out, "IPv6") {
			t.Fatalf("the clock has a network socket:\n%s", out)
		}
		return
	}
	entries, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
	if err != nil {
		t.Fatal(err)
	}
	var tables strings.Builder
	for _, name := range []string{"tcp", "tcp6", "udp", "udp6"} {
		table, err := os.ReadFile(fmt.Sprintf("/proc/%d/net/%s", pid, name))
		if err != nil {
			t.Fatal(err)
		}
		tables.Write(table)
	}
	for _, entry := range entries {
		link, _ := os.Readlink(fmt.Sprintf("/proc/%d/fd/%s", pid, entry.Name()))
		if inode, ok := strings.CutPrefix(link, "socket:["); ok && slices.Contains(strings.Fields(tables.String()), strings.TrimSuffix(inode, "]")) {
			t.Fatalf("the clock has a network socket %s", link)
		}
	}
}

// The clock takes its extensions from its installation and nowhere else. The
// record of an earlier build still has a path, which is not used.
func TestBackgroundClockRunsOnlyInstalledExtensions(t *testing.T) {
	w := newServiceWorld(t)
	script := func(folder, name string) (ran string) {
		ran = filepath.Join(w.root.Dir, "ran-"+name)
		if err := os.WriteFile(filepath.Join(folder, "tmt-digest"), []byte("#!/bin/sh\nprintf %s \"$TMT_EXECUTABLE\" > '"+ran+"'\necho '{}'\n"), 0700); err != nil {
			t.Fatal(err)
		}
		return ran
	}
	elsewhere := filepath.Join(w.root.Dir, "programs")
	if err := errors.Join(os.Mkdir(elsewhere, 0700), os.MkdirAll(filepath.Join(w.root.Dir, "tick"), 0700),
		os.WriteFile(filepath.Join(w.root.Dir, "tick", "service.json"), []byte(`{"schemaVersion":1,"path":"`+elsewhere+`"}`), 0600)); err != nil {
		t.Fatal(err)
	}
	other := script(elsewhere, "elsewhere")
	w.addJob()
	if status := w.service("start"); status.State != "running" {
		t.Fatalf("start without extensions = %+v", status)
	}
	// Its first minute starts at once.
	time.Sleep(time.Second)
	if _, err := os.Stat(other); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("an extension outside the installation ran", err)
	}
	w.service("stop")
	w.waitFor("stopped_by_user")
	installed := script(filepath.Dir(w.launcher), "installed")
	if status := w.service("start"); status.State != "running" || status.PathRecorded {
		t.Fatalf("start = %+v", status)
	}
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		body, err := os.ReadFile(installed)
		if err == nil && len(body) != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the installed extension never ran", err)
		}
	}
	if _, err := os.Stat(other); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("an extension outside the installation ran", err)
	}
	if result := w.run("", nil, "service", "status"); !strings.Contains(string(result.Stdout), flavor.Binary+" service start") {
		t.Fatalf("status does not say how to record a PATH: %s", result.Stdout)
	}
}

func TestUpgradeSaysWhenItCouldNotSaveTheWorkspace(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", world)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	root := home.Root{Dir: filepath.Join(world, "state"), Database: filepath.Join(world, "state", home.DatabaseName)}
	if row := (application{}).saveAfterUpgrade(t.Context(), root); row != nil {
		t.Fatalf("without a saved workspace = %+v", row)
	}
	if _, err := os.Lstat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("an upgrade without a saved workspace created state: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root.Dir, "workspace"), 0700); err != nil {
		t.Fatal(err)
	}
	if row := (application{}).saveAfterUpgrade(t.Context(), root); row != nil {
		t.Fatalf("with an empty folder = %+v", row)
	}
	if err := os.WriteFile(filepath.Join(root.Dir, "workspace", "pty"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	row := (application{}).saveAfterUpgrade(t.Context(), root)
	if row == nil || row.Status != "skipped" || !strings.Contains(row.Message, "(built-in)") {
		t.Fatalf("a store that cannot be used = %+v", row)
	}
	// The older release that ran the upgrade must be able to print the row.
	raw, err := json.Marshal(install.IntegrationRefreshReport{Integrations: []install.IntegrationRefreshRow{*row}})
	if err != nil {
		t.Fatal(err)
	}
	report, ok := parseIntegrationRefresh(raw)
	if hints := upgradeIntegrationHints(&report); !ok || len(hints) != 1 || !strings.Contains(hints[0], "was not saved again") {
		t.Fatalf("report = %s, hints %v", raw, hints)
	}
}

func TestUpgradeReplacesTheRunningClock(t *testing.T) {
	w := newServiceWorld(t)
	t.Setenv("HOME", filepath.Dir(w.root.Dir))
	t.Setenv("PATH", filepath.Dir(w.launcher)+":/usr/bin:/bin")
	t.Setenv("TMUX_PANE", "")
	// The test process may have a version injected through GOFLAGS.
	// The installed launcher is built separately with rehearsal flags.
	version := w.run("", nil, "--version")
	installed := strings.TrimSpace(string(version.Stdout))
	if version.ExitCode != 0 || installed == "" || installed == "old" {
		t.Fatalf("installed version: %d %q %s", version.ExitCode, version.Stdout, version.Stderr)
	}
	t.Logf("installed build %q, test build %q", installed, Version)
	ctx, cancel := context.WithCancel(w.ctx)
	done := make(chan error, 1)
	go func() {
		done <- tick.RunBackground(ctx, w.root, tick.RunOptions{Executable: w.launcher, Build: "old", Extensions: filepath.Dir(w.launcher)})
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}()
	for {
		record, err := tick.ReadService(w.root)
		if err == nil && record.Background != "" {
			break
		}
		if w.ctx.Err() != nil {
			t.Fatal("old clock did not start")
		}
		waitPoll(w.ctx, 20*time.Millisecond)
	}
	if flavor.NativeCompatible {
		if got := w.run("", nil, "__native-refresh-integrations", "--json"); got.ExitCode != 0 {
			t.Fatalf("upgrade refresh: %s %s", got.Stdout, got.Stderr)
		}
	} else {
		// Standalone cannot run an installation worker. Exercise the same
		// handoff with only this test installation and its private home.
		starter := tick.Starter{Executable: w.launcher, Environ: w.env, Spawn: process.StartResident}
		if err := starter.ReplaceOlder(w.root, installed); err != nil {
			t.Fatal(err)
		}
	}
	status, err := tick.Status(w.root, uint64(time.Now().UnixMilli()))
	if err != nil || status.State != "running" || status.Holder == nil || status.Holder.Build != installed || len(w.processes()) != 1 {
		t.Fatalf("after upgrade: %+v holder %+v, %v", status, status.Holder, err)
	}
}
