package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tick"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

type clockTestOutput struct {
	bytes.Buffer
	writeErr error
	flushErr error
	flushes  int
}

func (w *clockTestOutput) Write(p []byte) (int, error) {
	if err := w.writeErr; err != nil {
		w.writeErr = nil
		return 0, err
	}
	return w.Buffer.Write(p)
}

func (w *clockTestOutput) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func (w *clockTestOutput) Flush() error {
	w.flushes++
	return w.flushErr
}

func TestTickReportPreservesRenderAndFlushErrors(t *testing.T) {
	// Even an output error that happens to match a tick domain error is I/O.
	cause := tick.ErrInvalid
	for _, format := range []string{"human", "json"} {
		for _, failure := range []string{"write", "flush"} {
			t.Run(format+"/"+failure, func(t *testing.T) {
				newOutput := func() *clockTestOutput {
					if failure == "write" {
						return &clockTestOutput{writeErr: cause}
					}
					return &clockTestOutput{flushErr: cause}
				}
				wantFlushes := 0
				if failure == "flush" {
					wantFlushes = 1
				}
				asJSON := format == "json"
				stdout := newOutput()
				err := (clockReport{value: tick.MinuteReport{}}).write(stdout, asJSON)
				if !errors.Is(err, cause) || stdout.flushes != wantFlushes {
					t.Fatalf("minute report error %v, %d flushes", err, stdout.flushes)
				}

				root := home.Root{Dir: t.TempDir()}
				stdout = newOutput()
				var stderr bytes.Buffer
				status := runTickStatus(root, invocation{json: asJSON}, stdout, &stderr)
				message := "Tick I/O failed: " + cause.Error()
				if status != 1 || stdout.flushes != wantFlushes {
					t.Fatalf("status exit %d, %d flushes, stdout %q stderr %q", status, stdout.flushes, stdout.String(), stderr.String())
				}
				if !asJSON {
					want := "error: " + strings.TrimSuffix(message, ".") + "\n"
					if stderr.String() != want {
						t.Fatalf("status diagnostic = %q, want %q", stderr.String(), want)
					}
					return
				}
				decoder := json.NewDecoder(stdout)
				if failure == "flush" {
					var report tick.ClockStatus
					if err := decoder.Decode(&report); err != nil || report.State != "stopped" {
						t.Fatalf("status before flush failure = %+v, %v", report, err)
					}
				}
				var fault struct {
					Error struct{ Code, Message string }
				}
				if err := decoder.Decode(&fault); err != nil || fault.Error.Code != "TICK_IO" || fault.Error.Message != message || stderr.Len() != 0 {
					t.Fatalf("status fault = %+v, %v, stderr %q", fault, err, stderr.String())
				}
				if err := decoder.Decode(&fault); err != io.EOF {
					t.Fatalf("unexpected output after status fault: %v", err)
				}
			})
		}
	}
}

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

func TestTickTimerCLIUsesOnlyInjectedManager(t *testing.T) {
	world := t.TempDir()
	root := filepath.Join(world, "state")
	t.Setenv("HOME", world)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	t.Setenv("TMT_HOME", filepath.Join(world, "native"))
	t.Setenv(flavor.EnvHome, root)
	t.Setenv("PATH", world)

	// The CLI test application is constructed with a fake manager only.
	var calls [][]string
	app := application{timerManager: func(_ context.Context, program string, args []string) error {
		calls = append(calls, append([]string{program}, args...))
		return nil
	}}
	run := func(wantStatus int, args ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		exit := app.run(t.Context(), args, &stdout, &stderr)
		if exit != wantStatus || stderr.Len() != 0 {
			t.Fatalf("%v: exit=%d, stdout=%q, stderr=%q", args, exit, &stdout, &stderr)
		}
		return stdout.String()
	}
	preview := run(0, "tick", "timer", "--json")
	if preview != run(0, "tick", "timer", "preview", "--json") {
		t.Fatal("bare timer differs from explicit preview")
	}
	var plan tick.TimerPreview
	if err := json.Unmarshal([]byte(preview), &plan); err != nil || plan.Action != "timer.preview" || !plan.RequiresConsent {
		t.Fatalf("invalid private preview = %+v, %v", plan, err)
	}
	if body := run(1, "tick", "timer", "install", "--json"); !strings.Contains(body, "TICK_TIMER_CONSENT_REQUIRED") {
		t.Fatalf("timer install refusal = %s", body)
	}
	if body := run(1, "tick", "timer", "remove", "--json"); !strings.Contains(body, "TICK_TIMER_IO") {
		t.Fatalf("timer remove without owned files = %s", body)
	}
	if len(calls) != 0 {
		t.Fatalf("read-only routes or consent refusals called a manager: %v", calls)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("timer preview or consent refusal provisioned storage: %v", err)
	}

	if body := run(0, "tick", "timer", "status", "--json"); !strings.Contains(body, `"files":"absent"`) || len(calls) != 1 {
		t.Fatalf("empty status = %s, manager calls = %v", body, calls)
	}
	run(0, "tick", "timer", "install", "--yes", "--json")
	if body := run(0, "tick", "timer", "status", "--json"); !strings.Contains(body, `"files":"owned"`) {
		t.Fatalf("installed status = %s", body)
	}
	for _, file := range plan.Files {
		rel, err := filepath.Rel(world, file.Path)
		if err != nil || !filepath.IsLocal(rel) {
			t.Fatalf("preview file escaped the private home: %s", file.Path)
		}
		body, err := os.ReadFile(file.Path)
		if err != nil || string(body) != file.Contents {
			t.Fatalf("owned timer bytes changed for %s: %v", file.Path, err)
		}
	}
	before := len(calls)
	if body := run(1, "tick", "timer", "remove", "--json"); !strings.Contains(body, "TICK_TIMER_CONSENT_REQUIRED") || len(calls) != before {
		t.Fatalf("owned timer remove consent refusal = %s, calls = %v", body, calls)
	}
	run(0, "tick", "timer", "remove", "--yes", "--json")
	for _, file := range plan.Files {
		if _, err := os.Lstat(file.Path); !os.IsNotExist(err) {
			t.Fatalf("removed file %s = %v", file.Path, err)
		}
	}
	if len(calls) <= 2 {
		t.Fatalf("timer controls did not use the fake manager: %v", calls)
	}
	if _, err := os.Stat(filepath.Join(root, home.DatabaseName)); !os.IsNotExist(err) {
		t.Fatalf("timer controls opened Core storage: %v", err)
	}
}

func privateTickEnv(world, root string, native bool) []string {
	key := flavor.EnvHome
	if native {
		key = "TMT_HOME"
	}
	return append(tmuxtest.GuardEnv(), "HOME="+world, "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
		key+"="+root, "PATH="+world, "NO_COLOR=1")
}

func invokePrivateTick(t *testing.T, ctx context.Context, binary string, env []string, args ...string) ports.Bounded {
	t.Helper()
	result, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: binary, Args: args, Env: env,
		Timeout: 5 * time.Second, MaxOut: 256 << 10})
	if err != nil || result.Truncated {
		t.Fatalf("%v: private command failed: %+v, %v", args, result, err)
	}
	return result
}

func TestPrivateTickReadOnlyRoutesMatchNative(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 25*time.Second)
	defer stop()
	world := t.TempDir()
	launcher := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		t.Log("native oracle not configured; checking Go routes only")
	}

	root := home.Root{Dir: filepath.Join(world, "state")}
	root.Database = filepath.Join(root.Dir, home.DatabaseName)
	goEnv, rustEnv := privateTickEnv(world, root.Dir, false), privateTickEnv(world, root.Dir, true)
	for _, bin := range []struct {
		path string
		env  []string
	}{{launcher, goEnv}, {native, rustEnv}} {
		if bin.path == "" {
			continue
		}
		for _, format := range [][]string{nil, {"--json"}} {
			bare := invokePrivateTick(t, ctx, bin.path, bin.env, append([]string{"tick", "timer"}, format...)...)
			explicit := invokePrivateTick(t, ctx, bin.path, bin.env, append([]string{"tick", "timer", "preview"}, format...)...)
			if bare.ExitCode != 0 || explicit.ExitCode != 0 || len(bare.Stderr) != 0 ||
				len(explicit.Stderr) != 0 || !bytes.Equal(bare.Stdout, explicit.Stdout) ||
				!bytes.Contains(bare.Stdout, []byte("timer.preview")) {
				t.Fatalf("timer alias = %+v, explicit = %+v", bare, explicit)
			}
		}
		for _, args := range [][]string{
			{"tick", "timer", "--yes", "--json"},
			{"tick", "timer", "preview", "--yes", "--json"},
		} {
			refused := invokePrivateTick(t, ctx, bin.path, bin.env, args...)
			if refused.ExitCode != 1 || len(refused.Stderr) != 0 || !bytes.Contains(refused.Stdout, []byte("USAGE_ERROR")) {
				t.Fatalf("unexpected preview consent result: %+v", refused)
			}
		}
		help := invokePrivateTick(t, ctx, bin.path, bin.env, "tick", "timer", "--help")
		if help.ExitCode != 0 || !bytes.Contains(help.Stdout, []byte("preview")) || bytes.Contains(help.Stdout, []byte("timer.preview")) {
			t.Fatalf("timer help dispatched preview: %+v", help)
		}
	}

	check := func(state string) {
		for _, format := range [][]string{nil, {"--json"}} {
			args := append([]string{"tick", "status"}, format...)
			got := invokePrivateTick(t, ctx, launcher, goEnv, args...)
			if got.ExitCode != 0 || len(got.Stderr) != 0 || !bytes.Contains(got.Stdout, []byte(state)) {
				t.Fatalf("clock %s output = %+v", state, got)
			}
			if native != "" {
				want := invokePrivateTick(t, ctx, native, rustEnv, args...)
				if want.ExitCode != 0 || len(want.Stderr) != 0 || !bytes.Equal(got.Stdout, want.Stdout) {
					t.Fatalf("clock %s output differs\nGo: %q\nRust: %q", state, got.Stdout, want.Stdout)
				}
			}
		}
	}
	check("stopped")
	if _, err := os.Lstat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("read-only clock and preview created state: %v", err)
	}
	withLease := func(now uint64, state string) []byte {
		t.Helper()
		lease, err := tick.Acquire(root, "run", "fixture", new("%5<&>"), now)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := lease.Close(); err != nil {
				t.Error(err)
			}
		}()
		check(state)
		body, err := os.ReadFile(filepath.Join(root.Dir, "tick", "clock.json"))
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	withLease(hookNowMs(), "running")
	expired := withLease(hookNowMs()-31_000, "unconfirmed")
	if err := os.WriteFile(filepath.Join(root.Dir, "tick", "clock.json"), expired, 0600); err != nil {
		t.Fatal(err)
	}
	check("stale")
	if _, err := os.Lstat(root.Database); !os.IsNotExist(err) {
		t.Fatalf("clock status opened Core storage: %v", err)
	}
}

func TestPrivateTickForegroundReceiptAndCancellationMatchNative(t *testing.T) {
	launcher := filepath.Join(t.TempDir(), flavor.Binary)
	buildPrivateFixture(t, t.Context(), launcher, "../../cmd/tmt-go")
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	for _, bin := range []struct{ name, path string }{{"Go", launcher}, {"Rust", native}} {
		t.Run(bin.name, func(t *testing.T) {
			if bin.path == "" {
				t.Skip("set TMT_GO_PARITY_NATIVE to a rebuilt native tmt")
			}
			world := t.TempDir()
			root := storagetest.Seed(t, filepath.Join(world, "state"))
			env := privateTickEnv(world, root.Dir, bin.name == "Rust")
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			store, err := storage.Open(ctx, root)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := store.Close(); err != nil {
					t.Error(err)
				}
			}()
			owner := core.Identity{ID: "22222222-2222-4222-8222-222222222222", Name: "Owner", CanonicalName: "owner", Lifetime: core.LifetimeSaved}
			if err := store.Write(ctx, func(tx ports.StoreTx) error { return tx.Identities().Insert(owner, hookNowMs()) }); err != nil {
				t.Fatal(err)
			}
			fence, err := store.ReadJobWriteFence(ctx, core.OrchJobWriteQuery{})
			if err != nil {
				t.Fatal(err)
			}
			added, err := store.ApplyJobWrite(ctx, core.OrchJobWrite{Expected: fence, Definition: &core.OrchJobDefinition{
				OwnerID: &owner.ID, Message: "clock causal message",
				Schedule: core.OrchJobSchedule{Kind: core.OrchJobEvery, Zone: "UTC", Seconds: 1},
			}})
			if err != nil || added.Job == nil {
				t.Fatalf("job fixture %+v, %v", added, err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			// The closed current-schema image is shared by both flavors,
			// but the native child always opens its own filename.
			if bin.name == "Rust" && home.DatabaseName != "tmt.db" {
				nativeDatabase := filepath.Join(root.Dir, "tmt.db")
				if err := os.Rename(root.Database, nativeDatabase); err != nil {
					t.Fatal(err)
				}
				root.Database = nativeDatabase
			}
			dsn := url.URL{Scheme: "file", Path: root.Database,
				RawQuery: url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(5000)"}}.Encode()}
			db, err := sql.Open("sqlite", dsn.String())
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := db.Close(); err != nil {
					t.Error(err)
				}
			}()
			check := func(state string) tick.ClockStatus {
				t.Helper()
				report := invokePrivateTick(t, ctx, bin.path, env, "tick", "status", "--json")
				var status tick.ClockStatus
				if report.ExitCode != 0 || len(report.Stderr) != 0 || json.Unmarshal(report.Stdout, &status) != nil || status.State != state {
					t.Fatalf("expected clock state %s: %+v", state, report)
				}
				return status
			}
			var stdout, stderr bytes.Buffer
			cmd := exec.CommandContext(ctx, bin.path, "tick", "run", "--json")
			cmd.Env, cmd.Stdout, cmd.Stderr = env, &stdout, &stderr
			cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
			cmd.WaitDelay = 5 * time.Second
			if err := clitest.Start(cmd); err != nil {
				t.Fatal(err)
			}
			waited := false
			defer func() {
				if !waited {
					cancel()
					_ = cmd.Wait()
				}
			}()
			var slot int64
			var operation core.DispatchOperationID
			var accepted []byte
			waitForPrivateFake(t, ctx, func() (bool, error) {
				err := db.QueryRowContext(ctx, `SELECT r.slot_ms,r.operation_id,d.receipt
					FROM orchestration_job_runs r JOIN office_dispatch_operations d ON d.operation_id=r.operation_id
					WHERE r.job_id=? AND r.manual=0 ORDER BY r.id DESC LIMIT 1`, added.Job.ID).
					Scan(&slot, &operation, &accepted)
				if errors.Is(err, sql.ErrNoRows) {
					return false, nil
				}
				return err == nil, err
			})
			holder := check("running").Holder
			if holder == nil || holder.PID != uint32(cmd.Process.Pid) {
				t.Fatalf("clock recorded the wrong holder: %+v", holder)
			}
			for _, args := range [][]string{{"tick", "--json"}, {"tick", "run", "--json"}} {
				competing := invokePrivateTick(t, ctx, bin.path, env, args...)
				if competing.ExitCode != 5 || len(competing.Stderr) != 0 || !bytes.Contains(competing.Stdout, []byte("TICK_CLOCK_RUNNING")) {
					t.Fatalf("competing clock = %+v", competing)
				}
			}
			if current := check("running").Holder; current == nil || current.Token != holder.Token {
				t.Fatalf("competing invocation changed the holder: %+v", current)
			}
			if err := cmd.Process.Signal(os.Interrupt); err != nil {
				t.Fatal(err)
			}
			err = cmd.Wait()
			waited = true
			if err != nil || stderr.Len() != 0 {
				t.Fatalf("cancelled clock: %v, stdout=%q, stderr=%q", err, &stdout, &stderr)
			}
			lines := bytes.Split(bytes.TrimSpace(stdout.Bytes()), []byte("\n"))
			var result tick.MinuteReport
			if err := json.Unmarshal(lines[len(lines)-1], &result); err != nil || !result.Stopped || result.Digest.State != "not_installed" {
				t.Fatalf("last clock report = %q: %v", &stdout, err)
			}
			if stopped := check("stopped"); stopped.Holder != nil {
				t.Fatalf("stopped clock kept a holder: %+v", stopped)
			}
			if _, err := os.Lstat(filepath.Join(root.Dir, "tick", "clock.json")); !os.IsNotExist(err) {
				t.Fatalf("cancelled clock left its holder file: %v", err)
			}
			wantOperation := core.OrchJobOperationID(*added.Job, slot)
			var retained []byte
			err = db.QueryRowContext(ctx, "SELECT receipt FROM office_dispatch_operations WHERE operation_id=?", wantOperation).Scan(&retained)
			var receipt core.DispatchReceipt
			if err != nil || operation != wantOperation || !bytes.Equal(accepted, retained) ||
				json.Unmarshal(retained, &receipt) != nil || receipt.OperationID != wantOperation ||
				len(receipt.Items) != 1 || receipt.Items[0].RecipientID != owner.ID ||
				receipt.Items[0].RequestID == "" || receipt.Items[0].Acceptance != core.DispatchQueued {
				t.Fatalf("clock slot %d operation %q, accepted %s, ledger %s, error %v", slot, operation, accepted, retained, err)
			}
			lease, err := tick.Acquire(root, "once", "release-check", nil, hookNowMs())
			if err != nil {
				t.Fatalf("cancelled child left the lease held: %v", err)
			}
			if err := lease.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
