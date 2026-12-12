package extserve

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// The launcher against a real worker process (this test binary, re-executed
// as the fixture worker): readiness, failure, silence, a worker that ignores
// the cancel, an invalid record and a signal that races the handoff. Ported
// from rust/crates/tmt-extension-serve/tests/handoff.rs.

const fixtureArg = "__extserve_fixture"

func TestMain(m *testing.M) {
	if len(os.Args) > 3 && os.Args[1] == fixtureArg {
		fixtureWorker(os.Args[2], os.Args[3])
		os.Exit(0)
	}
	os.Exit(clitest.RunGuarded(m, false))
}

// fixtureWorker adopts the private endpoint like a product's worker and then
// behaves as mode says. dir receives pid at start and serving once the
// handoff was accepted (examples/fixture_worker.rs).
func fixtureWorker(mode, dir string) {
	handshake := &Handshake{
		Unconfirmed: StartupError{Code: "FIXTURE_UNCONFIRMED", Message: "The fixture could not confirm."},
		Cancelled:   StartupError{Code: "FIXTURE_CANCELLED", Message: "The fixture was cancelled."},
		Timing:      Timing{Startup: 10 * time.Second, CleanupWait: 10 * time.Second, RecordBytes: 4096},
	}
	var stop atomic.Bool
	handoff, failure := Adopt(handshake, &stop)
	if failure != nil {
		os.Exit(3)
	}
	defer handoff.Close()
	if os.WriteFile(filepath.Join(dir, "pid"), []byte(strconv.Itoa(os.Getpid())), 0o600) != nil {
		os.Exit(3)
	}
	switch mode {
	case "ready":
		if failure := handoff.Ready(map[string]string{"state": "ready"}); failure != nil {
			// Cancelled before the accept: say so, with the cleanup confirmed.
			handoff.Fail(failure, true)
			return
		}
		_ = os.WriteFile(filepath.Join(dir, "serving"), nil, 0o600)
	case "fail":
		handoff.Fail(NewStartupError("FIXTURE_FAILED", "The fixture failed.").WithHint("Try again."), true)
	case "silent":
		// Never ready: the launcher's cancel or a lost launcher must unwind it.
		until := time.Now().Add(20 * time.Second)
		for !stop.Load() && time.Now().Before(until) {
			time.Sleep(10 * time.Millisecond)
		}
		handoff.Fail(handshake.Cancelled.clone(), true)
	case "stubborn":
		// Ignores every cancel: only the launcher's own-child kill can end it.
		time.Sleep(60 * time.Second)
	default:
		os.Exit(4)
	}
}

func testHandshake(startup, cleanupWait time.Duration) *Handshake {
	return &Handshake{
		Unconfirmed: StartupError{Code: "TEST_UNCONFIRMED", Message: "Startup could not be confirmed."},
		Cancelled:   StartupError{Code: "TEST_CANCELLED", Message: "Startup was cancelled."},
		Timing:      Timing{Startup: startup, CleanupWait: cleanupWait, RecordBytes: 4096},
	}
}

type fixtureDir string

func (d fixtureDir) pid(t *testing.T) int {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(string(d), "pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(text)))
	if err != nil || pid <= 0 {
		t.Fatalf("fixture pid %q", text)
	}
	return pid
}

func (d fixtureDir) serving() bool {
	_, err := os.Stat(filepath.Join(string(d), "serving"))
	return err == nil
}

// assertGone checks the worker (its own session, so its own group) is gone:
// the launcher reaped the exact child it started.
func (d fixtureDir) assertGone(t *testing.T, why string) {
	t.Helper()
	pid := d.pid(t)
	if !sys.ProcessGone(pid) {
		t.Fatalf("worker %d still exists: %s", pid, why)
	}
}

func run(t *testing.T, mode string, handshake *Handshake, stop *atomic.Bool, validate func(json.RawMessage) (json.RawMessage, *StartupError)) (fixtureDir, json.RawMessage, *StartupError) {
	t.Helper()
	dir := fixtureDir(t.TempDir())
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ready, failure := Start(Launch{Program: program, Args: []string{fixtureArg, mode, string(dir)}, Handshake: handshake}, stop, validate)
	return dir, ready, failure
}

func accept(value json.RawMessage) (json.RawMessage, *StartupError) { return value, nil }

func eventually(t *testing.T, what string, ready func() bool) {
	t.Helper()
	until := time.Now().Add(10 * time.Second)
	for !ready() {
		if time.Now().After(until) {
			t.Fatalf("timed out: %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAReadyWorkerServesOnlyAfterTheAcceptAndTheLauncherReturnsItsRecord(t *testing.T) {
	var stop atomic.Bool
	dir, ready, failure := run(t, "ready", testHandshake(10*time.Second, 10*time.Second), &stop, accept)
	if failure != nil {
		t.Fatal(failure)
	}
	if string(ready) != `{"state":"ready"}` {
		t.Fatalf("ready = %s", ready)
	}
	// The accepted worker writes serving and exits by itself; after the
	// accept the launcher never reaps or signals it.
	eventually(t, "the worker began serving", dir.serving)
}

func TestAFailureTheWorkerReportsArrivesTypedWithItsCleanupConfirmedAndNoChildLeft(t *testing.T) {
	var stop atomic.Bool
	dir, _, failure := run(t, "fail", testHandshake(10*time.Second, 10*time.Second), &stop, accept)
	if failure == nil || failure.Code != "FIXTURE_FAILED" || failure.Hint == nil || *failure.Hint != "Try again." {
		t.Fatalf("failure = %+v", failure)
	}
	dir.assertGone(t, "the launcher reaped the exact worker it started")
	if dir.serving() {
		t.Fatal("serving started")
	}
}

func TestAWorkerThatNeverReportsIsCancelledWithinTheDeadlineAndReaped(t *testing.T) {
	var stop atomic.Bool
	started := time.Now()
	dir, _, failure := run(t, "silent", testHandshake(300*time.Millisecond, 10*time.Second), &stop, accept)
	if failure == nil || failure.Code != "TEST_UNCONFIRMED" {
		t.Fatalf("failure = %+v", failure)
	}
	if elapsed := time.Since(started); elapsed >= 8*time.Second {
		t.Fatalf("took %s", elapsed)
	}
	dir.assertGone(t, "a silent worker is reaped")
}

func TestAWorkerThatIgnoresTheCancelIsKilledAsOurOwnChildAndReportedUnconfirmed(t *testing.T) {
	var stop atomic.Bool
	dir, _, failure := run(t, "stubborn", testHandshake(300*time.Millisecond, 300*time.Millisecond), &stop, accept)
	if failure == nil || failure.Code != "TEST_UNCONFIRMED" {
		t.Fatalf("failure = %+v", failure)
	}
	dir.assertGone(t, "no worker outlives an uncertain startup")
}

func TestAnInvalidReadyRecordCancelsTheWorkerAndIsTheProductsError(t *testing.T) {
	var stop atomic.Bool
	dir, _, failure := run(t, "ready", testHandshake(10*time.Second, 10*time.Second), &stop, func(json.RawMessage) (json.RawMessage, *StartupError) {
		return nil, NewStartupError("TEST_INVALID", "Not the product's readiness.")
	})
	if failure == nil || failure.Code != "TEST_INVALID" {
		t.Fatalf("failure = %+v", failure)
	}
	dir.assertGone(t, "a refused worker is reaped")
	if dir.serving() {
		t.Fatal("serving never starts")
	}
}

func TestASignalBeforeTheAcceptCancelsTheStartupAndNothingServes(t *testing.T) {
	var stop atomic.Bool
	dir, _, failure := run(t, "ready", testHandshake(10*time.Second, 10*time.Second), &stop, func(value json.RawMessage) (json.RawMessage, *StartupError) {
		// The shutdown signal lands after Ready and before the launcher accepts.
		stop.Store(true)
		return value, nil
	})
	if failure == nil || failure.Code != "TEST_CANCELLED" {
		t.Fatalf("failure = %+v", failure)
	}
	dir.assertGone(t, "a cancelled worker is reaped")
	if dir.serving() {
		t.Fatal("serving never starts")
	}
}
