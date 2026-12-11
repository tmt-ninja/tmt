//go:build darwin || linux

package channel

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestCodexSupervisorEOFKeepsEnrollmentAndWithdrawalRetiresIt(t *testing.T) {
	for _, withdraw := range []bool{false, true} {
		t.Run(fmt.Sprintf("withdraw=%v", withdraw), func(t *testing.T) {
			root := home.Root{Dir: t.TempDir()}
			supervisor := startSupervisorFixture(t, root)
			rec := supervisor.lease.record
			endpoint := supervisor.lease.endpointProcess
			end := supervisor.Close
			if withdraw {
				end = supervisor.Withdraw
			}
			if err := end(); err != nil {
				t.Fatal(err)
			}
			assertSupervisorCleanup(t, root, rec.Generation, endpoint, withdraw)
		})
	}
}

func TestCodexSupervisorResolvesRelativeAndAbsoluteCDOnce(t *testing.T) {
	for _, absolute := range []bool{false, true} {
		t.Run(fmt.Sprintf("absolute=%v", absolute), func(t *testing.T) {
			root := home.Root{Dir: t.TempDir()}
			project := filepath.Join(root.Dir, "project")
			if err := os.Mkdir(project, 0700); err != nil {
				t.Fatal(err)
			}
			selected := "project"
			if absolute {
				selected = project
			}
			supervisor := startSupervisorFixture(t, root, "-C", selected)
			resolved, err := filepath.EvalSymlinks(project)
			if err != nil || supervisor.lease.cwd != resolved {
				t.Fatalf("supervisor cwd = %q, want %q: %v", supervisor.lease.cwd, resolved, err)
			}
			command := supervisor.Command()
			cd := slices.Index(command.Args, "-C")
			if command.Dir != project || cd < 0 || cd+1 >= len(command.Args) || command.Args[cd+1] != project {
				t.Fatal("foreground used a different working directory from the owned server")
			}
			// Reuse the native shell probe's observable contract. From
			// either spawn cwd, the foreground argv leads to the same cwd.
			const probe = `while [ "$#" -gt 0 ]; do case "$1" in -C|--cd) shift; cd -- "$1" || exit 1;; esac; shift; done; pwd -P`
			for _, spawn := range []string{root.Dir, project} {
				argv := append([]string{"-c", probe, "fixture"}, command.Args...)
				got, err := (process.Runner{}).Run(t.Context(), ports.ProcessSpec{
					Path: "/bin/sh", Args: argv, Dir: spawn, MaxOut: 4096, Timeout: time.Second,
				})
				if err != nil || got.ExitCode != 0 || strings.TrimSpace(string(got.Stdout)) != resolved {
					t.Fatalf("foreground cwd from %q = %q, want %q: %v", spawn, got.Stdout, resolved, err)
				}
			}
			if err := supervisor.Withdraw(); err != nil {
				t.Fatal(err)
			}
			assertSupervisorCleanup(t, root, supervisor.lease.record.Generation, supervisor.lease.endpointProcess, true)
		})
	}
}

func TestCodexSupervisorReapsOnAbruptLauncherDeath(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	launcher := exec.CommandContext(ctx, path, "-test.run=^TestCodexLauncherFixtureProcess$")
	launcher.Env = append(tmuxtest.GuardEnv(), "TMPDIR="+os.TempDir(), "TMT_GO_CODEX_FIXTURE_LAUNCHER="+root.Dir,
		"HOME="+t.TempDir(), home.EnvHome+"="+root.Dir, "PATH="+clitest.ToolPath)
	stdout, err := launcher.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	launcher.Stderr = os.Stderr
	if err := clitest.Start(launcher); err != nil {
		t.Fatal(err)
	}
	reaped := false
	defer func() {
		if !reaped {
			_ = launcher.Process.Kill()
			_ = launcher.Wait()
		}
	}()
	type ready struct {
		Generation string
		Supervisor processRecord
		Endpoint   processRecord
	}
	line, err := bufio.NewReader(stdout).ReadBytes('\n')
	var observed ready
	if err != nil || json.Unmarshal(line, &observed) != nil || !core.ValidUUID(observed.Generation) ||
		!observed.Supervisor.incarnation().Valid() || !observed.Endpoint.incarnation().Valid() {
		t.Fatalf("launcher fixture did not publish readiness: %q, %v", line, err)
	}
	if err := launcher.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = launcher.Wait()
	reaped = true

	// The helper removes the generation before it finishes exiting. Prove
	// the exact supervisor has exited before the parent can remove the root.
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	generation := filepath.Join(ClaudeDirectory(root), codexDirectory, observed.Generation)
	observer := runtime.Observer{Process: process.Runner{}}
	for {
		if _, err := os.Lstat(generation); errors.Is(err, fs.ErrNotExist) &&
			processState(ctx, observer, observed.Supervisor) == runtime.Gone {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("launcher death did not settle the exact supervisor and app-server generation")
		case <-tick.C:
		}
	}
	assertSupervisorCleanup(t, root, observed.Generation, observed.Endpoint, false)
}

func assertSupervisorCleanup(t *testing.T, root home.Root, generation string, endpoint processRecord, withdrawn bool) {
	t.Helper()
	observer := runtime.Observer{Process: process.Runner{}}
	if state := processState(t.Context(), observer, endpoint); state != runtime.Gone {
		t.Fatalf("owned endpoint was not reaped: %v", state)
	}
	if _, err := os.Lstat(filepath.Join(ClaudeDirectory(root), codexDirectory, generation)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("generation still present: %v", err)
	}
	dir, err := openCodexDir(root, false)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.close()
	record, err := dir.readCodex(testBinding)
	if err != nil || (record == nil) != withdrawn || record != nil && record.Generation != generation {
		t.Fatalf("record after supervisor exit = %+v, %v", record, err)
	}
}

func startSupervisorFixture(t *testing.T, root home.Root, args ...string) *CodexLaunchLease {
	t.Helper()
	// The launcher can be killed before its test cleanups run. Its parent
	// owns this root, so building the enrollment must allocate no other root.
	fixture := enrollmentFixtureAt(root)
	fixture.Binding.Server.ID = "40000000-0000-4000-8000-000000000001"
	fixture.Probe.Server = fixture.Binding.Server
	marker := fixture.Binding.Marker(fixture.Identity)
	fixture.Probe.Panes[0].Marker = &marker
	runner := process.Runner{}
	observer := runtime.Observer{Process: runner}
	owner, err := observer.Observe(t.Context(), os.Getpid())
	if err != nil || owner.State != runtime.Alive {
		t.Fatalf("launcher fixture owner = %+v, %v", owner, err)
	}
	command := fixtureOwnedCodexEndpoint(t, root.Dir, "fresh")
	command.Args = args
	plan, err := PlanCodexLaunch(command, root.Dir, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", filepath.Join(root.Dir, "fake-provider-home"))
	qualified, _, err := PreflightCodexPlan(t.Context(), runner, root, plan)
	if err != nil {
		t.Fatal(err)
	}
	supervisor, err := EnrollCodex(t.Context(), runner, CodexEnrollment{
		Root: root, Identity: fixture.Identity, Binding: fixture.Binding, Probe: fixture.Probe,
		LaunchOwner: core.ProcessIncarnation{PID: uint64(os.Getpid()), StartIdentity: owner.Incarnation.Start},
		Plan:        qualified, ClientVersion: "fixture", TMTExecutable: codexSupervisorFixtureExecutable(t, root.Dir),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := supervisor.Close(); err != nil {
			t.Errorf("close and reap fixture channel supervisor: %v", err)
		}
	})
	if supervisor.lease.server != nil || supervisor.lease.endpointProcess.PID == uint64(supervisor.process.Pid) {
		t.Fatal("launcher obtained the worker's app-server handle or wrong process proof")
	}
	return supervisor
}

func codexSupervisorFixtureExecutable(t *testing.T, root string) string {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(root, "supervisor-fixture")
	quoted := "'" + strings.ReplaceAll(binary, "'", "'\\''") + "'"
	script := "#!/bin/sh\nexec " + quoted + " -test.run='^TestCodexSupervisorFixtureProcess$' -- \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return wrapper
}

func TestCodexSupervisorFixtureProcess(t *testing.T) {
	start := slices.Index(os.Args, "__channel-server")
	if start < 0 {
		return
	}
	clitest.RequireEnvironment(t, os.Environ())
	root := home.Root{Dir: os.Getenv(home.EnvHome)}
	req, err := ParseCodexServeRequest(root, os.Args[start+1:], "fixture")
	if err == nil {
		err = ServeCodexSupervisor(t.Context(), req, process.Runner{}, os.Stdin, os.Stdout)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func TestCodexLauncherFixtureProcess(t *testing.T) {
	root := home.Root{Dir: os.Getenv("TMT_GO_CODEX_FIXTURE_LAUNCHER")}
	if root.Dir == "" {
		return
	}
	if root.Dir != os.Getenv(home.EnvHome) {
		t.Fatal("launcher fixture root differs from its guarded Core root")
	}
	clitest.RequireEnvironment(t, os.Environ())
	supervisor := startSupervisorFixture(t, root)
	observer := runtime.Observer{Process: process.Runner{}}
	child, err := observer.ObserveOwnedChild(t.Context(), supervisor.process)
	if err != nil || child.State != runtime.Alive {
		t.Fatalf("fixture supervisor incarnation = %+v, %v", child, err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{
		"generation": supervisor.lease.record.Generation,
		"supervisor": processRecord{PID: uint64(child.Incarnation.PID), Start: child.Incarnation.Start},
		"endpoint":   supervisor.lease.endpointProcess,
	}); err != nil {
		t.Fatal(err)
	}
	<-t.Context().Done()
}
